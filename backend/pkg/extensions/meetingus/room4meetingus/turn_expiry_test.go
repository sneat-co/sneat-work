package room4meetingus

import (
	"context"
	"errors"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type expiryFunc func(context.Context, dal.ReadwriteTransaction, c.Subject, c.Stage, time.Time) (c.TurnExpiryPlan, error)

func (f expiryFunc) PrepareTurnExpiryInTx(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, st c.Stage, at time.Time) (c.TurnExpiryPlan, error) {
	return f(ctx, tx, sub, st, at)
}
func expiryEnv(t *testing.T) (*env, c.Stage) {
	e, st, _ := promptEnv(t)
	var room RoomRecord
	e.get(RoomKey(loc), &room)
	room.CurrentEpoch = 1
	e.put(RoomKey(loc), &room)
	e.put(EpochKey(loc, 1), &GateRecord{State: GateClosed})
	b := e.svc.cf.products[product]
	b.TurnExpiry = expiryFunc(func(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, old c.Stage, at time.Time) (c.TurnExpiryPlan, error) {
		ch := c.StageChange{Subject: sub, Rev: old.Rev, By: string(product), Prompt: old.Prompt, OnAir: slices.DeleteFunc(slices.Clone(old.OnAir), func(uid string) bool { return uid == old.Turn.UserID })}
		w, err := e.svc.PrepareStageInTx(ctx, tx, ch)
		return c.TurnExpiryPlan{Write: w}, err
	})
	e.svc.cf.products[product] = b
	return e, st
}
func acceptExpiryTurn(e *env, st c.Stage) c.Stage {
	ch := stageChange(st.Rev, "host01")
	ch.OnAir = append(ch.OnAir, "user1")
	ch.Turn = &c.StageTurn{UserID: "user1", PromptID: "prompt1", EndsAt: e.clk.Now().Add(time.Minute)}
	return e.setStage(ch)
}
func TestTurnExpirySchedulesAndRepairsClosedGate(t *testing.T) {
	e, st := expiryEnv(t)
	st = acceptExpiryTurn(e, st)
	row, ok := e.sweepQueued(1)
	if !ok || row.DueAt.After(e.clk.Now()) {
		t.Fatalf("accepted turn has no deadline: %+v queued=%v", row, ok)
	}
	// A crash after the stage commit still leaves ready durable work. The
	// first sweep consumes it and persists the exact future turn deadline.
	fresh, err := New(func(cf *config) { *cf = e.svc.cf })
	if err != nil {
		t.Fatal(err)
	}
	e.svc = fresh // no timers or in-process work from the accepting service survive
	first := e.tick()
	if first.More || !first.NextDueAt.Equal(st.Turn.EndsAt) {
		t.Fatal(first)
	}
	e.clk.Set(st.Turn.EndsAt)
	e.tick()
	got, err := e.svc.Stage(e.ctx, subject)
	if err != nil || got.Turn != nil || slices.Contains(got.OnAir, "user1") || !slices.Contains(got.OnAir, "host01") {
		t.Fatal("T10 not applied", got, err)
	}
	if _, ok = e.sweepQueued(1); ok {
		t.Fatal("consumed deadline remains queued")
	}
}
func TestTurnExpiryExplicitSweepRepairsMissingGate(t *testing.T) {
	e, st := expiryEnv(t)
	st = acceptExpiryTurn(e, st)
	if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, EpochKey(loc, 1)) }); err != nil {
		t.Fatal(err)
	}
	e.clk.Set(st.Turn.EndsAt)
	if _, err := e.svc.SweepRoom(e.ctx, loc); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.Stage(e.ctx, subject)
	if got.Turn != nil {
		t.Fatal("missing gate discarded product obligation", got)
	}
}

