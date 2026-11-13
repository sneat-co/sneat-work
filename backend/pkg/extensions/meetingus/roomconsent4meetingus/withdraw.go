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
// It reads the stream's head summary only. The same RequestID again
// replays, and a withdrawal that changes nothing in force appends nothing.
// A full or invalid generation is followed by a new one that starts with
// the withdrawal. Every failure wraps consent4meetingus.ErrBlockingNotPersisted.
func (s *Service) WithdrawInTx(ctx context.Context, tx dal.ReadwriteTransaction, w c.ConsentWithdrawal) error {
	key, ok := withdrawalKey(w)
	if !ok {
		return notPersisted(room4meetingus.ErrInvalidRequest)
	}
	rw := consentstore4meetingus.On(tx)
	sum, err := rw.HeadSummary(ctx, key)
	if err != nil {
		return notPersisted(err)
	}
	now := s.room.Now()
	run := func(wr *writer) error {
		if wr.inForce(true, "") {
			return nil
		}
		cmd := consent.Command{ID: wr.unique("m:" + digest(w.RequestID)[:40]), Type: consent.CmdWithdraw, User: key.User,
			Scope: consent.Scope{Kind: consent.ScopeSeries}, At: now, Cause: consent.Cause{Kind: consent.CauseSystem, Code: consent.CodeMembershipEnded}}
		_, _, err := wr.apply(cmd, consentstore4meetingus.Annex{RequestID: w.RequestID, Choice: string(WithdrawSeries)})
		return err
	}
	wr := newWriter(sum, key.User, sum.Closed())
	err = run(wr)
	if err == nil && wr.full() {
		wr = newWriter(sum, key.User, true)
		err = run(wr)
	}
	if err == nil && len(wr.out) > 0 {
		err = wr.store(ctx, rw, key, now)
	}
	if err != nil {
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
