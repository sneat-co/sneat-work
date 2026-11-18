package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// MaxRecoverySkew is how far ahead of the room's clock an IntentFailure.At
// may be (the enqueuing instance's clock was ahead): within it the failure is
// ErrServiceUnavailable (retry later), beyond it ErrInvalidRequest.
const MaxRecoverySkew = time.Minute

var (
	errIntentInFlight = errors.New("room4meetingus: the intent may still be in flight")
	errClockAhead     = errors.New("room4meetingus: the press is ahead of the room's clock")
)

// SettleIntentFailure is the owning operation behind IntentRecovery: the
// delayed host task calls it with the IntentFailure the hook received, once
// storage is back. In ONE transaction (every read before the one write) it
// decides the press at f.At exactly as an entry's first transaction (tx1)
// would, through the same functions (pressVerdict, newRoomVerdict,
// joinVerdict): the product's EntryAuthority (through the read-only view)
// with MinDecisionHorizon, the schedule and window, the final seconds, a
// revocation, and the room and its current epoch as they were at f.At (an
// epoch whose close began after f.At was open then). Only what depends on
// the room's load at that moment (devices, gate capacity, the request
// budget) cannot be rebuilt and is not judged. It then stores the attempt
// the entry would have ended with, with tx1's reason, state and review flag:
//
//   - admissible (the authority allowed the person and nothing refused
//     them): refused_service, storage_unavailable, counting toward session
//     review (the storage failure stopped an admissible person);
//   - refused by tx1's rules with a policy reason: refused_policy with it;
//   - refused with a service reason other than authority_unavailable (a
//     malformed schedule, another provider account): refused_service with it;
//   - the authority, schedule or storage could not be read, or the decision
//     is malformed (authority_unavailable): nothing is written and the error
//     is ErrServiceUnavailable; the task retries later (the requester stays
//     unverified, so nothing that could force review is stored).
//
// An existing attempt: a terminal one is returned unchanged (idempotent
// replay, also after the client retried the same request id); a received one
// younger than the work and settle timeouts may still be in flight
// (ErrServiceUnavailable: retry later); an older received one that never
// reached an admission (the failed write committed after all) is settled as
// above; an older one bound to an admission is returned as received (nil):
// it is left to the later reconciliation of abandoned admissions.
//
// ErrInvalidRequest (a malformed failure, an unbound product, a request id
// already used for another room, a press more than MaxRecoverySkew ahead) is
// final when produced by validation. Storage errors retain their cause and
// wrap ErrServiceUnavailable even if that cause is ErrInvalidRequest; transport
// consumers should use SettleIntentFailureOutcome, never sentinel inference.
// RequesterVerified is never trusted: a failure
// claiming it is invalid. The payload is not signed: the host must accept it
// only from its own IntentRecovery hook (see the README).
func (s *Service) SettleIntentFailure(ctx context.Context, f IntentFailure) (StatusResult, error) {
	outcome, err := s.SettleIntentFailureOutcome(ctx, f)
	if err != nil {
		return StatusResult{}, err
	}
	if outcome.InvalidRequest {
		return StatusResult{}, ErrInvalidRequest
	}
	return outcome.Status, nil
}

// IntentSettlementOutcome distinguishes owning terminal validation facts from
// errors. InvalidRequest is true only for direct input validation or an actual
// attempt belonging to another location. It is never inferred from an error.
// Status and InvalidRequest are mutually exclusive; every error returns zero.
type IntentSettlementOutcome struct {
	Status         StatusResult
	InvalidRequest bool
}