func TestTurnExpiryNoConsumerUnchanged(t *testing.T) {
	e, st, _ := promptEnv(t)
	st = acceptExpiryTurn(e, st) // legacy stage-only rooms have no epoch
	e.clk.Set(st.Turn.EndsAt)
	if _, ok := e.sweepQueued(0); ok {
		t.Fatal("nil consumer queued work")
	}
	before := e.db.writtenJSON()
	e.tick()
	if before != e.db.writtenJSON() {
		t.Fatal("nil consumer mutated room")
	}
}
func TestTurnExpiryEarlyAndOldEpoch(t *testing.T) {
	for _, mode := range []string{"early", "old-epoch", "no-stage", "no-turn", "no-room"} {
		t.Run(mode, func(t *testing.T) {
			e, st := expiryEnv(t)
			st = acceptExpiryTurn(e, st)
			epoch := 1
			switch mode {
			case "old-epoch":
				epoch = 2
				e.clk.Set(st.Turn.EndsAt)
			case "no-stage":
				e.put(RoomKey(loc), &RoomRecord{CurrentEpoch: 1})
			case "no-turn":
				e.put(RoomKey(loc), &RoomRecord{CurrentEpoch: 1, Stage: &c.Stage{Rev: 3}})
			case "no-room":
				_ = e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, RoomKey(loc)) })
			}
			b := e.svc.cf.products[product]
			b.TurnExpiry = expiryFunc(func(context.Context, dal.ReadwriteTransaction, c.Subject, c.Stage, time.Time) (c.TurnExpiryPlan, error) {
				t.Fatal("unexpected expiry")
				return c.TurnExpiryPlan{}, nil
			})
			e.svc.cf.products[product] = b
			out, err := e.svc.sweepEpoch(e.ctx, loc, epoch)
			if err != nil || out.TurnsExpired != 0 {
				t.Fatal(out, err)
			}
			if mode == "early" && !out.NextDue.Equal(st.Turn.EndsAt) {
				t.Fatal(out)
			}
		})
	}
}
func TestTurnExpiryRollbackAndDeferredRetry(t *testing.T) {
	for _, mode := range []string{"prepare", "room-write", "queue-delete", "product-write"} {
		t.Run(mode, func(t *testing.T) {
			e, st := expiryEnv(t)
			st = acceptExpiryTurn(e, st)
			e.clk.Set(st.Turn.EndsAt)
			boom := errors.New("synthetic expiry failure")
			b := e.svc.cf.products[product]
			original := b.TurnExpiry
			b.TurnExpiry = expiryFunc(func(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, old c.Stage, now time.Time) (c.TurnExpiryPlan, error) {
				if mode == "prepare" {
					return c.TurnExpiryPlan{}, boom
				}
				plan, err := original.PrepareTurnExpiryInTx(ctx, tx, sub, old, now)
				if err != nil {
					return plan, err
				}
				// Additional owning product reads after stage preparation must still be legal.
				if err = tx.GetMulti(ctx, []record.Record{record.NewRecordWithData(RoomKey(loc), &RoomRecord{})}); err != nil {
					return plan, err
				}
				if mode == "product-write" {
					w := plan.Write
					plan.Write = c.NewStageWrite(w.Stage, func(ctx context.Context) error {
						if err := w.Apply(ctx); err != nil {
							return err
						}
						return boom
					})
				}
				return plan, nil
			})
			e.svc.cf.products[product] = b
			e.db.fault = func(op, key string) error {
				if mode == "room-write" && op == "write" && strings.Contains(key, "/rooms/") {
					return boom
				}
				if mode == "queue-delete" && op == "write" && strings.Contains(key, "roomSweeps") {
					return boom
				}
				return nil
			}
			before := e.db.writtenJSON()
			_, err := e.svc.SweepRoom(e.ctx, loc)
			if !errors.Is(err, boom) || before != e.db.writtenJSON() {
				t.Fatal("partial cleanup", err)
			}
			e.db.fault = nil
			// Tick's callback failure must retain the target and use its normal backoff.
			b.TurnExpiry = expiryFunc(func(context.Context, dal.ReadwriteTransaction, c.Subject, c.Stage, time.Time) (c.TurnExpiryPlan, error) {
				return c.TurnExpiryPlan{}, boom
			})
			e.svc.cf.products[product] = b
			result := e.tick()
			row, _ := e.sweepQueued(1)
			if result.Failures != 1 || result.Deferred != 1 || row.Attempts != 1 || !row.DueAt.After(e.clk.Now()) {
				t.Fatal(result, row)
			}
			b.TurnExpiry = original
			e.svc.cf.products[product] = b
			e.clk.Set(row.DueAt)
			result = e.tick()
			if result.TurnsExpired != 1 {
				t.Fatal(result)
			}
		})
	}
}
func TestTurnExpiryPendingAndDuplicate(t *testing.T) {
	e, st := expiryEnv(t)
	st = acceptExpiryTurn(e, st)
	b := e.svc.cf.products[product]
	original := b.TurnExpiry
	b.TurnExpiry = expiryFunc(func(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, old c.Stage, now time.Time) (c.TurnExpiryPlan, error) {
		p, err := original.PrepareTurnExpiryInTx(ctx, tx, sub, old, now)
		p.CleanupPending = true
		return p, err
	})
	e.svc.cf.products[product] = b
	e.clk.Set(st.Turn.EndsAt)
	result := e.tick()
	if result.TurnsExpired != 1 || result.CleanupPending != 1 || result.More {
		t.Fatal(result)
	}
	before := e.db.writtenJSON()
	out, err := e.svc.SweepRoom(e.ctx, loc)
	if err != nil || out.TurnsExpired != 0 || out.CleanupPending || before != e.db.writtenJSON() {
		t.Fatal(out, err)
	}
}
func TestTurnExpiryPreservesEarlierDueAndRetryMetadata(t *testing.T) {
	for _, offset := range []time.Duration{-time.Minute, 30 * time.Second, 2 * time.Minute} {
		t.Run(offset.String(), func(t *testing.T) {
			e, st := expiryEnv(t)
			due := e.clk.Now().Add(offset)
			row := sweepRecord(loc, 1, due)
			data := row.Data().(*SweepRecord)
			data.Attempts = 2
			data.LastError = "sweep_failed"
			e.put(SweepKey(loc, 1), data)
			st = acceptExpiryTurn(e, st)
			got, _ := e.sweepQueued(1)
			if !got.DueAt.Equal(earlierDue(due, e.clk.Now())) || got.Attempts != 2 || got.LastError != "sweep_failed" {
				t.Fatal(got)
			}
			// An unrelated stage revision must not postpone an already queued obligation.
			ch := stageChange(st.Rev, "host01", "user1")
			ch.Turn = st.Turn
			e.setStage(ch)
			after, _ := e.sweepQueued(1)
			if !reflect.DeepEqual(got, after) {
				t.Fatal(got, after)
			}
		})
	}
}
func TestTurnExpiryRejectsMalformedPlanAndReadFailure(t *testing.T) {
	for _, mode := range []string{"revision", "turn", "prompt", "onair", "by", "at", "read", "empty-write"} {
		t.Run(mode, func(t *testing.T) {
			e, st := expiryEnv(t)
			st = acceptExpiryTurn(e, st)
			e.clk.Set(st.Turn.EndsAt)
			b := e.svc.cf.products[product]
			original := b.TurnExpiry
			b.TurnExpiry = expiryFunc(func(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, old c.Stage, now time.Time) (c.TurnExpiryPlan, error) {
				plan, err := original.PrepareTurnExpiryInTx(ctx, tx, sub, old, now)
				switch mode {
				case "empty-write":
					plan.Write = c.NewStageWrite(plan.Write.Stage, nil)
				case "revision":
					plan.Write.Stage.Rev++
				case "turn":
					plan.Write.Stage.Turn = old.Turn
				case "prompt":
					plan.Write.Stage.Prompt = &c.StagePrompt{PromptID: "unexpected"}
				case "onair":
					plan.Write.Stage.OnAir = nil
				case "by":
					plan.Write.Stage.By = "user1"
				case "at":
					plan.Write.Stage.At = time.Time{}
				}
				return plan, err
			})
			e.svc.cf.products[product] = b
			if mode == "read" {
				e.db.fault = failNth("read", "/rooms/", 2)
			}
			before := e.db.writtenJSON()
			_, err := e.svc.sweepEpoch(e.ctx, loc, 1)
			if err == nil || before != e.db.writtenJSON() {
				t.Fatal("malformed plan wrote", err)
			}
		})
	}
}

