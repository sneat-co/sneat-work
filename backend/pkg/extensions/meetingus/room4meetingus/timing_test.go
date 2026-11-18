// Copyright 2026 Sneat.co
package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

type timingTransport struct {
	p.Transport
	calls  int
	hook   func()
	result func(p.Room, error) (p.Room, error)
}

func (t *timingTransport) SetRoomExpiry(ctx context.Context, name string, at time.Time) (p.Room, error) {
	t.calls++
	if _, ok := ctx.Deadline(); !ok {
		panic("unbounded timing provider call")
	}
	r, e := t.Transport.SetRoomExpiry(ctx, name, at)
	if t.hook != nil {
		t.hook()
	}
	if t.result != nil {
		return t.result(r, e)
	}
	return r, e
}
func timingWorld(t *testing.T) (*env, *timingTransport, c.Schedule) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	tr := &timingTransport{Transport: e.svc.cf.transport}
	e.svc.cf.transport = tr
	s := baseSchedule()
	s.EndsAt = s.EndsAt.Add(time.Hour)
	e.sched.Set(s, nil)
	return e, tr, s
}
func TestTimingGoLiveRetryAndExtension(t *testing.T) {
	e, tr, s := timingWorld(t)
	before := e.gate(1)
	old := e.clk.Now().Add(-time.Minute)
	g := before
	g.EmptySince = &old
	e.put(EpochKey(loc, 1), &g)
	for _, extra := range []time.Duration{0, 0, 30 * time.Minute} {
		s.EndsAt = s.EndsAt.Add(extra)
		e.sched.Set(s, nil)
		out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s))
		if err != nil || !out.Confirmed || out.NoAllocatedRoom || out.Epoch != 1 || !out.EndsAt.Equal(s.EndsAt) {
			t.Fatal(out, err)
		}
		got := e.gate(1)
		if got.EmptySince != nil || !got.EndsAt.Equal(s.EndsAt) || !got.ClosesAt.Equal(closesAt(s)) || !reflect.DeepEqual(got.Credentials, before.Credentials) {
			t.Fatal(got)
		}
		actual, err := tr.GetRoom(e.ctx, got.RoomName)
		if err != nil || !actual.Profile.Equal(p.GroupProfile(closesAt(s))) {
			t.Fatal(actual, err)
		}
	}
	if tr.calls != 3 {
		t.Fatal(tr.calls)
	}
	// A canonical shorter future interval is also absolute, never an increment.
	s.EndsAt = baseSchedule().EndsAt
	e.sched.Set(s, nil)
	if _, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err != nil {
		t.Fatal(err)
	}
}
func TestTimingAbsentAndInvalidInput(t *testing.T) {
	e := newEnv(t)
	s := baseSchedule()
	out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s))
	if err != nil || !out.NoAllocatedRoom || out.Confirmed || e.tr.providerCalls() != 0 {
		t.Fatal(out, err)
	}
	for _, at := range []time.Time{{}, closesAt(s).Add(time.Nanosecond), closesAt(s).Add(time.Second)} {
		if _, err = e.svc.ReconcileRoomTiming(e.ctx, subj, at); err == nil {
			t.Fatal(at)
		}
	}
	bad := subj
	bad.Product = "other"
	if _, err = e.svc.ReconcileRoomTiming(e.ctx, bad, closesAt(s)); err == nil {
		t.Fatal("binding")
	}
	for _, epoch := range []int{0, -1, 9} {
		r := RoomRecord{Product: string(product), SpaceID: string(space), MeetingID: meetingID, CurrentEpoch: epoch}
		e.put(RoomKey(loc), &r)
		if out, err = e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err == nil || out.NoAllocatedRoom {
			t.Fatal(out, err)
		}
	}
}
func TestTimingReadErrorsNeverBecomeAbsence(t *testing.T) {
	for _, phase := range []string{"room", "gate", "queue", "parked", "locator"} {
		for _, post := range []bool{false, true} {
			t.Run(fmt.Sprint(phase, post), func(t *testing.T) {
				e, tr, s := timingWorld(t)
				g := e.gate(1)
				keys := map[string]*record.Key{"room": RoomKey(loc), "gate": EpochKey(loc, 1), "queue": SweepKey(loc, 1), "parked": ParkedSweepKey(sweepID(loc, 1)), "locator": LocatorKey(g.Account, g.Mode, g.RoomName)}
				fault := fmt.Errorf("storage: %w", record.ErrRecordNotFound)
				set := func() {
					e.db.fault = func(op, k string) error {
						if op == "read" && k == keys[phase].String() {
							return fault
						}
						return nil
					}
				}
				if post {
					tr.hook = set
				} else {
					set()
				}
				out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s))
				e.db.fault = nil
				if !errors.Is(err, fault) || out != (RoomTimingOutcome{}) {
					t.Fatal(out, err)
				}
				if !post && tr.calls != 0 {
					t.Fatal("called before complete validation")
				}
			})
		}
	}
	e, tr, s := timingWorld(t)
	fail := errors.New("schedule read")
	e.sched.Set(s, fail)
	if _, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); !errors.Is(err, fail) || tr.calls != 0 {
		t.Fatal(err)
	}
}
func TestTimingInvalidSnapshots(t *testing.T) {
	cases := map[string]func(*env, c.Schedule){
		"cancel":   func(e *env, s c.Schedule) { s.Cancelled = true; e.sched.Set(s, nil) },
		"schedule": func(e *env, s c.Schedule) { s.MeetingID = "other"; e.sched.Set(s, nil) },
		"fraction": func(e *env, s c.Schedule) { s.EndsAt = s.EndsAt.Add(time.Nanosecond); e.sched.Set(s, nil) },
		"past":     func(e *env, s c.Schedule) { e.clk.Set(s.EndsAt) },
		"expiry-range": func(e *env, s c.Schedule) {
			s.EndsAt = e.clk.Now().Add(p.MaxRoomLifetime + time.Hour)
			e.sched.Set(s, nil)
		},
		"room-key":      func(e *env, _ c.Schedule) { r := e.room(); r.MeetingKey = "wrong"; e.put(RoomKey(loc), &r) },
		"missing-gate":  func(e *env, _ c.Schedule) { deleteRecoveryRecord(e, EpochKey(loc, 1)) },
		"parked":        func(e *env, _ c.Schedule) { e.put(ParkedSweepKey(sweepID(loc, 1)), &SweepRecord{}) },
		"gate-identity": func(e *env, _ c.Schedule) { g := e.gate(1); g.Epoch = 2; e.put(EpochKey(loc, 1), &g) },
		"account":       func(e *env, _ c.Schedule) { g := e.gate(1); g.Account = "other"; e.put(EpochKey(loc, 1), &g) },
		"name":          func(e *env, _ c.Schedule) { g := e.gate(1); g.RoomName = "bad"; e.put(EpochKey(loc, 1), &g) },
		"revision": func(e *env, _ c.Schedule) {
			g := e.gate(1)
			g.OccurrenceRevision = "other"
			e.put(EpochKey(loc, 1), &g)
		},
		"expired": func(e *env, _ c.Schedule) { g := e.gate(1); g.ClosesAt = e.clk.Now(); e.put(EpochKey(loc, 1), &g) },
		"closed":  func(e *env, _ c.Schedule) { g := e.gate(1); g.State = GateClosed; e.put(EpochKey(loc, 1), &g) },
		"missing-locator": func(e *env, _ c.Schedule) {
			g := e.gate(1)
			deleteRecoveryRecord(e, LocatorKey(g.Account, g.Mode, g.RoomName))
		},
		"locator": func(e *env, _ c.Schedule) {
			g := e.gate(1)
			e.put(LocatorKey(g.Account, g.Mode, g.RoomName), &LocatorRecord{})
		},
		"queue": func(e *env, _ c.Schedule) { e.put(SweepKey(loc, 1), &SweepRecord{}) },
	}
	for _, state := range []ProviderState{ProviderNone, ProviderCreating, ProviderUnknown, ProviderFailed} {
		cases[string(state)] = func(e *env, _ c.Schedule) { g := e.gate(1); g.Provider.State = state; e.put(EpochKey(loc, 1), &g) }
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			e, tr, s := timingWorld(t)
			mutate(e, s)
			if out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err == nil || out != (RoomTimingOutcome{}) || tr.calls != 0 {
				t.Fatal(out, err, tr.calls)
			}
		})
	}
}
func TestTimingProviderFailureAndProfile(t *testing.T) {
	for _, mode := range []string{"unknown", "wrong-name", "wrong-profile", "absent"} {
		t.Run(mode, func(t *testing.T) {
			e, tr, s := timingWorld(t)
			before := e.gate(1)
			tr.result = func(r p.Room, err error) (p.Room, error) {
				switch mode {
				case "unknown":
					return p.Room{}, p.NewError(p.KindUnknownOutcome, "retime", 0)
				case "wrong-name":
					r.Name = "other"
				case "wrong-profile":
					r.Profile.RecordingEnabled = true
				}
				return r, err
			}
			if mode == "absent" {
				if err := tr.CloseRoom(e.ctx, before.RoomName); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err == nil || out != (RoomTimingOutcome{}) {
				t.Fatal(out, err)
			}
			if !reflect.DeepEqual(before, e.gate(1)) {
				t.Fatal("optimistic mutation")
			}
			if mode == "unknown" {
				tr.result = nil
				if _, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err != nil {
					t.Fatal("absolute retry", err)
				}
			}
		})
	}
}
func TestTimingPostCallRacesAndRollback(t *testing.T) {
	for _, mode := range []string{"cancel", "absent", "rollover", "changed-timing", "changed-schedule", "write"} {
		t.Run(mode, func(t *testing.T) {
			e, tr, s := timingWorld(t)
			before := e.gate(1)
			tr.hook = func() {
				switch mode {
				case "cancel":
					e.sched.Cancel()
				case "absent":
					deleteRecoveryRecord(e, RoomKey(loc))
				case "rollover":
					r := e.room()
					r.CurrentEpoch = 2
					e.put(RoomKey(loc), &r)
				case "changed-timing":
					g := e.gate(1)
					g.EndsAt = g.EndsAt.Add(time.Second)
					e.put(EpochKey(loc, 1), &g)
				case "changed-schedule":
					s.EndsAt = s.EndsAt.Add(time.Second)
					s.ExtensionMinutes--
					e.sched.Set(s, nil)
				case "write":
					e.db.fault = failNth("write", SweepKey(loc, 1).String(), 1)
				}
			}
			out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s))
			e.db.fault = nil
			if err == nil || out != (RoomTimingOutcome{}) {
				t.Fatal(out, err)
			}
			if mode == "write" && !reflect.DeepEqual(before, e.gate(1)) {
				t.Fatal("partial gate commit")
			}
		})
	}
}
func TestTimingQueuePreservesEarlierWork(t *testing.T) {
	e, _, s := timingWorld(t)
	b := e.svc.cf.products[product]
	b.TurnExpiry = expiryFunc(nil)
	e.svc.cf.products[product] = b
	r := e.room()
	r.Stage = &c.Stage{Turn: &c.StageTurn{EndsAt: e.clk.Now().Add(time.Second)}}
	e.put(RoomKey(loc), &r)
	q := sweepRecord(loc, 1, e.clk.Now().Add(-time.Second))
	q.Data().(*SweepRecord).Attempts = 3
	q.Data().(*SweepRecord).LastError = "sweep_failed"
	e.put(q.Key(), q.Data())
	if _, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err != nil {
		t.Fatal(err)
	}
	var got SweepRecord
	e.get(q.Key(), &got)
	if !reflect.DeepEqual(got, *q.Data().(*SweepRecord)) {
		t.Fatal(got)
	}
	deleteRecoveryRecord(e, q.Key())
	if _, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err != nil {
		t.Fatal(err)
	}
	e.get(q.Key(), &got)
	if !got.DueAt.Equal(r.Stage.Turn.EndsAt) {
		t.Fatal(got)
	}
}

