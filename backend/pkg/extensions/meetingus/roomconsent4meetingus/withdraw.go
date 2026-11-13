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

// withdrawalKey is the stream a system withdrawal names: every series id
// the consent store accepts (the same validation, PR 81 M3).
func withdrawalKey(w c.ConsentWithdrawal) (consent.StreamKey, bool) {
	k := consent.StreamKey{Space: string(w.SpaceID), Product: string(w.Product), Series: w.SeriesID, User: consent.UserID(w.UserID)}
	return k, consentstore4meetingus.ValidKey(k) && room4meetingus.ValidID(w.UserID) && room4meetingus.ValidRequestID(w.RequestID)
}

func notPersisted(err error) error {
	if errors.Is(err, consent.ErrBlockingNotPersisted) {
		return err
	}
	return fmt.Errorf("%w: %w", consent.ErrBlockingNotPersisted, err)
}

// WithdrawInTx implements contract4meetingus.ConsentWithdrawer: a system
// withdrawal (membership_ended) of the person's series consent, appended
// through the caller's transaction (call it before the caller's writes).
// The same RequestID again replays. Every failure wraps
// consent4meetingus.ErrBlockingNotPersisted. A stream past its hard bound
// is closed (nobody on it counts as consenting): the withdrawal is then
// acknowledged without an event.
func (s *Service) WithdrawInTx(ctx context.Context, tx dal.ReadwriteTransaction, w c.ConsentWithdrawal) error {
	key, ok := withdrawalKey(w)
	if !ok {
		return notPersisted(room4meetingus.ErrInvalidRequest)
	}
	rw := consentstore4meetingus.On(tx)
	stored, err := rw.LoadStored(ctx, key)
	if err != nil {
		return notPersisted(err)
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
		return notPersisted(err)
	}
	if consent.Replayed(evs, out) {
		return nil
	}
	err = rw.AppendStored(ctx, key, len(evs), out, []consentstore4meetingus.Annex{{RequestID: w.RequestID, Choice: string(WithdrawSeries)}}, now)
	if err != nil && !errors.Is(err, consentstore4meetingus.ErrStreamFull) {
		return notPersisted(err)
	}
	return nil
}

// Withdraw implements contract4meetingus.ConsentWithdrawer in a transaction
// of its own, up to consent4meetingus.MaxBlockingAttempts times; a failure
// wraps consent4meetingus.ErrBlockingNotPersisted (retry with the same
// RequestID).
func (s *Service) Withdraw(ctx context.Context, w c.ConsentWithdrawal) error {
	if _, ok := withdrawalKey(w); !ok {
		return notPersisted(room4meetingus.ErrInvalidRequest)
	}
	var err error
	for range consent.MaxBlockingAttempts {
		if err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return s.WithdrawInTx(ctx, tx, w)
		}); err == nil {
			return nil
		}
	}
	return notPersisted(err)
}