func TestTurnExpiryQueuePreparationFaults(t *testing.T) {
	for _, mode := range []string{"no-epoch", "read", "write"} {
		t.Run(mode, func(t *testing.T) {
			e, st := expiryEnv(t)
			if mode == "no-epoch" {
				var room RoomRecord
				e.get(RoomKey(loc), &room)
				room.CurrentEpoch = 0
				e.put(RoomKey(loc), &room)
			} else {
				e.db.fault = failNth(mode, "roomSweeps", 1)
			}
			before := e.db.writtenJSON()
			ch := stageChange(st.Rev, "host01", "user1")
			ch.Turn = &c.StageTurn{UserID: "user1", PromptID: "prompt1", EndsAt: e.clk.Now().Add(time.Minute)}
			_, err := e.svc.SetStage(e.ctx, ch)
			if err == nil || before != e.db.writtenJSON() {
				t.Fatal(err)
			}
		})
	}
}
func TestTurnExpiryRestoreDoesNotPostponeParkedWork(t *testing.T) {
	for _, future := range []bool{false, true} {
		e, st := expiryEnv(t)
		acceptExpiryTurn(e, st)
		id := sweepID(loc, 1)
		parked := sweepRecord(loc, 1, e.clk.Now().Add(-time.Minute)).Data().(*SweepRecord)
		parked.Attempts = MaxSweepAttempts
		at := e.clk.Now().Add(-ParkedRetryAfter)
		parked.ParkedAt = &at
		parked.LastError = "sweep_failed"
		e.put(ParkedSweepKey(id), parked)
		live, _ := e.sweepQueued(1)
		if future {
			live.DueAt = e.clk.Now().Add(time.Minute)
			live.Due = dueKey(live.Product, live.DueAt, id)
			e.put(SweepKey(loc, 1), &live)
		}
		if !future {
			live.DueAt = e.clk.Now().Add(-time.Second)
			live.Due = dueKey(live.Product, live.DueAt, id)
			e.put(SweepKey(loc, 1), &live)
		}
		if n := e.svc.restoreRow(e.ctx, sweepRow{SweepRecord: *parked, id: id}, false); n != 1 {
			t.Fatal(n)
		}
		got, _ := e.sweepQueued(1)
		if got.DueAt.After(e.clk.Now()) {
			t.Fatal("parked obligation postponed", got)
		}
	}
}
func TestTurnExpiryPreservesFutureLifecycleTrigger(t *testing.T) {
	e, st := expiryEnv(t)
	st = acceptExpiryTurn(e, st)
	earlier := e.clk.Now().Add(20 * time.Second)
	e.put(SweepKey(loc, 1), sweepRecord(loc, 1, earlier).Data())
	out, err := e.svc.SweepRoom(e.ctx, loc)
	if err != nil || !out.NextDue.Equal(earlier) {
		t.Fatal(out, err)
	}
	e.clk.Set(earlier)
	result := e.tick()
	if result.More || !result.NextDueAt.Equal(st.Turn.EndsAt) {
		t.Fatal("consumed trigger spins", result)
	}
}
func TestTurnExpiryImmediateTriggersPreserveEarlierWork(t *testing.T) {
	for _, mode := range []string{"schedule", "revoke", "read-error"} {
		t.Run(mode, func(t *testing.T) {
			e, st := expiryEnv(t)
			acceptExpiryTurn(e, st)
			at := e.clk.Now().Add(-time.Minute)
			e.put(SweepKey(loc, 1), sweepRecord(loc, 1, at).Data())
			before := e.db.writtenJSON()
			if mode == "read-error" {
				e.db.fault = failNth("read", "roomSweeps", 1)
			}
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				switch mode {
				case "schedule", "read-error":
					return e.svc.ScheduleChangedInTx(ctx, tx, c.ScheduleChange{Subject: subject, Cancelled: true})
				default:
					return e.svc.RevokeInTx(ctx, tx, revocationOf("user1", c.ReasonRevokedMisconduct))
				}
			})
			if mode == "read-error" {
				if err == nil || before != e.db.writtenJSON() {
					t.Fatal(err)
				}
				return
			}
			row, _ := e.sweepQueued(1)
			if err != nil || !row.DueAt.Equal(at) {
				t.Fatal(row, err)
			}
		})
	}
}

