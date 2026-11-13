package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// SettleIntentFailure is the owning operation behind IntentRecovery: the
// delayed host task calls it with the IntentFailure the hook received, once
// storage is back. In ONE transaction (every read before the one write) it
// reads the attempt, asks the product's EntryAuthority (through the
// read-only view, about the instant of the press, f.At) and the schedule
// exactly as an entry's first transaction would, and stores the attempt the
// entry would have ended with:
//
//   - the authority allowed the person (verified): refused_service,
//     storage_unavailable, counting toward session review (the storage
//     failure stopped an admissible person), unless the room's window or a
//     revocation refused them at that instant: then refused_policy with that
//     reason, excluded from review;
//   - the authority refused with a policy reason (or decided about another
//     space): refused_policy with that reason, excluded from review;
//   - the authority or schedule could not be read, or the decision is
//     malformed: nothing is written and the error is ErrServiceUnavailable;
//     the task retries later (the requester stays unverified, so nothing that
//     could force review is stored).
//
// It is idempotent: when the attempt exists (the failed write committed after
// all, the task ran before, or the client retried the same request id) it is
// never changed and its recorded state is returned, without asking the
// authority. ErrInvalidRequest (a malformed failure, an unbound product, a
// request id already used for another room) is final: never retry it.
// RequesterVerified is never trusted: a failure claiming it is invalid.
func (s *Service) SettleIntentFailure(ctx context.Context, f IntentFailure) (StatusResult, error) {
	b, ok := s.cf.products[f.Product]
	user, req, cut := strings.Cut(f.AttemptID, "~")
	loc := Location{Product: f.Product, SpaceID: f.SpaceID, MeetingID: f.MeetingID}
	now := s.now()
	if !ok || !loc.valid() || !cut || user != f.UserID || !idPattern.MatchString(user) || !requestIDPattern.MatchString(req) ||
		f.Role != c.RoleParticipant || f.RequesterVerified || f.At.IsZero() || f.At.After(now) {
		return StatusResult{}, ErrInvalidRequest
	}
	var res StatusResult
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		att := &AttemptRecord{}
		rec := record.NewRecordWithData(AttemptKey(f.AttemptID), att)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if rec.Exists() {
			if att.location() != loc {
				return ErrInvalidRequest
			}
			res = attemptStatus(att)
			return nil
		}
		v, err := s.authorize(ctx, tx, b, user, loc, f.At, 0)
		if err != nil {
			return err
		}
		r := v.reason
		switch r {
		case c.ReasonAuthorityUnavailable: // a malformed decision verifies nobody
			return errAuthority
		case "":
			if r = tooLate(v, f.At); r == "" { // as tx1: the final seconds before the edge are ended
				if r, err = revocation(ctx, tx, loc, user); err != nil {
					return err
				}
			}
		}
		*att = AttemptRecord{UserID: user, Product: string(loc.Product), SpaceID: string(loc.SpaceID), MeetingID: loc.MeetingID,
			Role: f.Role, State: AttemptReceived, ReceivedAt: f.At}
		if r.Class() == c.ClassPolicy {
			att.ReviewExcluded = true // an unverified, or refused, requester never forces review
			if r == c.ReasonOpensLater && !v.sched.OpensAt.IsZero() {
				at := v.sched.OpensAt
				att.OpensAt = &at
			}
		} else {
			r = c.ReasonStorageUnavailable // verified: the failed intent write is what stopped them
		}
		if err := putAttempt(ctx, tx, att, rec, attemptStateFor(r), r, now); err != nil {
			return err
		}
		res = attemptStatus(att)
		return nil
	})
	switch {
	case errors.Is(err, ErrInvalidRequest):
		return StatusResult{}, err
	case err != nil:
		return StatusResult{}, fmt.Errorf("%w: %w", ErrServiceUnavailable, err)
	}
	return res, nil
}

// attemptStatus is the Status answer of a stored attempt (without its admission).
func attemptStatus(a *AttemptRecord) StatusResult {
	res := StatusResult{Attempt: a.State, Reason: a.Reason, Class: a.Class}
	if a.OpensAt != nil {
		res.OpensAt = *a.OpensAt
	}
	return res
}