// SettleIntentFailureOutcome is the transport-facing settlement API. A nil error
// is terminal (including InvalidRequest); every error must remain retryable.
// Infrastructure errors can wrap ErrInvalidRequest: never classify by sentinel.
func (s *Service) SettleIntentFailureOutcome(ctx context.Context, f IntentFailure) (IntentSettlementOutcome, error) {
	b, ok := s.cf.products[f.Product]
	user, req, cut := strings.Cut(f.AttemptID, "~")
	loc := Location{Product: f.Product, SpaceID: f.SpaceID, MeetingID: f.MeetingID}
	now := s.now()
	switch {
	case !ok || !loc.valid() || !cut || user != f.UserID || !idPattern.MatchString(user) || !requestIDPattern.MatchString(req) ||
		f.Role != c.RoleParticipant || f.RequesterVerified || f.At.IsZero() || f.At.After(now.Add(MaxRecoverySkew)):
		return IntentSettlementOutcome{InvalidRequest: true}, nil
	case f.At.After(now):
		return IntentSettlementOutcome{}, fmt.Errorf("%w: %w", ErrServiceUnavailable, errClockAhead)
	}
	var res StatusResult
	var invalid bool
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		res, invalid = StatusResult{}, false
		att := &AttemptRecord{}
		rec := record.NewRecordWithData(AttemptKey(f.AttemptID), att)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if rec.Exists() {
			switch {
			case att.location() != loc:
				invalid = true
				return nil
			case att.terminal():
				res = attemptStatus(att)
				return nil
			case now.Before(att.ReceivedAt.Add(s.cf.work + s.cf.settle)):
				return errIntentInFlight
			case att.Epoch > 0:
				res = attemptStatus(att) // bound to an admission: the later reconciliation's
				return nil
			}
		} else {
			*att = AttemptRecord{UserID: user, Product: string(loc.Product), SpaceID: string(loc.SpaceID), MeetingID: loc.MeetingID,
				Role: f.Role, State: AttemptReceived, ReceivedAt: f.At}
		}
		r, excluded, opensAt, err := s.decidePress(ctx, tx, b, user, loc, f.At)
		if err != nil {
			return err
		}
		att.ReviewExcluded, att.OpensAt = excluded, opensAt
		if err := putAttempt(ctx, tx, att, rec, attemptStateFor(r), r, now); err != nil {
			return err
		}
		res = attemptStatus(att)
		return nil
	})
	if err != nil {
		return IntentSettlementOutcome{}, fmt.Errorf("%w: %w", ErrServiceUnavailable, err)
	}
	return IntentSettlementOutcome{Status: res, InvalidRequest: invalid}, nil
}

// decidePress is tx1's decision about a press at `at` (reads only): the
// reason to record (storage_unavailable for an admissible person), the
// review flag and the opening instant tx1 would store. An unverified
// requester (authority_unavailable) is errAuthority: nothing may be stored.
func (s *Service) decidePress(ctx context.Context, tx dal.ReadTransaction, b ProductBinding, user string, loc Location, at time.Time) (
	r c.Reason, excluded bool, opensAt *time.Time, err error) {
	v, err := s.authorize(ctx, tx, b, user, loc, at, c.MinDecisionHorizon)
	if err != nil {
		return "", false, nil, err
	}
	if r, excluded = pressVerdict(v, at); r == "" {
		if r, err = revocation(ctx, tx, loc, user); err != nil {
			return "", false, nil, err
		}
		excluded = r != "" // revoked (C3): as tx1, excluded
	}
	if r == "" {
		if r, err = s.roomVerdict(ctx, tx, loc, v, user, at); err != nil {
			return "", false, nil, err
		}
	}
	switch {
	case r == c.ReasonAuthorityUnavailable:
		return "", false, nil, errAuthority // a malformed decision verifies nobody
	case r == "":
		r = c.ReasonStorageUnavailable // admissible: the failed intent write is what stopped them
	case r == c.ReasonOpensLater && !v.sched.OpensAt.IsZero():
		t := v.sched.OpensAt
		opensAt = &t
	}
	return r, excluded, opensAt, nil
}

// roomVerdict reads the room and its current epoch and judges a press at
// `at` against them as tx1 does (newRoomVerdict, joinVerdict), the gate as
// it was at `at`.
func (s *Service) roomVerdict(ctx context.Context, tx dal.ReadTransaction, loc Location, v verdict, user string, at time.Time) (c.Reason, error) {
	room := &RoomRecord{}
	roomRec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{roomRec}); err != nil {
		return "", err
	}
	if !roomRec.Exists() {
		return newRoomVerdict(v), nil
	}
	g, _, err := readGate(ctx, tx, loc, room.CurrentEpoch) // a room without its gate is errStorage, as in tx1
	if err != nil {
		return "", err
	}
	r, _, _ := s.joinVerdict(g.asOf(at), room.CurrentEpoch, v, user, at)
	return r, nil
}

// attemptStatus is the Status answer of a stored attempt (without its admission).
func attemptStatus(a *AttemptRecord) StatusResult {
	res := StatusResult{Attempt: a.State, Reason: a.Reason, Class: a.Class}
	if a.OpensAt != nil {
		res.OpensAt = *a.OpensAt
	}
	return res
}