func TestTurnExpiryTriggerReadFaults(t *testing.T) {
	for _, remove := range []bool{false, true} {
		e, st := expiryEnv(t)
		acceptExpiryTurn(e, st)
		e.db.fault = failNth("read", "roomSweeps", 1)
		before := e.db.writtenJSON()
		err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if !remove {
				return e.svc.RevokeInTx(ctx, tx, revocationOf("user1", c.ReasonRevokedMisconduct))
			}
			w, err := e.svc.PrepareRemovalInTx(ctx, tx, removalOf("user1", "host01", c.ReasonRevokedMisconduct))
			if err != nil {
				return err
			}
			return w.Apply(ctx, tx)
		})
		if err == nil || before != e.db.writtenJSON() {
			t.Fatal(err)
		}
	}
}
func TestTurnExpiryPreservesDetachedSecondPrompt(t *testing.T) {
	e, st := expiryEnv(t)
	st = acceptExpiryTurn(e, st)
	ch := stageChange(st.Rev, "host01", "user1")
	ch.Turn = st.Turn
	ch.Prompt = &c.StagePrompt{PromptID: "next", UserID: "user2", QuestionID: "question2"}
	st = e.setStage(ch)
	stamp := e.clk.Now()
	st.Prompt.ExtendedAt = &stamp
	var room RoomRecord
	e.get(RoomKey(loc), &room)
	room.Stage = &st
	e.put(RoomKey(loc), &room)
	b := e.svc.cf.products[product]
	original := b.TurnExpiry
	b.TurnExpiry = expiryFunc(func(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, old c.Stage, now time.Time) (c.TurnExpiryPlan, error) {
		plan, err := original.PrepareTurnExpiryInTx(ctx, tx, sub, old, now)
		old.OnAir[0] = "mutated"
		old.Prompt.UserID = "mutated"
		*old.Prompt.ExtendedAt = time.Time{}
		old.Turn.UserID = "mutated"
		return plan, err
	})
	e.svc.cf.products[product] = b
	e.clk.Set(st.Turn.EndsAt)
	out, err := e.svc.SweepRoom(e.ctx, loc)
	got, _ := e.svc.Stage(e.ctx, subject)
	if err != nil || out.TurnsExpired != 1 || !reflect.DeepEqual(st.Prompt, got.Prompt) {
		t.Fatal(out, got, err)
	}
}
func TestTurnExpiryRolloverCarriesDeadlineAndQueueReadFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		e, _, _ := twoConnected(t)
		b := e.svc.cf.products[product]
		b.TurnExpiry = expiryFunc(func(context.Context, dal.ReadwriteTransaction, c.Subject, c.Stage, time.Time) (c.TurnExpiryPlan, error) {
			t.Fatal("early expiry")
			return c.TurnExpiryPlan{}, nil
		})
		e.svc.cf.products[product] = b
		e.promptStage()
		st := e.setStage(acceptChange(1, e.clk.Now().Add(2*time.Second)))
		e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed })
		if fail {
			e.db.fault = failNth("read", "roomSweeps", 1)
		}
		res, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(3), Role: c.RoleParticipant})
		if fail {
			if err != nil || res.Reason != c.ReasonStorageUnavailable {
				t.Fatal(res)
			}
			continue
		}
		row, ok := e.sweepQueued(2)
		if err != nil || res.Outcome != OutcomeAdmitted || !ok || row.DueAt.After(st.Turn.EndsAt) {
			t.Fatal(res, row, err)
		}
	}
}

