package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"slices"
	"testing"
)

func TestOldPendingCleanupBeforeCurrentUpdate(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, _ := started(t, e)
	x.track(loc, "earlier")
	refused := p.NewError(p.KindUnavailable, "stop_stream", 0)
	f.stopErr = map[string]error{"earlier": refused}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	updates := len(f.sent())
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if len(f.sent()) != updates {
		t.Fatal("Sync updated current room before failed old cleanup was confirmed")
	}
}

// Real owning entry produces epoch one and its reciprocal locator. Additional
// historical epochs use the same stored shape, never reconstructed room names.
func recoveryEpochs(t *testing.T, n int) (*env, *StageStream, *fakeStreamer, []string) {
	e, _, _ := twoConnected(t, withRoomKind(RoomShow))
	g := e.gate(1)
	var rr RoomRecord
	e.get(RoomKey(loc), &rr)
	names := []string{g.RoomName}
	for i := 2; i <= n; i++ {
		name, err := p.NewGroupRoomName(e.svc.cf.mode)
		if err != nil {
			t.Fatal(err)
		}
		h := g
		h.Epoch = i
		h.RoomName = name
		h.State = GateClosed
		e.put(EpochKey(loc, i), &h)
		e.put(LocatorKey(h.Account, h.Mode, name), &LocatorRecord{Account: h.Account, Mode: h.Mode, RoomName: name, Product: h.Product, SpaceID: h.SpaceID, MeetingID: h.MeetingID, Epoch: i})
		names = append(names, name)
	}
	rr.CurrentEpoch = n
	e.put(RoomKey(loc), &rr)
	x, f := newStageStream(t, e)
	f.active = map[string]bool{}
	for _, name := range names {
		f.active[name] = true
	}
	return e, x, f, names
}

func TestRecoverKnownLocationFreshProcess(t *testing.T) {
	e, x, f, names := recoveryEpochs(t, MaxEpochs)
	reads := 0
	e.db.fault = func(op, key string) error {
		if op == "read" {
			reads++
			if len(f.stopped()) != 0 {
				t.Fatal("provider call before all reads")
			}
		}
		return nil
	}
	r, err := x.RecoverKnownLocation(e.ctx, stageSubject)
	e.db.fault = nil
	if err != nil || r != (StreamRecovery{Epochs: 8, Candidates: 8, Stopped: 8}) || reads != 17 || len(f.active) != 0 {
		t.Fatalf("%+v %v reads%d active%v", r, err, reads, f.active)
	}
	if !slices.Equal(f.stopped(), names) {
		t.Fatal(f.stopped())
	}
	r, err = x.RecoverKnownLocation(e.ctx, stageSubject)
	if err != nil || r.Stopped != 8 {
		t.Fatalf("repeat %+v %v", r, err)
	}
	if len(e.db.violations) != 0 {
		t.Fatal(e.db.violations)
	}
}

