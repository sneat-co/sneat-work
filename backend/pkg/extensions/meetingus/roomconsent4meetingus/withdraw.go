package roomconsent4meetingus

import (
	"context"
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

var _ c.ConsentWithdrawer = (*Service)(nil)

func withdrawalKey(w c.ConsentWithdrawal) (consent.StreamKey, bool) {
	loc := room4meetingus.Location{Product: w.Product, SpaceID: w.SpaceID, MeetingID: w.SeriesID}
	ok := loc.Valid() && room4meetingus.ValidID(w.UserID) && room4meetingus.ValidRequestID(w.RequestID)
	return streamKey(loc, w.SeriesID, w.UserID), ok
}

// WithdrawInTx implements contract4meetingus.ConsentWithdrawer: a system
// withdrawal (membership_ended) of the person's series consent, appended
// through the caller's transaction (call it before the caller's writes).
// The same RequestID again replays.
func (s *Service) WithdrawInTx(ctx context.Context, tx dal.ReadwriteTransaction, w c.ConsentWithdrawal) error {
	key, ok := withdrawalKey(w)
	if !ok {
		return room4meetingus.ErrInvalidRequest
	}
	rw := consentstore4meetingus.On(tx)
	stored, err := rw.LoadStored(ctx, key)
	if err != nil {
		return err
	}
	evs := make([]consent.Event, len(stored))
	for i, st := range stored {
		evs[i] = st.Event
	}
	now := s.room.Now()
	cmd := consent.Command{ID: "m:" + digest(w.RequestID)[:40], Type: consent.CmdWithdraw, User: key.User, Scope: consent.Scope{Kind: consent.ScopeSeries},
		At: now, Cause: consent.Cause{Kind: consent.CauseSystem, Code: consent.CodeMembershipEnded}}
	out, err := consent.Apply(evs, cmd)
	if err != nil {
		return fmt.Errorf("%w: %w", consent.ErrBlockingNotPersisted, err)
	}
	if consent.Replayed(evs, out) {
		return nil
	}
	return rw.AppendStored(ctx, key, len(evs), out, []consentstore4meetingus.Annex{{RequestID: w.RequestID, Choice: string(WithdrawSeries)}}, now)
}

// Withdraw implements contract4meetingus.ConsentWithdrawer in a transaction
// of its own, up to consent4meetingus.MaxBlockingAttempts times; a failure
// wraps consent4meetingus.ErrBlockingNotPersisted (retry with the same
// RequestID).
func (s *Service) Withdraw(ctx context.Context, w c.ConsentWithdrawal) error {
	if _, ok := withdrawalKey(w); !ok {
		return room4meetingus.ErrInvalidRequest
	}
	var err error
	for range consent.MaxBlockingAttempts {
		if err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return s.WithdrawInTx(ctx, tx, w)
		}); err == nil {
			return nil
		}
	}
	if errors.Is(err, consent.ErrBlockingNotPersisted) {
		return err
	}
	return fmt.Errorf("%w: %w", consent.ErrBlockingNotPersisted, err)
}
