// Copyright 2026 Sneat.app

package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// A current-room stop refusal is still outstanding when the same picture is
// valid again. Neither Start nor Sync may send past that failed cleanup.
func TestCurrentStreamCleanupGatesSends(t *testing.T) {
	for _, initial := range []string{"start", "sync"} {
		for _, next := range []string{"start", "sync"} {
			for _, kind := range []p.Kind{p.KindUnavailable, p.KindUnknownOutcome, p.KindInvalidRequest} {
				t.Run(initial+"/"+next+"/"+string(kind), func(t *testing.T) {
					e, _, _ := twoConnected(t)
					x, f := newStageStream(t, e)
					e.setStage(stageChange(0, "u1"))
					room := e.gate(e.currentEpoch()).RoomName
					lost := p.NewError(p.KindUnknownOutcome, "start_stream", 0)
					refused := p.NewError(kind, "stop_stream", 0)
					f.stopErr = map[string]error{room: refused}
					if initial == "start" {
						f.startErr = lost
						if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, lost) || !errors.Is(err, refused) || !errors.Is(err, ErrStreamNotCleared) {
							t.Fatalf("initial Start: %v", err)
						}
						// A lost response can have applied. The default fake intentionally only
						// marks successful replies active, so model this possible outcome here.
						f.active = map[string]bool{room: true}
					} else {
						if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
							t.Fatal(err)
						}
						f.err = lost
						if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, lost) || !errors.Is(err, refused) || !errors.Is(err, ErrStreamNotCleared) {
							t.Fatalf("initial Sync: %v", err)
						}
					}
					f.startErr, f.err = nil, nil
					starts, updates := len(f.started()), len(f.sent())
					retry := func() error {
						if next == "start" {
							_, err := x.Start(e.ctx, stageSubject, mark, target)
							return err
						}
						_, err := x.Sync(e.ctx, stageSubject, mark)
						return err
					}
					for attempt := 0; attempt < 2; attempt++ {
						if err := retry(); !errors.Is(err, refused) || !errors.Is(err, ErrStreamNotCleared) {
							t.Fatalf("retry %d: %v", attempt, err)
						}
						if len(f.started()) != starts || len(f.sent()) != updates || len(f.stopped()) != attempt+2 || !slices.Equal(x.live[loc], []string{room}) || !f.active[room] {
							t.Fatalf("retry bypassed failed cleanup: commands=%v live=%v active=%v", f.commands, x.live, f.active)
						}
					}
					f.stopErr = nil
					before := len(f.commands)
					err := retry()
					if next == "start" {
						if err != nil || !slices.Equal(f.commands[before:], []string{"stop", "start"}) || !f.active[room] {
							t.Fatalf("confirmed cleanup/start: %v commands=%v", err, f.commands[before:])
						}
					} else {
						if !errors.Is(err, ErrStreamStopped) || errors.Is(err, ErrStreamNotCleared) || !slices.Equal(f.commands[before:], []string{"stop"}) || len(x.live) != 0 || f.active[room] {
							t.Fatalf("confirmed cleanup/sync: %v commands=%v", err, f.commands[before:])
						}
						if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
							t.Fatal(err)
						}
					}
					// Cleanup no longer blocks a healthy Sync or introduces a redundant stop.
					stops := len(f.stopped())
					if _, err := x.Sync(e.ctx, stageSubject, mark); err != nil || len(f.stopped()) != stops {
						t.Fatalf("healthy Sync: %v commands=%v", err, f.commands)
					}
				})
			}
		}
	}
}