func TestTimingEveryReciprocalField(t *testing.T) {
	for _, kind := range []string{"room", "gate", "locator", "queue"} {
		fields := []string{"product", "space", "meeting", "epoch"}
		if kind == "room" || kind == "gate" {
			fields = append(fields, "key")
		}
		if kind == "locator" {
			fields = append(fields, "account", "mode", "name")
		}
		for _, field := range fields {
			t.Run(kind+field, func(t *testing.T) {
				e, tr, s := timingWorld(t)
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
					}
					e.put(EpochKey(loc, 1), &g)
				case "locator":
					key := LocatorKey(g.Account, g.Mode, g.RoomName)
					var l LocatorRecord
					e.get(key, &l)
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
					e.put(key, &l)
				case "queue":
					var q SweepRecord
					e.get(SweepKey(loc, 1), &q)
					switch field {
					case "product":
						q.Product = "bad"
					case "space":
						q.SpaceID = "bad"
					case "meeting":
						q.MeetingID = "bad"
					case "epoch":
						q.Epoch = 0
					}
					e.put(SweepKey(loc, 1), &q)
				}
				if _, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err == nil || tr.calls != 0 {
					t.Fatal(err, tr.calls)
				}
			})
		}
	}
}
func TestTimingExpiryLimitAndCancelledCall(t *testing.T) {
	e := newEnv(t)
	s := baseSchedule()
	s.OpensAt = s.OpensAt.Add(48 * time.Hour)
	s.StartsAt = s.StartsAt.Add(48 * time.Hour)
	s.EndsAt = s.EndsAt.Add(48 * time.Hour)
	e.sched.Set(s, nil)
	if _, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err == nil {
		t.Fatal("provider expiry range")
	}
	e, tr, s := timingWorld(t)
	before := e.gate(1)
	ctx, cancel := context.WithCancel(e.ctx)
	tr.hook = cancel
	if out, err := e.svc.ReconcileRoomTiming(ctx, subj, closesAt(s)); err == nil || out.Confirmed {
		t.Fatal(out, err)
	}
	if !reflect.DeepEqual(before, e.gate(1)) {
		t.Fatal("canceled caller committed timing")
	}
}
func TestTimingExpiredProviderNeverReopened(t *testing.T) {
	e, tr, s := timingWorld(t)
	before := e.gate(1)
	if _, err := tr.Transport.SetRoomExpiry(e.ctx, before.RoomName, e.clk.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	e.clk.Set(e.clk.Now().Add(2 * time.Second))
	if out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); err == nil || out.Confirmed {
		t.Fatal(out, err)
	}
	if !reflect.DeepEqual(before, e.gate(1)) {
		t.Fatal("expired provider changed gate")
	}
}