func TestTurnExpiryConcurrentSweepsAndReplacementFence(t *testing.T) {
	e, st := expiryEnv(t)
	st = acceptExpiryTurn(e, st)
	var preparationAttempts atomic.Int32
	bothPrepared := make(chan struct{})
	b := e.svc.cf.products[product]
	original := b.TurnExpiry
	b.TurnExpiry = expiryFunc(func(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, old c.Stage, now time.Time) (c.TurnExpiryPlan, error) {
		// Both first attempts have read the same due turn before either can
		// apply. A conflict may retry preparation; only committed effects count.
		n := preparationAttempts.Add(1)
		if n == 2 {
			close(bothPrepared)
		}
		if n <= 2 {
			select {
			case <-bothPrepared:
			case <-ctx.Done():
				return c.TurnExpiryPlan{}, ctx.Err()
			}
		}
		return original.PrepareTurnExpiryInTx(ctx, tx, sub, old, now)
	})
	e.svc.cf.products[product] = b
	// An old ready row must preserve a replacement turn whose end is still future.
	var room RoomRecord
	e.get(RoomKey(loc), &room)
	replacement := *room.Stage.Turn
	replacement.PromptID = "replacement"
	replacement.EndsAt = st.Turn.EndsAt.Add(time.Minute)
	room.Stage.Turn = &replacement
	room.Stage.Rev++
	e.put(RoomKey(loc), &room)
	e.clk.Set(st.Turn.EndsAt)
	out, err := e.svc.SweepRoom(e.ctx, loc)
	if err != nil || out.TurnsExpired != 0 || !out.NextDue.Equal(replacement.EndsAt) || preparationAttempts.Load() != 0 {
		t.Fatal(out, err)
	}
	beforeExpiry, err := e.svc.Stage(e.ctx, subject)
	if err != nil || !reflect.DeepEqual(beforeExpiry, room.Stage) {
		t.Fatal("replacement changed early", beforeExpiry, err)
	}
	e.clk.Set(replacement.EndsAt)
	// The bound escapes a broken barrier; no sleeps choose the interleaving.
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	type result struct {
		out SweepOutcome
		err error
	}
	done := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() { <-start; out, err := e.svc.SweepRoom(ctx, loc); done <- result{out, err} }()
	}
	close(start)
	committed := 0
	for i := 0; i < 2; i++ {
		r := <-done
		if r.err != nil || r.out.TurnsExpired < 0 || r.out.TurnsExpired > 1 {
			t.Fatal(r.out, r.err)
		}
		committed += r.out.TurnsExpired
	}
	if preparationAttempts.Load() < 2 || committed != 1 {
		t.Fatal("attempts/committed", preparationAttempts.Load(), committed)
	}
	got, err := e.svc.Stage(e.ctx, subject)
	wantOnAir := slices.DeleteFunc(slices.Clone(room.Stage.OnAir), func(uid string) bool { return uid == replacement.UserID })
	if err != nil || got.Turn != nil || got.Rev != room.Stage.Rev+1 || !slices.Equal(got.OnAir, wantOnAir) || !reflect.DeepEqual(got.Prompt, room.Stage.Prompt) {
		t.Fatal("committed replacement expiry", got, err)
	}
	replayed, err := e.svc.SweepRoom(e.ctx, loc)
	if err != nil || replayed.TurnsExpired != 0 {
		t.Fatal("replay", replayed, err)
	}
	afterReplay, err := e.svc.Stage(e.ctx, subject)
	if err != nil || !reflect.DeepEqual(afterReplay, got) {
		t.Fatal("replay changed stage", afterReplay, err)
	}
	if _, queued := e.sweepQueued(1); queued {
		t.Fatal("expired closed-epoch obligation remains queued")
	}
}
