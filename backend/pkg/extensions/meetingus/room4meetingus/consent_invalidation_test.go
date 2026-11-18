package room4meetingus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func TestConsentInvalidationCommittedWithdrawalAndReplay(t *testing.T) {
	e := newEnv(t)
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	calls := 0
	e.svc.cf.invalidate = func(ctx context.Context, sub c.Subject) {
		calls++
		if sub != subject {
			t.Fatal(sub)
		}
		at, err := e.svc.Attendee(ctx, sub, "u1")
		if err != nil || at.Consents.Broadcast.Answer != c.ConsentWithdrawn {
			t.Fatal("observer did not see committed withdrawal", at, err)
		}
	}
	for i := 1; i <= 2; i++ {
		e.consent("u1", c.ConsentWithdrawn, "broadcast-v1")
		if calls != i {
			t.Fatalf("successful operation including replay must hint once: %d", calls)
		}
	}
}

func TestConsentInvalidationFailuresAndRetry(t *testing.T) {
	for _, mode := range []string{"read", "write", "aborted", "retry"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			e.consent("u1", c.ConsentYes, "broadcast-v1")
			before := e.storedAttendee("u1")
			calls := 0
			e.svc.cf.invalidate = func(context.Context, c.Subject) { calls++ }
			ctx := e.ctx
			switch mode {
			case "read", "write":
				e.db.fault = failNth(mode, "/attendees/u1", 1)
			default:
				d := recoveryRetryDB{DB: e.db, after: func() {
					if calls != 0 || e.storedAttendee("u1") != before {
						t.Fatal("aborted attempt leaked write or hint")
					}
				}}
				if mode == "aborted" {
					d.commitError = errors.New("commit refused")
				}
				ctx = facade.WithSneatDB(ctx, d)
			}
			_, err := e.svc.SetConsent(ctx, consentOf("u1", c.ConsentWithdrawn, "broadcast-v1"))
			e.db.fault = nil
			if mode == "retry" {
				if err != nil || calls != 1 || e.attendee("u1").Consents.Broadcast.Answer != c.ConsentWithdrawn {
					t.Fatal(calls, err)
				}
			} else if err == nil || calls != 0 || e.storedAttendee("u1") != before {
				t.Fatal("failed transaction leaked hint/write", calls, err)
			}
		})
	}
}

func TestConsentInvalidationPreparedOwnerAndOptionalObserver(t *testing.T) {
	e := newEnv(t)
	e.consent("u1", c.ConsentYes, "broadcast-v1") // nil observer remains compatible
	calls := 0
	e.svc.cf.invalidate = func(context.Context, c.Subject) { calls++ }
	err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := e.svc.PrepareConsentInTx(ctx, tx, consentOf("u1", c.ConsentWithdrawn, "broadcast-v1"))
		if err != nil {
			return err
		}
		if calls != 0 {
			t.Fatal("prepare notified before owner commit")
		}
		if err = plan.Apply(ctx, tx); err != nil {
			return err
		}
		if calls != 0 {
			t.Fatal("Apply notified before owner commit")
		}
		return nil
	})
	if err != nil || calls != 0 || e.attendee("u1").Consents.Broadcast.Answer != c.ConsentWithdrawn {
		t.Fatal(calls, err)
	}
	// An outer transaction owner chooses when to hint; prepared writes never do.
	e.svc.notifyStageInvalidation(e.ctx, subject)
	if calls != 1 {
		t.Fatal(calls)
	}
}

type consentCommitContextDB struct {
	dal.DB
	afterCommit func()
}

func (d consentCommitContextDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	err := d.DB.RunReadwriteTransaction(ctx, fn, opts...)
	if err == nil {
		d.afterCommit()
	}
	return err
}
func TestConsentInvalidationRetainsCanceledCallerContext(t *testing.T) {
	e := newEnv(t)
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	ctx = facade.WithSneatDB(ctx, consentCommitContextDB{DB: e.db, afterCommit: cancel})
	calls := 0
	e.svc.cf.invalidate = func(got context.Context, sub c.Subject) {
		calls++
		if got != ctx || !errors.Is(got.Err(), context.Canceled) || sub != subject {
			t.Fatal("hint replaced caller context")
		}
	}
	if _, err := e.svc.SetConsent(ctx, consentOf("u1", c.ConsentWithdrawn, "broadcast-v1")); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || e.attendee("u1").Consents.Broadcast.Answer != c.ConsentWithdrawn {
		t.Fatal(calls)
	}
}
