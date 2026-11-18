package room4meetingus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func TestStageInvalidationAfterCommitAndRetry(t *testing.T) {
	var e *env
	var revisions []int
	e = newEnv(t, WithStageInvalidation(func(ctx context.Context, sub c.Subject) {
		if sub != stageSubject {
			t.Fatalf("invalidation subject: %+v", sub)
		}
		st, err := e.svc.Stage(ctx, sub)
		if err != nil || st == nil {
			t.Fatalf("stage not committed at notification: %+v, %v", st, err)
		}
		revisions = append(revisions, st.Rev)
	}))
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.setStage(stageChange(0, "u1"))
	if len(revisions) != 1 || revisions[0] != 1 {
		t.Fatalf("initial commit hints: %v", revisions)
	}
	if _, err := e.svc.SetStage(e.ctx, stageChange(0)); !errors.Is(err, c.ErrStageConflict) || len(revisions) != 1 {
		t.Fatalf("rejected stage: %v, hints=%v", err, revisions)
	}

	db := &retryDB{recDB: e.db}
	replaceCtx := facade.WithSneatDB(e.ctx, db)
	if stage, err := e.svc.SetStage(replaceCtx, stageChange(1)); err != nil || stage.Rev != 2 {
		t.Fatalf("retried stage: %+v, %v", stage, err)
	}
	if db.attempts.Load() != 2 || len(revisions) != 2 || revisions[1] != 2 {
		t.Fatalf("retried commit: attempts=%d hints=%v", db.attempts.Load(), revisions)
	}
}

func TestStageInvalidationOnlyForFirstRevocation(t *testing.T) {
	var e *env
	key := RevocationKey(loc, "u1")
	calls := 0
	e = newEnv(t, WithStageInvalidation(func(_ context.Context, sub c.Subject) {
		var r RevocationRecord
		if sub != stageSubject || !e.get(key, &r) || r.Reason != c.ReasonNotFound {
			t.Fatalf("observer did not see the committed revocation: subject=%+v record=%+v", sub, r)
		}
		calls++
	}))
	e.revoke("u1", c.ReasonNotFound)
	if calls != 1 {
		t.Fatalf("first revocation hints: %d", calls)
	}
	e.revoke("u1", c.ReasonNotFound)
	e.revoke("u1", c.ReasonRevokedMisconduct)
	var r RevocationRecord
	if !e.get(key, &r) || r.Reason != c.ReasonNotFound || calls != 1 {
		t.Fatalf("duplicate changed revocation or notified: record=%+v hints=%d", r, calls)
	}
}

func TestStageInvalidationCallerOwnedTransactionsStaySilent(t *testing.T) {
	e := newEnv(t, WithStageInvalidation(func(context.Context, c.Subject) {
		t.Fatal("caller-owned transaction emitted an invalidation")
	}))
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	if err := e.svc.rw(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := e.svc.SetStageInTx(ctx, tx, stageChange(0, "u1"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.rw(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return e.svc.RevokeInTx(ctx, tx, revocationOf("u1", c.ReasonRevokedMisconduct))
	}); err != nil {
		t.Fatal(err)
	}
	st, err := e.svc.Stage(e.ctx, stageSubject)
	var r RevocationRecord
	if err != nil || st == nil || st.Rev != 1 || !e.get(RevocationKey(loc, "u1"), &r) {
		t.Fatalf("caller-owned writes did not commit: stage=%+v err=%v revocation=%+v", st, err, r)
	}
}

type rejectInvalidationCommitDB struct{ dal.DB }

func (d rejectInvalidationCommitDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := work(ctx, tx); err != nil {
			return err
		}
		return errRetryAttempt
	}, opts...)
}

func TestStageInvalidationFailedCommitStaysSilent(t *testing.T) {
	e := newEnv(t, WithStageInvalidation(func(context.Context, c.Subject) {
		t.Fatal("rolled-back transaction emitted an invalidation")
	}))
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	ctx := facade.WithSneatDB(e.ctx, rejectInvalidationCommitDB{e.db})
	if _, err := e.svc.SetStage(ctx, stageChange(0, "u1")); !errors.Is(err, errRetryAttempt) {
		t.Fatalf("stage rollback: %v", err)
	}
	if err := e.svc.Revoke(ctx, revocationOf("u1", c.ReasonRevokedMisconduct)); !errors.Is(err, errRetryAttempt) {
		t.Fatalf("revocation rollback: %v", err)
	}
	st, err := e.svc.Stage(e.ctx, stageSubject)
	var r RevocationRecord
	if err != nil || st != nil || e.get(RevocationKey(loc, "u1"), &r) {
		t.Fatalf("rollback left data: stage=%+v err=%v revocation=%+v", st, err, r)
	}
}

func TestStageInvalidationRevocationRetryFindsCommittedDuplicate(t *testing.T) {
	e := newEnv(t, WithStageInvalidation(func(context.Context, c.Subject) {
		t.Fatal("revocation no-op on retry emitted an invalidation")
	}))
	key := RevocationKey(loc, "u1")
	reads, writes := 0, 0
	e.db.fault = func(op, path string) error {
		if path != key.String() {
			return nil
		}
		switch op {
		case "read":
			reads++
		case "write":
			writes++
			if writes == 1 {
				// Commit another revocation after the first attempt read
				// the key. The memory adapter retries the conflicting write.
				e.put(key, &RevocationRecord{UserID: "u1", Reason: c.ReasonNotFound, RevokedAt: e.clk.Now()})
			}
		}
		return nil
	}
	e.revoke("u1", c.ReasonRevokedMisconduct)
	e.db.fault = nil
	var r RevocationRecord
	if reads != 2 || writes != 1 || !e.get(key, &r) || r.Reason != c.ReasonNotFound {
		t.Fatalf("retry did not preserve the first committed revocation: reads=%d writes=%d record=%+v", reads, writes, r)
	}
}

func TestStageInvalidationObserverPanicKeepsCommittedStage(t *testing.T) {
	e := newEnv(t, WithStageInvalidation(func(context.Context, c.Subject) {
		panic("synthetic observer panic")
	}))
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	committed := e.setStage(stageChange(0, "u1"))
	st, err := e.svc.Stage(e.ctx, stageSubject)
	if err != nil || st == nil || st.Rev != committed.Rev {
		t.Fatalf("stage after observer panic: %+v, %v", st, err)
	}
}