func TestHealthySameRoomStartDoesNotStop(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	for i := 0; i < 2; i++ {
		if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(f.commands, []string{"start", "start"}) {
		t.Fatal(f.commands)
	}
}

// Internal cleanup may have no initiating error (e.g. retiring an old room).
// Its failed stop still gates the room, and successful cleanup removes only
// that location's markers, including when other targets remain pending.
func TestPendingCleanupHousekeeping(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	other := loc
	other.Product = "other"
	x.track(loc, "earlier")
	x.track(other, "other-room")
	refused := p.NewError(p.KindUnavailable, "stop_stream", 0)
	f.stopErr = map[string]error{room: refused, "earlier": refused, "other-room": refused}
	if err := x.stop(e.ctx, loc, "", nil); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	if err := x.stop(e.ctx, other, "", nil); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	if len(x.pending[loc]) != 2 || len(x.pending[other]) != 1 {
		t.Fatal(x.pending)
	}
	// Retire the earlier target while preserving pending current/other targets.
	delete(f.stopErr, "earlier")
	if err := x.stop(e.ctx, loc, "", nil); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	if len(x.pending[loc]) != 1 || len(x.pending[other]) != 1 {
		t.Fatal(x.pending)
	}
	delete(f.stopErr, room)
	updates := len(f.sent())
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamStopped) || errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	if len(f.sent()) != updates || len(x.pending[loc]) != 0 || len(x.live[loc]) != 0 || len(x.pending[other]) != 1 {
		t.Fatalf("cleanup scope: pending=%v live=%v", x.pending, x.live)
	}
	delete(f.stopErr, "other-room")
	if err := x.stop(e.ctx, other, "", nil); err != nil || len(x.pending) != 0 || len(x.live) != 0 {
		t.Fatalf("final cleanup: %v pending=%v live=%v", err, x.pending, x.live)
	}
}

func TestPendingCleanupBeforeDefiniteStartRefusal(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	room := e.gate(e.currentEpoch()).RoomName
	lost := p.NewError(p.KindUnknownOutcome, "start_stream", 0)
	stopErr := p.NewError(p.KindUnavailable, "stop_stream", 0)
	f.startErr, f.stopErr = lost, map[string]error{room: stopErr}
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	refused := p.NewError(p.KindStreamingNotAllowed, "start_stream", 0)
	f.startErr = refused
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, stopErr) || !errors.Is(err, lost) || len(f.started()) != 1 {
		t.Fatalf("refusal bypassed cleanup: %v %v", err, f.commands)
	}
	f.stopErr = nil
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !causeOnly(err, refused) || len(x.pending) != 0 || len(x.live) != 0 {
		t.Fatalf("definite refusal retained old uncertainty: %v %v %v", err, x.pending, x.live)
	}
}

func TestPendingCleanupAfterLayoutFailureAndCancellation(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	lost := p.NewError(p.KindUnknownOutcome, "update_stream", 0)
	f.err, f.stopErr = lost, map[string]error{room: p.NewError(p.KindUnavailable, "stop_stream", 0)}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	e.setStage(stageChange(1))
	f.stopErr = nil
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	if _, err := x.Sync(ctx, stageSubject, mark); !errors.Is(err, ErrStreamStopped) {
		t.Fatal(err)
	}
	if len(x.pending) != 0 || len(x.live) != 0 || f.stopCtx[len(f.stopCtx)-1] != nil {
		t.Fatalf("cleanup retained marker/cancelledcontext: %v %v %v", x.pending, x.live, f.stopCtx)
	}
}

func TestConcurrentPendingCleanupCannotSend(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	room := e.gate(e.currentEpoch()).RoomName
	f.startErr = p.NewError(p.KindUnknownOutcome, "start_stream", 0)
	f.stopErr = map[string]error{room: p.NewError(p.KindUnavailable, "stop_stream", 0)}
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	f.startErr = nil
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			if i%2 == 0 {
				_, err := x.Start(e.ctx, stageSubject, mark, target)
				errs <- err
			} else {
				_, err := x.Sync(e.ctx, stageSubject, mark)
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrStreamNotCleared) {
			t.Fatal(err)
		}
	}
	if len(f.started()) != 1 || len(f.sent()) != 0 || len(f.stopped()) != 9 || len(x.pending[loc]) != 1 {
		t.Fatalf("concurrent sends bypassedcleanup: %v %v", f.commands, x.pending)
	}
}