func TestTimingPreCanceled(t *testing.T) {
	e, tr, s := timingWorld(t)
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	if _, err := e.svc.ReconcileRoomTiming(ctx, subj, closesAt(s)); !errors.Is(err, context.Canceled) || tr.calls != 0 {
		t.Fatal(err, tr.calls)
	}
}

func TestTimingProviderDeadlineCannotConfirmLateSuccess(t *testing.T) {
	e, tr, s := timingWorld(t)
	before := e.gate(1)
	e.svc.cf.settle = time.Millisecond
	tr.result = func(r p.Room, err error) (p.Room, error) { time.Sleep(3 * time.Millisecond); return r, err }
	if out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s)); !errors.Is(err, context.DeadlineExceeded) || out.Confirmed {
		t.Fatal(out, err)
	}
	if !reflect.DeepEqual(before, e.gate(1)) {
		t.Fatal("late success committed gate")
	}
}

func TestTimingCoherentOccurrenceChangeDuringProvider(t *testing.T) {
	for _, field := range []string{"revision", "opens", "starts"} {
		t.Run(field, func(t *testing.T) {
			e, tr, s := timingWorld(t)
			before := e.gate(1)
			tr.hook = func() {
				g := e.gate(1)
				switch field {
				case "revision":
					s.OccurrenceRevision = "rev2"
					g.OccurrenceRevision = s.OccurrenceRevision
				case "opens":
					s.OpensAt = s.OpensAt.Add(-time.Second)
					g.OpensAt = s.OpensAt
				case "starts":
					s.StartsAt = s.StartsAt.Add(time.Second)
					g.StartsAt = s.StartsAt
				}
				e.sched.Set(s, nil)
				e.put(EpochKey(loc, 1), &g)
			}
			out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(s))
			if !errors.Is(err, ErrRoomTimingConflict) || out != (RoomTimingOutcome{}) {
				t.Fatal(out, err)
			}
			got := e.gate(1)
			if !got.EndsAt.Equal(before.EndsAt) || !got.ClosesAt.Equal(before.ClosesAt) {
				t.Fatal("confirmed changed occurrence", got)
			}
		})
	}
}

func TestReconcileTimingPreservesShowRoomProfile(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow))
	e.mustAdmit("u1", 1)
	schedule := baseSchedule()
	schedule.EndsAt = schedule.EndsAt.Add(time.Hour)
	e.sched.Set(schedule, nil)
	out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(schedule))
	if err != nil || !out.Confirmed {
		t.Fatal(out, err)
	}
	room, err := e.svc.cf.transport.GetRoom(e.ctx, e.gate(1).RoomName)
	if err != nil || !room.Profile.Equal(p.ShowProfile(closesAt(schedule))) {
		t.Fatal(room, err)
	}
}
