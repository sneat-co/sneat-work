// Copyright 2026 Sneat.co
package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

type terminalTransport struct {
	p.Transport
	calls   int
	hook    func()
	failure error
}

func (t *terminalTransport) CloseRoom(ctx context.Context, name string) error {
	t.calls++
	if t.failure != nil {
		return t.failure
	}
	err := t.Transport.CloseRoom(ctx, name)
	if t.hook != nil {
		t.hook()
	}
	return err
}

type terminalSchedule func(context.Context, c.ReadTx, c.Subject) (c.Schedule, error)

func (f terminalSchedule) Schedule(ctx context.Context, tx c.ReadTx, sub c.Subject) (c.Schedule, error) {
	return f(ctx, tx, sub)
}
func terminalWorld(t *testing.T) (*env, *terminalTransport) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.sched.Cancel()
	tr := &terminalTransport{Transport: e.svc.cf.transport}
	e.svc.cf.transport = tr
	return e, tr
}
func TestTerminalRoomActualCloseAndReplay(t *testing.T) {
	e, tr := terminalWorld(t)
	for i := 0; i < 2; i++ {
		out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj)
		if err != nil || out.State != TerminalCurrentEpochClosed || out.Epoch != 1 || out.CleanupPending {
			t.Fatal(out, err)
		}
		if e.gate(1).State != GateClosed {
			t.Fatal(e.gate(1))
		}
	}
	if tr.calls != 1 {
		t.Fatal(tr.calls)
	}
}
func TestTerminalRoomNoAllocationAndInvalid(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.ReconcileTerminalRoom(e.ctx, subj); err == nil {
		t.Fatal("live canonical absence")
	}
	e.sched.Cancel()
	if out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj); err != nil || out.State != TerminalNoAllocatedRoom || out.Epoch != 0 || e.tr.providerCalls() != 0 {
		t.Fatal(out, err)
	}
	bad := subj
	bad.Product = "other"
	if _, err := e.svc.ReconcileTerminalRoom(e.ctx, bad); err == nil {
		t.Fatal("unbound")
	}
	for _, epoch := range []int{0, -1, MaxEpochs + 1} {
		e.put(RoomKey(loc), &RoomRecord{CurrentEpoch: epoch})
		if out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj); err == nil || out.State == TerminalNoAllocatedRoom {
			t.Fatal(out, err)
		}
	}
}
func TestTerminalRoomPendingAndRetry(t *testing.T) {
	e, tr := terminalWorld(t)
	tr.failure = p.NewError(p.KindUnknownOutcome, "close", 0)
	out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj)
	if err != nil || out.State != TerminalCleanupPending || !out.ProviderFailed || out.NextDueAt.IsZero() {
		t.Fatal(out, err)
	}
	tr.failure = nil
	e.clk.Set(out.NextDueAt)
	out, err = e.svc.ReconcileTerminalRoom(e.ctx, subj)
	if err != nil || out.State != TerminalCurrentEpochClosed {
		t.Fatal(out, err)
	}
}
func TestTerminalRoomCreatingAndNoProvider(t *testing.T) {
	for _, state := range []ProviderState{ProviderCreating, ProviderNone} {
		t.Run(string(state), func(t *testing.T) {
			e, tr := terminalWorld(t)
			g := e.gate(1)
			g.Provider.State = state
			g.Provider.ClaimUntil = e.clk.Now().Add(time.Minute)
			e.put(EpochKey(loc, 1), &g)
			out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj)
			if err != nil {
				t.Fatal(err)
			}
			if state == ProviderCreating && (out.State != TerminalCleanupPending || tr.calls != 0) {
				t.Fatal(out, tr.calls)
			}
			if state == ProviderNone && out.State != TerminalCurrentEpochClosed {
				t.Fatal(out)
			}
		})
	}
}
func TestTerminalRoomIdentityRefusals(t *testing.T) {
	for _, kind := range []string{"room", "gate", "locator"} {
		for _, field := range []string{"product", "space", "meeting", "epoch", "key", "missing", "account", "mode", "name", "state"} {
			if kind == "room" && (field == "missing" || field == "account" || field == "mode" || field == "name" || field == "state") {
				continue
			}
			if kind == "locator" && (field == "key" || field == "state") {
				continue
			}
			t.Run(kind+field, func(t *testing.T) {
				e, tr := terminalWorld(t)
				g := e.gate(1)
				switch kind {
				case "room":
					r := e.room()
					switch field {
					case "product":
						r.Product = "bad"
					case "space":
						r.SpaceID = "bad"
					case "meeting":
						r.MeetingID = "bad"
					case "epoch":
						r.CurrentEpoch = 0
					case "key":
						r.MeetingKey = "bad"
					}
					e.put(RoomKey(loc), &r)
				case "gate":
					switch field {
					case "product":
						g.Product = "bad"
					case "space":
						g.SpaceID = "bad"
					case "meeting":
						g.MeetingID = "bad"
					case "epoch":
						g.Epoch = 0
					case "key":
						g.MeetingKey = "bad"
					case "account":
						g.Account = "bad"
					case "mode":
						g.Mode = "bad"
					case "name":
						g.RoomName = "bad"
					case "state":
						g.State = "bad"
					}
					e.put(EpochKey(loc, 1), &g)
					if field == "missing" {
						deleteRecoveryRecord(e, EpochKey(loc, 1))
					}
				case "locator":
					k := LocatorKey(g.Account, g.Mode, g.RoomName)
					var l LocatorRecord
					e.get(k, &l)
					switch field {
					case "product":
						l.Product = "bad"
					case "space":
						l.SpaceID = "bad"
					case "meeting":
						l.MeetingID = "bad"
					case "epoch":
						l.Epoch = 0
					case "account":
						l.Account = "bad"
					case "mode":
						l.Mode = "bad"
					case "name":
						l.RoomName = "bad"
					}
					e.put(k, &l)
					if field == "missing" {
						deleteRecoveryRecord(e, k)
					}
				}
				if out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj); err == nil || out != (TerminalRoomOutcome{}) || tr.calls != 0 {
					t.Fatal(out, err, tr.calls)
				}
			})
		}
	}
}
func TestTerminalRoomStorageErrorProvenance(t *testing.T) {
	for _, phase := range []string{"room", "gate", "locator"} {
		for _, fault := range []error{errors.New("store"), record.ErrRecordNotFound, fmt.Errorf("wrapped: %w", record.ErrRecordNotFound)} {
			t.Run(phase+fault.Error(), func(t *testing.T) {
				e, tr := terminalWorld(t)
				g := e.gate(1)
				keys := map[string]*record.Key{"room": RoomKey(loc), "gate": EpochKey(loc, 1), "locator": LocatorKey(g.Account, g.Mode, g.RoomName)}
				e.db.fault = func(op, key string) error {
					if op == "read" && key == keys[phase].String() {
						return fault
					}
					return nil
				}
				out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj)
				e.db.fault = nil
				if !errors.Is(err, fault) || out != (TerminalRoomOutcome{}) || tr.calls != 0 {
					t.Fatal(out, err)
				}
			})
		}
	}
}
func TestTerminalRoomScheduleErrorsAndPostcheck(t *testing.T) {
	for _, phase := range []int{1, 3} {
		t.Run(fmt.Sprint(phase), func(t *testing.T) {
			e, _ := terminalWorld(t)
			b := e.svc.cf.products[product]
			s := baseSchedule()
			s.Cancelled = true
			calls := 0
			fault := fmt.Errorf("schedule: %w", record.ErrRecordNotFound)
			b.Schedule = terminalSchedule(func(context.Context, c.ReadTx, c.Subject) (c.Schedule, error) {
				calls++
				if calls == phase {
					return c.Schedule{}, fault
				}
				return s, nil
			})
			e.svc.cf.products[product] = b
			out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj)
			if !errors.Is(err, fault) || out != (TerminalRoomOutcome{}) {
				t.Fatal(out, err, calls)
			}
		})
	}
	e, _ := terminalWorld(t)
	s := baseSchedule()
	s.Cancelled = true
	s.MeetingID = "bad"
	e.sched.Set(s, nil)
	if _, err := e.svc.ReconcileTerminalRoom(e.ctx, subj); err == nil {
		t.Fatal("invalid schedule")
	}
}
func TestTerminalRoomPostSweepMutation(t *testing.T) {
	for _, mode := range []string{"absent", "epoch", "name", "revision", "uncancel"} {
		t.Run(mode, func(t *testing.T) {
			e, tr := terminalWorld(t)
			tr.hook = func() {
				switch mode {
				case "absent":
					deleteRecoveryRecord(e, RoomKey(loc))
				case "epoch":
					r := e.room()
					r.CurrentEpoch = 2
					e.put(RoomKey(loc), &r)
				case "name":
					g := e.gate(1)
					g.RoomName = "invalid"
					e.put(EpochKey(loc, 1), &g)
				case "revision":
					s := baseSchedule()
					s.Cancelled = true
					s.OccurrenceRevision = "changed"
					e.sched.Set(s, nil)
				case "uncancel":
					e.sched.Set(baseSchedule(), nil)
				}
			}
			if out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj); err == nil || out != (TerminalRoomOutcome{}) {
				t.Fatal(out, err)
			}
		})
	}
}
func TestTerminalRoomSweepWriteFailure(t *testing.T) {
	e, tr := terminalWorld(t)
	before := e.gate(1)
	fault := errors.New("final write")
	e.db.fault = func(op, key string) error {
		if op == "write" && key == EpochKey(loc, 1).String() {
			return fault
		}
		return nil
	}
	out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj)
	e.db.fault = nil
	if !errors.Is(err, fault) || out != (TerminalRoomOutcome{}) || tr.calls != 0 || !reflect.DeepEqual(before, e.gate(1)) {
		t.Fatal(out, err)
	}
}
func TestTerminalRoomCancellation(t *testing.T) {
	for _, phase := range []string{"before", "initial-read", "provider", "post-read"} {
		t.Run(phase, func(t *testing.T) {
			e, tr := terminalWorld(t)
			ctx, cancel := context.WithCancel(e.ctx)
			defer cancel()
			if phase == "before" {
				cancel()
			}
			if phase == "provider" {
				tr.hook = cancel
			}
			if phase == "initial-read" || phase == "post-read" {
				b := e.svc.cf.products[product]
				s := baseSchedule()
				s.Cancelled = true
				n := 0
				b.Schedule = terminalSchedule(func(context.Context, c.ReadTx, c.Subject) (c.Schedule, error) {
					n++
					if phase == "initial-read" && n == 1 || phase == "post-read" && n == 3 {
						cancel()
					}
					return s, nil
				})
				e.svc.cf.products[product] = b
			}
			if out, err := e.svc.ReconcileTerminalRoom(ctx, subj); !errors.Is(err, context.Canceled) || out != (TerminalRoomOutcome{}) {
				t.Fatal(out, err)
			}
		})
	}
}
func TestTerminalRoomRoleCleanupPending(t *testing.T) {
	e, st := expiryEnv(t)
	st = acceptExpiryTurn(e, st)
	// Use a real allocated reciprocal epoch with the actual expiry callback's
	// pending role-cleanup result, rather than treating closed alone as success.
	ready, _ := terminalWorld(t)
	r := ready.room()
	r.Stage = &st
	ready.put(RoomKey(loc), &r)
	ready.clk.Set(st.Turn.EndsAt)
	b := ready.svc.cf.products[product]
	b.TurnExpiry = expiryFunc(func(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject, old c.Stage, at time.Time) (c.TurnExpiryPlan, error) {
		w, err := ready.svc.PrepareStageInTx(ctx, tx, c.StageChange{Subject: sub, Rev: old.Rev, By: string(product), Prompt: old.Prompt, OnAir: slices.DeleteFunc(slices.Clone(old.OnAir), func(uid string) bool { return uid == old.Turn.UserID })})
		return c.TurnExpiryPlan{Write: w, CleanupPending: true}, err
	})
	ready.svc.cf.products[product] = b
	out, err := ready.svc.ReconcileTerminalRoom(ready.ctx, subj)
	if err != nil || out.State != TerminalCleanupPending || !out.CleanupPending {
		t.Fatal(out, err)
	}
	// The next invocation can confirm the provider room only; the previous
	// unresolved role target is not persisted and must not be called repaired.
	again, err := ready.svc.ReconcileTerminalRoom(ready.ctx, subj)
	if err != nil || again.State != TerminalCurrentEpochClosed || again.CleanupPending {
		t.Fatal(again, err)
	}
}

func TestTerminalRoomPostReadStorageFaults(t *testing.T) {
	for _, phase := range []string{"room", "gate", "locator"} {
		t.Run(phase, func(t *testing.T) {
			e, _ := terminalWorld(t)
			g := e.gate(1)
			keys := map[string]*record.Key{"room": RoomKey(loc), "gate": EpochKey(loc, 1), "locator": LocatorKey(g.Account, g.Mode, g.RoomName)}
			fault := fmt.Errorf("post storage: %w", record.ErrRecordNotFound)
			b := e.svc.cf.products[product]
			s := baseSchedule()
			s.Cancelled = true
			n := 0
			b.Schedule = terminalSchedule(func(context.Context, c.ReadTx, c.Subject) (c.Schedule, error) {
				n++
				if n == 3 {
					e.db.fault = func(op, key string) error {
						if op == "read" && key == keys[phase].String() {
							return fault
						}
						return nil
					}
				}
				return s, nil
			})
			e.svc.cf.products[product] = b
			out, err := e.svc.ReconcileTerminalRoom(e.ctx, subj)
			e.db.fault = nil
			if !errors.Is(err, fault) || out != (TerminalRoomOutcome{}) {
				t.Fatal(out, err)
			}
		})
	}
}