func TestRecoveryPartialFailureBarrier(t *testing.T) {
	for _, kind := range []p.Kind{p.KindUnavailable, p.KindUnknownOutcome, p.KindInvalidRequest} {
		t.Run(string(kind), func(t *testing.T) {
			e, x, f, names := recoveryEpochs(t, 3)
			fail := p.NewError(kind, "stop_stream", 400)
			f.stopErr = map[string]error{names[1]: fail}
			r, err := x.RecoverKnownLocation(e.ctx, stageSubject)
			if !errors.Is(err, fail) || !errors.Is(err, ErrStreamNotCleared) || r.Stopped != 2 || r.Pending != 1 || len(f.stopped()) != 3 {
				t.Fatalf("%+v %v", r, err)
			}
			assertRecoveryBlocked(t, e, x, f)
			f.stopErr = nil
			if err := x.Stop(e.ctx, stageSubject); !errors.Is(err, ErrStreamNotCleared) {
				t.Fatal(err)
			}
			assertRecoveryBlocked(t, e, x, f)
			r, err = x.RecoverKnownLocation(e.ctx, stageSubject)
			if err != nil || r.Stopped != 3 || len(x.recovery) != 0 {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

func assertRecoveryBlocked(t *testing.T, e *env, x *StageStream, f *fakeStreamer) {
	t.Helper()
	n := len(f.commands)
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	if len(f.commands) != n {
		t.Fatal("send bypassed recovery barrier")
	}
}

func TestRecoveryInvalidRecords(t *testing.T) {
	cases := map[string]func(*env, []string){
		"missing-room": func(e *env, _ []string) { deleteRecoveryRecord(e, RoomKey(loc)) },
		"room-product": func(e *env, _ []string) {
			var r RoomRecord
			e.get(RoomKey(loc), &r)
			r.Product = "other"
			e.put(RoomKey(loc), &r)
		},
		"room-space": func(e *env, _ []string) {
			var r RoomRecord
			e.get(RoomKey(loc), &r)
			r.SpaceID = "other"
			e.put(RoomKey(loc), &r)
		},
		"room-meeting": func(e *env, _ []string) {
			var r RoomRecord
			e.get(RoomKey(loc), &r)
			r.MeetingID = "other"
			e.put(RoomKey(loc), &r)
		},
		"room-key": func(e *env, _ []string) {
			var r RoomRecord
			e.get(RoomKey(loc), &r)
			r.MeetingKey = "other"
			e.put(RoomKey(loc), &r)
		},
		"zero": func(e *env, _ []string) {
			var r RoomRecord
			e.get(RoomKey(loc), &r)
			r.CurrentEpoch = 0
			e.put(RoomKey(loc), &r)
		},
		"too-many": func(e *env, _ []string) {
			var r RoomRecord
			e.get(RoomKey(loc), &r)
			r.CurrentEpoch = 9
			e.put(RoomKey(loc), &r)
		},
		"missing-gate": func(e *env, _ []string) { deleteRecoveryRecord(e, EpochKey(loc, 2)) },
		"gate-epoch":   func(e *env, _ []string) { g := e.gate(2); g.Epoch = 1; e.put(EpochKey(loc, 2), &g) },
		"gate-product": func(e *env, _ []string) { g := e.gate(2); g.Product = "other"; e.put(EpochKey(loc, 2), &g) },
		"gate-space":   func(e *env, _ []string) { g := e.gate(2); g.SpaceID = "other"; e.put(EpochKey(loc, 2), &g) },
		"gate-meeting": func(e *env, _ []string) { g := e.gate(2); g.MeetingID = "other"; e.put(EpochKey(loc, 2), &g) },
		"gate-key":     func(e *env, _ []string) { g := e.gate(2); g.MeetingKey = "other"; e.put(EpochKey(loc, 2), &g) },
		"gate-account": func(e *env, _ []string) { g := e.gate(2); g.Account = "other"; e.put(EpochKey(loc, 2), &g) },
		"gate-mode":    func(e *env, _ []string) { g := e.gate(2); g.Mode = "live"; e.put(EpochKey(loc, 2), &g) },
		"bad-name":     func(e *env, _ []string) { g := e.gate(2); g.RoomName = "bad"; e.put(EpochKey(loc, 2), &g) },
		"name-mode": func(e *env, _ []string) {
			g := e.gate(2)
			g.RoomName = "grpl-" + g.RoomName[5:]
			e.put(EpochKey(loc, 2), &g)
		},
		"duplicate":       func(e *env, n []string) { g := e.gate(2); g.RoomName = n[0]; e.put(EpochKey(loc, 2), &g) },
		"missing-locator": func(e *env, n []string) { g := e.gate(2); deleteRecoveryRecord(e, LocatorKey(g.Account, g.Mode, n[1])) },
	}
	for _, field := range []string{"account", "mode", "room", "product", "space", "meeting", "epoch"} {
		cases["locator-"+field] = func(e *env, n []string) {
			g := e.gate(2)
			k := LocatorKey(g.Account, g.Mode, n[1])
			var l LocatorRecord
			e.get(k, &l)
			switch field {
			case "account":
				l.Account = "other"
			case "mode":
				l.Mode = "live"
			case "room":
				l.RoomName = n[0]
			case "product":
				l.Product = "other"
			case "space":
				l.SpaceID = "other"
			case "meeting":
				l.MeetingID = "other"
			case "epoch":
				l.Epoch = 1
			}
			e.put(k, &l)
		}
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			e, x, f, n := recoveryEpochs(t, 2)
			mutate(e, n)
			if _, err := x.RecoverKnownLocation(e.ctx, stageSubject); err == nil {
				t.Fatal("accepted invalid record")
			}
			if len(f.stopped()) != 0 {
				t.Fatal("partial validation dispatched stop")
			}
			assertRecoveryBlocked(t, e, x, f)
		})
	}
}

func TestRecoveryStorageErrors(t *testing.T) {
	for _, failure := range []error{errors.New("storage"), record.ErrRecordNotFound, fmt.Errorf("wrapped: %w", record.ErrRecordNotFound)} {
		for _, phase := range []string{"room", "epoch", "locator"} {
			t.Run(phase+failure.Error(), func(t *testing.T) {
				e, x, f, n := recoveryEpochs(t, 2)
				g := e.gate(2)
				key := RoomKey(loc)
				if phase == "epoch" {
					key = EpochKey(loc, 2)
				}
				if phase == "locator" {
					key = LocatorKey(g.Account, g.Mode, n[1])
				}
				e.db.fault = func(op, k string) error {
					if op == "read" && k == key.String() {
						return failure
					}
					return nil
				}
				if _, err := x.RecoverKnownLocation(e.ctx, stageSubject); !errors.Is(err, failure) {
					t.Fatal(err)
				}
				if len(f.stopped()) != 0 {
					t.Fatal(f.stopped())
				}
				e.db.fault = nil
				assertRecoveryBlocked(t, e, x, f)
				if _, err := x.RecoverKnownLocation(e.ctx, stageSubject); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestExplicitStopAndCancellation(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	if err := x.Stop(ctx, stageSubject); err != nil {
		t.Fatal(err)
	}
	if len(f.stopped()) != 1 || f.stopCtx[0] != nil || f.active[room] {
		t.Fatal(f.stopped(), f.stopCtx)
	}
	if err := x.Stop(e.ctx, stageSubject); err != nil {
		t.Fatal(err)
	}
	bad := stageSubject
	bad.Product = "unknown"
	if err := x.Stop(e.ctx, bad); err == nil {
		t.Fatal("unbound stop")
	}
	if _, err := x.RecoverKnownLocation(e.ctx, bad); err == nil {
		t.Fatal("unbound recover")
	}
}

func deleteRecoveryRecord(e *env, k *record.Key) {
	e.t.Helper()
	if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, k) }); err != nil {
		e.t.Fatal(err)
	}
}

type recoveryStopObserver struct {
	*fakeStreamer
	before func(context.Context, string)
}

func (s recoveryStopObserver) StopStream(ctx context.Context, name string) error {
	s.before(ctx, name)
	return s.fakeStreamer.StopStream(ctx, name)
}

func TestRecoveryRegistersWholeSetAndSerializes(t *testing.T) {
	e, x, f, names := recoveryEpochs(t, 3)
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	x.out = recoveryStopObserver{f, func(ctx context.Context, name string) {
		if first {
			first = false
			if len(x.live[loc]) != 3 || len(x.pending[loc]) != 3 {
				t.Error("full set not registered before stop")
			}
			if x.mu.TryLock() {
				x.mu.Unlock()
				t.Error("provider call not serialized")
			}
			close(entered)
			<-release
		}
	}}
	done := make(chan error, 1)
	go func() { _, err := x.RecoverKnownLocation(e.ctx, stageSubject); done <- err }()
	<-entered
	// A concurrent explicit Stop waits for the same owner lock; it must not
	// duplicate the recovery's provider calls after recovery has drained them.
	stopping := make(chan struct{})
	stopped := make(chan error, 1)
	go func() { close(stopping); stopped <- x.Stop(e.ctx, stageSubject) }()
	<-stopping
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.stopped(), names) {
		t.Fatal(f.stopped())
	}
}

func TestRecoveryCanceledAfterReadStillCleans(t *testing.T) {
	e, x, f, _ := recoveryEpochs(t, 2)
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	x.out = recoveryStopObserver{f, func(stopCtx context.Context, _ string) {
		cancel()
		if stopCtx.Err() != nil {
			t.Error("cleanup uses request cancellation")
		}
	}}
	if _, err := x.RecoverKnownLocation(ctx, stageSubject); err != nil {
		t.Fatal(err)
	}
	if len(f.stopped()) != 2 || f.stopCtx[0] != nil || f.stopCtx[1] != nil {
		t.Fatal(f.stopped(), f.stopCtx)
	}
}

func TestRecoveryFailureRetainsPreviouslyTrackedRoom(t *testing.T) {
	e, _, _ := twoConnected(t, withRoomKind(RoomShow))
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	x, f, name := started(t, e)
	deleteRecoveryRecord(e, RoomKey(loc))
	r, err := x.RecoverKnownLocation(e.ctx, stageSubject)
	if err == nil || r.Pending != 1 || len(f.stopped()) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if err = x.Stop(e.ctx, stageSubject); !errors.Is(err, ErrStreamNotCleared) || f.active[name] {
		t.Fatal(err)
	}
	assertRecoveryBlocked(t, e, x, f)
}

func TestRecoverySuccessfulAllowsExplicitStart(t *testing.T) {
	e, _, _ := twoConnected(t, withRoomKind(RoomShow))
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	x, f, name := started(t, e)
	lost := p.NewError(p.KindUnknownOutcome, "stop_stream", 0)
	f.stopErr = map[string]error{name: lost}
	if err := x.Stop(e.ctx, stageSubject); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	f.stopErr = nil
	if _, err := x.RecoverKnownLocation(e.ctx, stageSubject); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.commands, []string{"start", "stop", "stop", "start"}) {
		t.Fatal(f.commands)
	}
}

func TestRecoveryWaitsForInflightStart(t *testing.T) {
	e, _, _ := twoConnected(t, withRoomKind(RoomShow))
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	e.setStage(stageChange(0, "u1"))
	x, f := newStageStream(t, e)
	f.entered = make(chan struct{})
	f.hold = make(chan struct{})
	starting := make(chan error, 1)
	go func() { _, err := x.Start(e.ctx, stageSubject, mark, target); starting <- err }()
	<-f.entered
	if x.mu.TryLock() {
		x.mu.Unlock()
		t.Fatal("start did not retain ownership")
	}
	recovering := make(chan struct{})
	done := make(chan error, 1)
	go func() { close(recovering); _, err := x.RecoverKnownLocation(e.ctx, stageSubject); done <- err }()
	<-recovering
	close(f.hold)
	if err := <-starting; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.commands, []string{"start", "stop"}) || len(f.active) != 0 {
		t.Fatal(f.commands, f.active)
	}
}

func TestRecoveryIsExclusiveToBroadcastShows(t *testing.T) {
	for _, k := range []RoomKind{RoomGroup, RoomPrivateConversation} {
		t.Run("excluded-"+string(k), func(t *testing.T) {
			e, x, f, names := recoveryEpochs(t, 1)
			binding := e.svc.cf.products[loc.Product]
			binding.Room = k
			if k == RoomPrivateConversation {
				binding.Meetings = nil
			}
			e.svc.cf.products[loc.Product] = binding
			e.db.fault = func(op, key string) error {
				t.Errorf("unexpected database access %s %s", op, key)
				return ErrInvalidRequest
			}
			defer func() { e.db.fault = nil }()
			result, err := x.RecoverKnownLocation(e.ctx, stageSubject)
			if !errors.Is(err, ErrInvalidRequest) || result != (StreamRecovery{}) {
				t.Fatalf("recovery %+v, %v", result, err)
			}
			if _, err := e.svc.BroadcastGateInTx(e.ctx, nil, stageSubject, "u1"); !errors.Is(err, ErrInvalidRequest) {
				t.Fatal(err)
			}
			if k == RoomPrivateConversation {
				x.track(loc, names[0])
				for _, action := range []func() error{
					func() error { _, err := x.Start(e.ctx, stageSubject, mark, target); return err },
					func() error { _, err := x.Sync(e.ctx, stageSubject, mark); return err },
					func() error { return x.Stop(e.ctx, stageSubject) },
					func() error { _, err := e.svc.ReconcileRoomTiming(e.ctx, stageSubject, tStart); return err },
					func() error { _, err := e.svc.ReconcileTerminalRoom(e.ctx, stageSubject); return err },
				} {
					if err := action(); !errors.Is(err, ErrInvalidRequest) {
						t.Fatal(err)
					}
				}
			}
			if len(f.commands) != 0 || !f.active[names[0]] {
				t.Fatal("unexpected provider command", f.commands)
			}
		})
	}
}

func TestPendingStopRequiresFreshConsentBeforeRestart(t *testing.T) {
	e, _, _ := twoConnected(t, withRoomKind(RoomShow))
	e.consent("u1", c.ConsentYes, "words")
	x, f, name := started(t, e)
	f.stopErr = map[string]error{name: p.NewError(p.KindUnknownOutcome, "stop_stream", 0)}
	if err := x.Stop(e.ctx, stageSubject); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	f.stopErr = nil
	f.onStop = func() { e.consent("u1", c.ConsentWithdrawn, "words") }
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, ErrNothingOnAir) {
		t.Fatal(err)
	}
	if !slices.Equal(f.commands, []string{"start", "stop", "stop"}) {
		t.Fatal(f.commands)
	}
}
