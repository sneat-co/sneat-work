// Copyright 2026 Sneat.app
package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ErrMediaPresent means the previous room may still receive this person's media.
var ErrMediaPresent = errors.New("meetingus: previous media departure pending")

// EntryFence reads when the product last barred this participant from obtaining
// another credential to this room. The timestamp stays fixed until re-entry is
// allowed again. A cleared, superseded or unavailable fence denies the transfer.
type EntryFence func(context.Context, dal.ReadTransaction) (time.Time, error)

type departureTarget struct {
	room, alias string
	usableUntil time.Time
}

// ConfirmDeparture removes only this participant's observed provider sessions.
// No provider operation runs inside a datastore transaction. It succeeds only
// while the same product fence is current and no previously issued credential
// can reconnect to an epoch where the participant had an alias.
func (s *Service) ConfirmDeparture(ctx context.Context, loc Location, userID string, fence EntryFence) error {
	if s.bound(loc) != nil || !idPattern.MatchString(userID) || fence == nil {
		return ErrInvalidRequest
	}
	targets, since, err := s.departureTargets(ctx, loc, userID, fence)
	if err != nil {
		return err
	}
	// Eject only the sessions observed before a successful fence recheck. A
	// delayed retry cannot expel a new membership that reuses the epoch alias.
	recheck := func() error {
		again, at, err := s.departureTargets(ctx, loc, userID, fence)
		if err != nil {
			return err
		}
		if !at.Equal(since) || !slices.Equal(again, targets) {
			return ErrMediaPresent
		}
		return nil
	}
	pending := false
	for _, target := range targets {
		// A presence call begun before the credential cutoff cannot confirm
		// departure even if the HTTP response arrives afterwards.
		if s.now().Before(target.usableUntil) {
			pending = true
		}
		if err = s.clearSessions(ctx, target, recheck); errors.Is(err, ErrMediaPresent) {
			pending = true
		} else if err != nil {
			return err
		}
	}
	if pending {
		return ErrMediaPresent
	}
	return recheck()
}

func (s *Service) departureTargets(ctx context.Context, loc Location, uid string, fence EntryFence) (targets []departureTarget, since time.Time, err error) {
	err = s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		targets = nil
		var e error
		since, e = fence(ctx, tx)
		if e != nil {
			return e
		}
		if since.IsZero() || since.After(s.now()) {
			return ErrMediaPresent
		}
		var row RoomRecord
		rec := record.NewRecordWithData(RoomKey(loc), &row)
		if e = tx.GetMulti(ctx, []record.Record{rec}); e != nil || !rec.Exists() {
			return e
		}
		if row.Product != string(loc.Product) || row.SpaceID != string(loc.SpaceID) || row.MeetingID != loc.MeetingID || row.CurrentEpoch < 1 || row.CurrentEpoch > MaxEpochs {
			return errStorage
		}
		if row.Stage != nil && (slices.Contains(row.Stage.OnAir, uid) || row.Stage.Turn != nil && row.Stage.Turn.UserID == uid) {
			return ErrMediaPresent
		}
		for epoch := 1; epoch <= row.CurrentEpoch; epoch++ {
			g, _, e := readGate(ctx, tx, loc, epoch)
			if e != nil {
				return e
			}
			if g.Product != row.Product || g.SpaceID != row.SpaceID || g.MeetingID != row.MeetingID || g.MeetingKey != row.MeetingKey || g.Epoch != epoch || g.Account != s.cf.account || g.Mode != string(s.cf.mode) {
				return errStorage
			}
			pe, found := g.participant(uid)
			for _, cr := range g.Credentials {
				if cr.UserID == uid && (!found || cr.Alias != pe.Alias || cr.PlannedExpiry.IsZero()) {
					return errStorage
				}
			}
			if !found {
				continue
			}
			for _, other := range g.Participants {
				if (other.Alias == pe.Alias) != (other.UserID == uid) {
					return errStorage
				}
			}
			mode, ok := p.ParseGroupRoomName(g.RoomName)
			if _, e = p.ParseAlias(pe.Alias); e != nil || !ok || mode != s.cf.mode {
				return errStorage
			}
			var reverse LocatorRecord
			locator := record.NewRecordWithData(LocatorKey(g.Account, g.Mode, g.RoomName), &reverse)
			if e = tx.GetMulti(ctx, []record.Record{locator}); e != nil {
				return e
			}
			if !locator.Exists() || reverse.Account != g.Account || reverse.Mode != g.Mode || reverse.RoomName != g.RoomName || reverse.Epoch != epoch || reverse.Product != row.Product || reverse.SpaceID != row.SpaceID || reverse.MeetingID != row.MeetingID {
				return errStorage
			}
			targets = append(targets, departureTarget{room: g.RoomName, alias: pe.Alias, usableUntil: g.usableUntil(uid).Add(s.cf.freshness).UTC()})
		}
		return nil
	})
	return
}

func (s *Service) clearSessions(ctx context.Context, target departureTarget, recheck func() error) error {
	present, err := s.cf.transport.Presence(ctx, target.room)
	if errors.Is(err, p.ErrNotFound) {
		// An absent call alone is ambiguous. Confirm the actual room was removed.
		if _, check := s.cf.transport.GetRoom(ctx, target.room); errors.Is(check, p.ErrNotFound) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	owners := make(map[string]string, len(present))
	var sessions []string
	for _, person := range present {
		alias, slot, ok := p.SplitUserID(person.UserID)
		if !ok || alias != person.Alias || slot != person.Slot || !p.ValidOpaqueID(person.SessionID) {
			return errProvider
		}
		if owner, seen := owners[person.SessionID]; seen && owner != person.UserID {
			return errProvider
		}
		owners[person.SessionID] = person.UserID
		if alias.String() == target.alias && !slices.Contains(sessions, person.SessionID) {
			sessions = append(sessions, person.SessionID)
		}
	}
	if len(sessions) == 0 {
		return nil
	}
	if err = recheck(); err != nil {
		return err
	}
	if err = s.cf.transport.Eject(ctx, target.room, sessions...); err != nil && !errors.Is(err, p.ErrNotLive) {
		return err
	}
	// A provider acknowledgement (including a delayed departure listing) does
	// not prove absence. A fresh complete read on the retry must establish it.
	return ErrMediaPresent
}
