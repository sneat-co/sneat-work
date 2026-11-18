// Copyright 2026 Sneat.co
package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"
	"testing"
)

func TestRecoveryDomainShapedStorageIsRetryable(t *testing.T) {
	for _, fault := range []error{ErrInvalidRequest, fmt.Errorf("storage: %w", ErrInvalidRequest)} {
		for _, op := range []string{"read", "write"} {
			t.Run(op+fault.Error(), func(t *testing.T) {
				e := newEnv(t)
				e.clk.Set(tStart)
				f := failIntent(t, e, "u1", 1)
				before := e.db.writtenJSON()
				e.db.fault = func(actual, key string) error {
					if actual == op {
						return fault
					}
					return nil
				}
				_, err := e.svc.SettleIntentFailure(e.ctx, f)
				if !errors.Is(err, ErrServiceUnavailable) || !errors.Is(err, fault) || before != e.db.writtenJSON() {
					t.Fatalf("storage must retry without write: %v", err)
				}
			})
		}
	}
}

func TestRecoveryExplicitOutcome(t *testing.T) {
	for _, mode := range []string{"invalid", "mismatch", "success", "replay", "read", "write", "transaction", "future"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			e.clk.Set(tStart)
			f := failIntent(t, e, "u1", 1)
			switch mode {
			case "invalid":
				f.RequesterVerified = true
			case "mismatch":
				e.put(AttemptKey(f.AttemptID), &AttemptRecord{Product: string(product), SpaceID: string(space), MeetingID: "another"})
			case "replay":
				if _, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil {
					t.Fatal(err)
				}
			case "read", "write":
				e.db.fault = func(op, key string) error {
					if op == mode {
						return fmt.Errorf("DAL: %w", ErrInvalidRequest)
					}
					return nil
				}
			case "transaction":
				e.db.failRW = func(int) error { return ErrInvalidRequest }
			case "future":
				f.At = f.At.Add(MaxRecoverySkew / 2)
			}
			before := e.db.writtenJSON()
			out, err := e.svc.SettleIntentFailureOutcome(e.ctx, f)
			switch mode {
			case "invalid", "mismatch":
				if err != nil || !out.InvalidRequest || out.Status != (StatusResult{}) {
					t.Fatal(out, err)
				}
			case "success", "replay":
				if err != nil || out.InvalidRequest || out.Status.Attempt != AttemptRefusedService {
					t.Fatal(out, err)
				}
			default:
				if !errors.Is(err, ErrServiceUnavailable) || out != (IntentSettlementOutcome{}) {
					t.Fatal(out, err)
				}
			}
			if mode != "success" && before != e.db.writtenJSON() {
				t.Fatal("unexpected writes")
			}
		})
	}
}

type recoveryRetryDB struct {
	dal.DB
	after       func()
	commitError error
}

func (d recoveryRetryDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	abort := errors.New("synthetic conflict")
	err := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return abort
	}, opts...)
	if !errors.Is(err, abort) {
		return err
	}
	if d.commitError != nil {
		return d.commitError
	}
	d.after()
	return d.DB.RunReadwriteTransaction(ctx, fn, opts...)
}
func TestRecoveryOutcomeDoesNotLeakAbortedInvalidFact(t *testing.T) {
	for _, fail := range []bool{false, true} {
		e := newEnv(t)
		e.clk.Set(tStart)
		f := failIntent(t, e, "u1", 1)
		e.put(AttemptKey(f.AttemptID), &AttemptRecord{Product: string(product), SpaceID: string(space), MeetingID: "another"})
		d := recoveryRetryDB{DB: e.db, after: func() {
			if err := e.db.DB.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Delete(ctx, AttemptKey(f.AttemptID))
			}); err != nil {
				t.Fatal(err)
			}
		}}
		if fail {
			d.commitError = ErrInvalidRequest
		}
		out, err := e.svc.SettleIntentFailureOutcome(facade.WithSneatDB(e.ctx, d), f)
		if fail {
			if !errors.Is(err, ErrServiceUnavailable) || out != (IntentSettlementOutcome{}) {
				t.Fatal(out, err)
			}
		} else if err != nil || out.InvalidRequest || out.Status.Attempt != AttemptRefusedService {
			t.Fatal(out, err)
		}
	}
}
