package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// fakeStreamer records StartStream, UpdateStream and StopStream calls; it
// never reaches a provider.
type fakeStreamer struct {
	mu       sync.Mutex
	starts   []p.StreamStart
	updates  []p.StreamUpdate
	stops    []string
	stopCtx  []error // ctx.Err() seen by each StopStream
	commands []string
	active   map[string]bool // accepted starts survive replacing the controller
	err      error           // UpdateStream's answer
	startErr error
	stopErr  map[string]error // per room
	inside   int              // concurrent Start/UpdateStream calls right now
	maxIn    int              // the most seen at once
	entered  chan struct{}    // when set, gets one value per Start/UpdateStream entry
	hold     chan struct{}    // when set, Start/UpdateStream wait on it
	onStop   func()
	onStart  func() // runs inside StartStream
	onUpdate func() // runs inside UpdateStream
}

func (f *fakeStreamer) enter() {
	f.mu.Lock()
	f.inside++
	f.maxIn = max(f.maxIn, f.inside)
	entered, hold := f.entered, f.hold
	f.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
	}
	if hold != nil {
		<-hold
	}
}

func (f *fakeStreamer) StartStream(_ context.Context, s p.StreamStart) error {
	f.enter()
	if f.onStart != nil {
		f.onStart()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inside--
	f.starts = append(f.starts, s)
	f.commands = append(f.commands, "start")
	if f.startErr == nil {
		if f.active == nil {
			f.active = make(map[string]bool)
		}
		f.active[s.Room] = true
	}
	return f.startErr
}

func (f *fakeStreamer) UpdateStream(_ context.Context, u p.StreamUpdate) error {
	f.enter()
	if f.onUpdate != nil {
		f.onUpdate()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inside--
	f.updates = append(f.updates, u)
	f.commands = append(f.commands, "update")
	return f.err
}

func (f *fakeStreamer) StopStream(ctx context.Context, room string) error {
	if f.onStop != nil {
		f.onStop()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, room)
	f.stopCtx = append(f.stopCtx, ctx.Err())
	f.commands = append(f.commands, "stop")
	err := f.stopErr[room]
	if err == nil {
		delete(f.active, room)
	}
	return err
}

func (f *fakeStreamer) sent() []p.StreamUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]p.StreamUpdate(nil), f.updates...)
}

func (f *fakeStreamer) stopped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stops...)
}

func (f *fakeStreamer) started() []p.StreamStart {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]p.StreamStart(nil), f.starts...)
}

// stoppedClosed: err carries the cause and ErrStreamStopped.
func stoppedClosed(err, cause error) bool {
	return errors.Is(err, cause) && errors.Is(err, ErrStreamStopped) && !errors.Is(err, ErrStreamNotCleared)
}

// causeOnly: err is the cause, nothing was stopped or left uncleared.
func causeOnly(err, cause error) bool {
	return errors.Is(err, cause) && !errors.Is(err, ErrStreamStopped) && !errors.Is(err, ErrStreamNotCleared)
}

func newStageStream(t *testing.T, e *env) (*StageStream, *fakeStreamer) {
	t.Helper()
	f := &fakeStreamer{}
	x, err := NewStageStream(e.svc, f)
	if err != nil {
		t.Fatal(err)
	}
	return x, f
}

var target = StreamTarget{MaxDuration: time.Hour}

// started: a StageStream whose stream runs with stage [u1] in the current room.
func started(t *testing.T, e *env) (*StageStream, *fakeStreamer, string) {
	t.Helper()
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
		t.Fatal(err)
	}
	return x, f, e.gate(e.currentEpoch()).RoomName
}

const mark = "🎙️ AskStage.tv  @probe"

func TestNewStageStreamRefusesMissingParts(t *testing.T) {
	e := newEnv(t)
	if _, err := NewStageStream(nil, &fakeStreamer{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := NewStageStream(e.svc, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
}

// Start puts the stage's on-air people, in stage order, on the stream; Sync
// then sends exactly the current stage.
func TestStartThenSyncSendsOnAirSessions(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName

	e.setStage(stageChange(0, "u2", "u1"))
	oa, err := x.Start(e.ctx, stageSubject, mark, target)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{sessions[1], sessions[0]}
	if oa.Room != room || !slices.Equal(oa.Layout.OnAir, want) || len(oa.Missing) != 0 || oa.Rev != 1 {
		t.Fatalf("%+v", oa)
	}
	if s := f.started(); len(s) != 1 || s[0].Room != room || !slices.Equal(s[0].Layout.OnAir, want) || s[0].Layout.Overlay != mark || s[0].MaxDuration != time.Hour {
		t.Fatalf("%+v", s)
	}

	// The host takes u2 off air: the next Sync sends only u1.
	e.setStage(stageChange(1, "u1"))
	if _, err := x.Sync(e.ctx, stageSubject, ""); err != nil {
		t.Fatal(err)
	}
	if s := f.sent(); len(s) != 1 || s[0].Room != room || !slices.Equal(s[0].Layout.OnAir, []string{sessions[0]}) || s[0].Layout.Overlay != "" {
		t.Fatalf("%+v", s)
	}
	if len(f.stopped()) != 0 {
		t.Fatal("stopped")
	}
}

// Someone on the stage who is not connected is reported, not sent; the
// others still go on air.
func TestSyncReportsMissingPeople(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1", "u9"))
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Equal(oa.Layout.OnAir, []string{sessions[0]}) || !slices.Equal(oa.Missing, []string{"u9"}) {
		t.Fatal(oa, err)
	}
	if len(f.sent()) != 1 {
		t.Fatal("not sent")
	}
}

// With nobody on air connected no layout is sent (an empty participant list
// could let the provider show every camera). With no stream running nothing
// is stopped either.
func TestSyncNothingOnAirWithoutStream(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !causeOnly(err, ErrNothingOnAir) {
		t.Fatal("no stage yet:", err)
	}
	e.setStage(stageChange(0))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !causeOnly(err, ErrNothingOnAir) {
		t.Fatal("empty stage:", err)
	}
	e.setStage(stageChange(1, "u9"))
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if !causeOnly(err, ErrNothingOnAir) || !slices.Equal(oa.Missing, []string{"u9"}) {
		t.Fatal("nobody connected:", oa, err)
	}
	if len(f.sent()) != 0 || len(f.stopped()) != 0 {
		t.Fatal("sent or stopped with no stream")
	}
}

// The review's case: u1 is on air, then the host takes the last person off
// the stage. The stale [u1] picture must not stay: no update is sent and the
// stream is stopped, once (a stopped stream is not stopped again, so a stop
// with nothing running cannot loop on the provider's answer).
func TestSyncLastPersonOffStopsStream(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	e.setStage(stageChange(1))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal(err)
	}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !causeOnly(err, ErrNothingOnAir) {
		t.Fatal("second:", err)
	}
	if len(f.sent()) != 0 || !slices.Equal(f.stopped(), []string{room}) {
		t.Fatal(f.sent(), f.stopped())
	}
	if len(x.live) != 0 {
		t.Fatal("a stopped meeting stays tracked:", x.live)
	}
}

// Whatever the stage holds, every layout ever sent lists only sessions of
// people on that stage's on-air list; a connected person who is not on the
// list (u2 here, or anyone after being taken off) never reaches the stream.
func TestSyncNeverSendsOffListPeople(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	of := map[string]string{"u1": sessions[0], "u2": sessions[1]}
	for i, onAir := range [][]string{{"u1"}, {"u1", "u2"}, {"u2"}, {}, {"u9"}, {"u1", "u9"}, {"u2", "u1"}, {"u1"}} {
		e.setStage(stageChange(i, onAir...))
		before := len(f.sent())
		_, err := x.Sync(e.ctx, stageSubject, mark)
		s := f.sent()
		if err != nil {
			if len(s) != before || !errors.Is(err, ErrNothingOnAir) {
				t.Fatal(i, "a failed Sync must send nothing:", err)
			}
			continue
		}
		var want []string
		for _, uid := range onAir {
			if sid, ok := of[uid]; ok {
				want = append(want, sid)
			}
		}
		if len(s) != before+1 || !slices.Equal(s[len(s)-1].Layout.OnAir, want) {
			t.Fatalf("%d: sent %+v, want only %v", i, s[len(s)-1], want)
		}
	}
}

// A revoked person never reaches the stream, even while the stage still
// lists them (SetStage may race a revocation), presence still shows them
// (the departure lag) and their ban failed (they stay connected).
func TestSyncRevokedNeverSent(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName
	e.setStage(stageChange(0, "u1", "u2"))
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
		t.Fatal(err)
	}
	e.tr.banErr.Store(p.NewError(p.KindUnavailable, "ban", 0))
	e.revoke("u2", c.ReasonRevokedMisconduct)
	if e.present(room) != 2 {
		t.Fatal("u2 should still be listed")
	}
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Equal(oa.Layout.OnAir, []string{sessions[0]}) || !slices.Equal(oa.Removed, []string{"u2"}) {
		t.Fatal(oa, err)
	}
	if s := f.sent(); len(s) != 1 || !slices.Equal(s[0].Layout.OnAir, []string{sessions[0]}) {
		t.Fatalf("%+v", s)
	}
	// Revoked and alone on the stage: nothing is sent, the stream stops.
	e.setStage(stageChange(1, "u2"))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal(err)
	}
	if len(f.sent()) != 1 || !slices.Equal(f.stopped(), []string{room}) {
		t.Fatal(f.sent(), f.stopped())
	}
}

// An ejection on the gate (without a revocation record) also keeps a person
// off the stream.
func TestSyncEjectedNeverSent(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u2", "u1"))
	e.editGate(func(g *GateRecord) {
		g.Ejections = append(g.Ejections, EjectionEntry{UserID: "u2", Reason: c.ReasonRevokedMisconduct, RevokedAt: tStart})
	})
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Equal(oa.Layout.OnAir, []string{sessions[0]}) || !slices.Equal(oa.Removed, []string{"u2"}) {
		t.Fatal(oa, err)
	}
	if s := f.sent(); len(s) != 1 || !slices.Equal(s[0].Layout.OnAir, []string{sessions[0]}) {
		t.Fatalf("%+v", s)
	}
}

// A person with an open "come on air" prompt who has not accepted is not on
// the on-air list, so they are never sent.
func TestSyncPromptedNotSent(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	ch := stageChange(0, "u1")
	ch.Prompt = &c.StagePrompt{PromptID: "pr1", UserID: "u2", QuestionID: "q1"}
	e.setStage(ch)
	if _, err := x.Sync(e.ctx, stageSubject, mark); err != nil {
		t.Fatal(err)
	}
	if s := f.sent(); len(s) != 1 || !slices.Equal(s[0].Layout.OnAir, []string{sessions[0]}) {
		t.Fatalf("%+v", s)
	}
}

// Two devices of one person, end to end through Enter and the fake: the
// device that joined later goes on air, and after the first device leaves
// and the person rejoins on a third, the rejoined device goes on air.
func TestSyncTwoDevicesNewestOnAir(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.clk.Add(time.Minute)
	second := e.join(e.mustAdmit("u1", 3))
	e.setStage(stageChange(0, "u1"))
	if _, err := x.Sync(e.ctx, stageSubject, mark); err != nil {
		t.Fatal(err)
	}
	e.leave(sessions[0])
	e.clk.Add(time.Minute)
	third := e.join(e.mustAdmit("u1", 4))
	if _, err := x.Sync(e.ctx, stageSubject, mark); err != nil {
		t.Fatal(err)
	}
	s := f.sent()
	if len(s) != 2 || !slices.Equal(s[0].Layout.OnAir, []string{second}) || !slices.Equal(s[1].Layout.OnAir, []string{third}) {
		t.Fatalf("%+v (second %s, third %s)", s, second, third)
	}
}

// B2: a stream still tracked in an earlier room of the meeting (an epoch
// rollover) is stopped once the current room is updated; if that stop
// fails, the host is told and the old room stays tracked.
func TestSyncStopsEarlierRoom(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	x.track(loc, "earlier-room")
	f.stopErr = map[string]error{"earlier-room": p.NewError(p.KindUnavailable, "stop_stream", 0)}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamNotCleared) {
		t.Fatal(err)
	}
	if !slices.Equal(x.live[loc], []string{room, "earlier-room"}) {
		t.Fatal(x.live)
	}
	f.stopErr = nil
	// Failed cleanup anywhere in the location now gates the next send.
	// Sync clears tracked streams and requires an explicit Start.
	updates := len(f.sent())
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamStopped) {
		t.Fatal(err)
	}
	if !slices.Equal(f.stopped(), []string{"earlier-room", room, "earlier-room"}) || len(x.live[loc]) != 0 || len(f.sent()) != updates {
		t.Fatal(f.stopped(), x.live, f.sent())
	}
}

func TestStartWaitsForEarlierStreamToStop(t *testing.T) {
	for name, stopErr := range map[string]error{
		"unavailable": p.NewError(p.KindUnavailable, "stop_stream", 0),
		"invalid request is not confirmed stopped": p.NewError(p.KindInvalidRequest, "stop_stream", 0),
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			x, f := newStageStream(t, e)
			e.setStage(stageChange(0, "u1"))
			const earlierRoom = "earlier-room"
			x.track(loc, earlierRoom)
			f.stopErr = map[string]error{earlierRoom: stopErr}

			if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, ErrStreamNotCleared) || !errors.Is(err, stopErr) {
				t.Fatalf("start returned %v, want a failed stop", err)
			}
			if len(f.started()) != 0 || !slices.Equal(x.live[loc], []string{earlierRoom}) {
				t.Fatalf("failed stop started a replacement or lost track of the earlier room: %v", x.live)
			}

			f.stopErr = nil
			f.onStart = func() {
				if got := f.stopped(); !slices.Equal(got, []string{earlierRoom, earlierRoom}) {
					t.Errorf("stops before replacement start = %v, want two attempts on the earlier stream", got)
				}
			}
			if oa, err := x.Start(e.ctx, stageSubject, mark, target); err != nil || !slices.Equal(x.live[loc], []string{oa.Room}) {
				t.Fatalf("retry: %v, tracking %v", err, x.live)
			}
		})
	}
}

// B2: Start and Sync share the lock, so a stage cleared while a start is in
// flight is seen by the next Sync, which stops the started stream.
func TestStartRacingSyncStops(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName
	e.setStage(stageChange(0, "u1", "u2"))
	f.entered, f.hold = make(chan struct{}, 1), make(chan struct{})
	var wg sync.WaitGroup
	var startErr, syncErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, startErr = x.Start(e.ctx, stageSubject, mark, target)
	}()
	<-f.entered // the start is in flight, holding the lock
	e.setStage(stageChange(1))
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, syncErr = x.Sync(e.ctx, stageSubject, mark)
	}()
	close(f.hold)
	wg.Wait()
	if startErr != nil || !stoppedClosed(syncErr, ErrNothingOnAir) || !slices.Equal(f.stopped(), []string{room}) {
		t.Fatal(startErr, syncErr, f.stopped())
	}
}

func TestQueuedSyncStopsAfterLastPersonLeaves(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f, room := started(t, e)
	f.entered, f.hold = make(chan struct{}, 2), make(chan struct{})
	release := sync.OnceFunc(func() { close(f.hold) })
	defer release()

	syncStage := func() (<-chan struct{}, <-chan error) {
		submitted, done := make(chan struct{}), make(chan error, 1)
		go func() {
			close(submitted)
			_, err := x.Sync(e.ctx, stageSubject, mark)
			done <- err
		}()
		return submitted, done
	}
	_, inFlight := syncStage()
	select {
	case <-f.entered:
	case err := <-inFlight:
		t.Fatalf("first Sync returned before sending a layout: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("first Sync did not reach the provider barrier")
	}
	queued, afterRemoval := syncStage()
	<-queued
	e.setStage(stageChange(1))
	release()

	if err := <-inFlight; err != nil {
		t.Fatalf("in-flight Sync: %v", err)
	}
	if err := <-afterRemoval; !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatalf("queued Sync: %v", err)
	}
	if got := f.sent(); len(got) != 1 || got[0].Room != room || !slices.Equal(got[0].Layout.OnAir, []string{sessions[0]}) {
		t.Fatalf("updates = %+v, want only the in-flight layout", got)
	}
	if !slices.Equal(f.commands, []string{"start", "update", "stop"}) || !slices.Equal(f.stopped(), []string{room}) || len(x.live) != 0 || f.active[room] {
		t.Fatalf("commands=%v stops=%v tracked=%v provider active=%v", f.commands, f.stopped(), x.live, f.active)
	}
}

func TestReplacementStageStreamCannotRetryAnUntrackedStop(t *testing.T) {
	e, _, _ := twoConnected(t)
	original, f, room := started(t, e)
	e.setStage(stageChange(1))
	refused := p.NewError(p.KindUnavailable, "stop_stream", 0)
	f.stopErr = map[string]error{room: refused}
	if _, err := original.Sync(e.ctx, stageSubject, mark); !errors.Is(err, refused) || !errors.Is(err, ErrStreamNotCleared) {
		t.Fatalf("original Sync: %v", err)
	}
	if !slices.Equal(original.live[loc], []string{room}) || !f.active[room] {
		t.Fatalf("refusal: tracked=%v provider active=%v", original.live, f.active)
	}

	// Keep the persisted room/stage and fake provider while replacing the
	// controller, which initializes its own empty process-local tracking.
	replacement, err := NewStageStream(e.svc, f)
	if err != nil {
		t.Fatal(err)
	}
	f.stopErr = nil
	if _, err := replacement.Sync(e.ctx, stageSubject, mark); !causeOnly(err, ErrNothingOnAir) {
		t.Fatalf("replacement Sync: %v", err)
	}
	if !slices.Equal(f.commands, []string{"start", "stop"}) || len(replacement.live) != 0 || !f.active[room] {
		t.Fatalf("replacement: commands=%v tracked=%v provider active=%v", f.commands, replacement.live, f.active)
	}

	// The original controller still has enough information to retry.
	if _, err := original.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatalf("original retry: %v", err)
	}
	if !slices.Equal(f.commands, []string{"start", "stop", "stop"}) || !slices.Equal(f.stopped(), []string{room, room}) || len(original.live) != 0 || f.active[room] {
		t.Fatalf("retry: commands=%v stops=%v tracked=%v provider active=%v", f.commands, f.stopped(), original.live, f.active)
	}
}

// A start the provider definitely refused started nothing: no stop. A start
// with an unknown outcome may be running: it is stopped.
func TestStartFailures(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName
	e.setStage(stageChange(0, "u1"))
	refused := p.NewError(p.KindStreamingNotAllowed, "start_stream", 0)
	f.startErr = refused
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !causeOnly(err, refused) {
		t.Fatal(err)
	}
	if len(f.stopped()) != 0 || len(x.live) != 0 {
		t.Fatal(f.stopped(), x.live)
	}
	lost := p.NewError(p.KindUnknownOutcome, "start_stream", 0)
	f.startErr = lost
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !stoppedClosed(err, lost) {
		t.Fatal(err)
	}
	if !slices.Equal(f.stopped(), []string{room}) {
		t.Fatal(f.stopped())
	}
	// A start whose picture cannot be built sends nothing.
	e.setStage(stageChange(1))
	if _, err := x.Start(e.ctx, stageSubject, mark, target); !causeOnly(err, ErrNothingOnAir) || len(f.started()) != 2 {
		t.Fatal(err, f.started())
	}
}

// A definite refusal of an update in a tracked room still stops it; an
// untracked room's definite refusal stops nothing.
func TestSyncUpdateRefused(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	gone := p.NewError(p.KindNotFound, "update_stream", 0)
	f.err = gone
	if _, err := x.Sync(e.ctx, stageSubject, mark); !causeOnly(err, gone) || len(f.stopped()) != 0 {
		t.Fatal(err, f.stopped())
	}
	e2, _, _ := twoConnected(t)
	x2, f2, room := started(t, e2)
	f2.err = gone
	if _, err := x2.Sync(e2.ctx, stageSubject, mark); !stoppedClosed(err, gone) || !slices.Equal(f2.stopped(), []string{room}) {
		t.Fatal(err, f2.stopped())
	}
}

// A not-found update does not prove a tracked stream stopped when the stop
// is refused. This is a fake-provider contract, not a mapping of Daily 400s.
func TestSyncNotFoundWithInvalidStopRetainsTracking(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	gone := p.NewError(p.KindNotFound, "update_stream", 0)
	refused := p.NewError(p.KindInvalidRequest, "stop_stream", 0)
	f.err = gone
	f.stopErr = map[string]error{room: refused}
	for attempt := 0; attempt < 2; attempt++ {
		_, err := x.Sync(e.ctx, stageSubject, mark)
		if !errors.Is(err, gone) || !errors.Is(err, refused) || !errors.Is(err, ErrStreamNotCleared) || errors.Is(err, ErrStreamStopped) {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		if !slices.Equal(x.live[loc], []string{room}) || len(f.started()) != 1 || len(f.stopped()) != attempt+1 {
			t.Fatalf("attempt %d lost tracking or started another stream: live=%v starts=%v stops=%v", attempt, x.live, f.started(), f.stopped())
		}
	}
	// Only a successful stop clears tracking. Another refused update after
	// that does not cause a redundant stop, and an explicit Start can progress.
	f.stopErr = nil
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, gone) || len(x.live) != 0 {
		t.Fatalf("confirmed stop: %v, live=%v", err, x.live)
	}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !causeOnly(err, gone) || len(f.stopped()) != 3 {
		t.Fatalf("already cleared: %v, stops=%v", err, f.stopped())
	}
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil || len(f.started()) != 2 || !slices.Equal(x.live[loc], []string{room}) {
		t.Fatalf("restart: %v, starts=%v, live=%v", err, f.started(), x.live)
	}
}

// Even an apparently current advisory cannot substitute for a successful stop.
func TestEndedRetainsStreamUntilStop(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	x.track(loc, "earlier-room")
	x.Ended(stageSubject, "earlier-room")
	if !slices.Equal(x.live[loc], []string{room, "earlier-room"}) {
		t.Fatal(x.live)
	}
	x.Ended(stageSubject, room)
	e.setStage(stageChange(1))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) || !slices.Equal(f.stopped(), []string{room, "earlier-room"}) || len(x.live) != 0 || f.active[room] {
		t.Fatal(err, f.stopped(), x.live, f.active)
	}
}

// An advisory for the previous start cannot prove that the next same-room
// stream ended. Exercise the subsequent provider stop, not just the map.
func TestEndedDelayedAdvisoryRetainsRestartedStream(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		t.Run(strconv.FormatBool(refuse), func(t *testing.T) {
			e, _, _ := twoConnected(t)
			x, f, room := started(t, e)
			e.setStage(stageChange(1))
			if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) || f.active[room] {
				t.Fatalf("stop first start: err=%v active=%v", err, f.active)
			}
			e.setStage(stageChange(2, "u1"))
			if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil || !f.active[room] {
				t.Fatalf("restart: err=%v active=%v", err, f.active)
			}
			x.Ended(stageSubject, room)
			x.Ended(stageSubject, room)
			if !slices.Equal(f.commands, []string{"start", "stop", "start"}) || !f.active[room] {
				t.Fatalf("advisory sent a command or stopped restart: commands=%v active=%v", f.commands, f.active)
			}
			e.setStage(stageChange(3))
			refused := p.NewError(p.KindUnavailable, "stop_stream", 0)
			if refuse {
				f.stopErr = map[string]error{room: refused}
			}
			_, err := x.Sync(e.ctx, stageSubject, mark)
			if !slices.Equal(f.stopped(), []string{room, room}) {
				t.Fatalf("restart cleanup omitted provider stop: err=%v stops=%v active=%v", err, f.stopped(), f.active)
			}
			if refuse {
				if !errors.Is(err, ErrStreamNotCleared) || !errors.Is(err, refused) || !errors.Is(err, ErrNothingOnAir) || !f.active[room] || !slices.Equal(x.live[loc], []string{room}) {
					t.Fatalf("refused stop lost recovery: err=%v live=%v active=%v", err, x.live, f.active)
				}
				x.Ended(stageSubject, room)
				f.stopErr = nil
				_, err = x.Sync(e.ctx, stageSubject, mark)
				if !slices.Equal(f.stopped(), []string{room, room, room}) {
					t.Fatalf("advisory suppressed retry: %v", f.stopped())
				}
			}
			if !stoppedClosed(err, ErrNothingOnAir) || f.active[room] || len(x.live) != 0 {
				t.Fatalf("successful cleanup: err=%v live=%v active=%v", err, x.live, f.active)
			}
		})
	}
}

func TestEndedAdvisoryPreservesOtherTargets(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	other := stageSubject
	other.Product = "other"
	otherLoc := subjectLocation(other)
	x.track(loc, "earlier-room")
	x.track(otherLoc, room)
	for _, hint := range []struct {
		sub  c.Subject
		room string
	}{{stageSubject, "unknown-room"}, {other, "unknown-room"}, {stageSubject, "earlier-room"}, {other, room}} {
		x.Ended(hint.sub, hint.room)
	}
	if !slices.Equal(x.live[loc], []string{room, "earlier-room"}) || !slices.Equal(x.live[otherLoc], []string{room}) || !slices.Equal(f.commands, []string{"start"}) {
		t.Fatalf("advisories changed targets or sent commands: live=%v commands=%v", x.live, f.commands)
	}
	e.setStage(stageChange(1))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) || !slices.Equal(f.stopped(), []string{room, "earlier-room"}) || !slices.Equal(x.live[otherLoc], []string{room}) {
		t.Fatalf("subject cleanup did not preserve isolation: err=%v live=%v stops=%v", err, x.live, f.stopped())
	}
}

// M5: the stop runs on a fresh context: a request cancelled mid-update still
// stops the stream.
func TestSyncStopsOnCancelledContext(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	ctx, cancel := context.WithCancel(e.ctx)
	lost := p.NewError(p.KindUnknownOutcome, "update_stream", 0)
	f.err, f.onUpdate = lost, cancel
	if _, err := x.Sync(ctx, stageSubject, mark); !stoppedClosed(err, lost) {
		t.Fatal(err)
	}
	if !slices.Equal(f.stopped(), []string{room}) || f.stopCtx[0] != nil {
		t.Fatal(f.stopped(), f.stopCtx)
	}
}

// A stop that fails is reported as ErrStreamNotCleared with both errors, so
// the host knows the stream may still show an old picture and retries.
func TestSyncStopFails(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	stopErr := p.NewError(p.KindUnavailable, "stop_stream", 0)
	f.stopErr = map[string]error{room: stopErr}
	e.setStage(stageChange(1))
	_, err := x.Sync(e.ctx, stageSubject, mark)
	if !errors.Is(err, ErrNothingOnAir) || !errors.Is(err, stopErr) || !errors.Is(err, ErrStreamNotCleared) || errors.Is(err, ErrStreamStopped) {
		t.Fatal(err)
	}
	f.stopErr = nil
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal("retry:", err)
	}
}

func TestSyncRefusals(t *testing.T) {
	e := newEnv(t)
	x, f0 := newStageStream(t, e)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !causeOnly(err, c.ErrNoRoom) {
		t.Fatal("no room:", err)
	}
	other := stageSubject
	other.Product = "other"
	if _, err := x.Sync(e.ctx, other, mark); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("unbound product:", err)
	}
	if len(f0.sent()) != 0 || len(f0.stopped()) != 0 {
		t.Fatal("no room / unbound: nothing to send or stop")
	}

	for name, setup := range map[string]func(*env, *fakeStreamer) error{
		"bad overlay": func(*env, *fakeStreamer) error { return p.ErrInvalidRequest },
		"presence": func(e *env, _ *fakeStreamer) error {
			down := p.NewError(p.KindUnavailable, "presence", 0)
			e.tr.presenceErr.Store(down)
			return down
		},
		"provider": func(_ *env, f *fakeStreamer) error {
			f.err = p.NewError(p.KindUnknownOutcome, "update_stream", 0)
			return f.err
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			x, f, room := started(t, e)
			cause := setup(e, f)
			overlay := mark
			if name == "bad overlay" {
				overlay = "two\nlines"
			}
			if _, err := x.Sync(e.ctx, stageSubject, overlay); !stoppedClosed(err, cause) {
				t.Fatal(err)
			}
			if !slices.Equal(f.stopped(), []string{room}) {
				t.Fatal(f.stopped())
			}
		})
	}
}

// M3: a gate made under another provider account or mode is refused with no
// room named, and only the streams this StageStream started are stopped.
func TestSyncOtherAccount(t *testing.T) {
	for name, edit := range map[string]func(*GateRecord){
		"account": func(g *GateRecord) { g.Account = "other-account" },
		"mode":    func(g *GateRecord) { g.Mode = string(p.ModeLive) },
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			x, f, room := started(t, e)
			e.editGate(edit)
			oa, err := x.Sync(e.ctx, stageSubject, mark)
			if !stoppedClosed(err, errProvider) || oa.Room != "" || len(f.sent()) != 0 || !slices.Equal(f.stopped(), []string{room}) {
				t.Fatal(oa, err, f.stopped())
			}
		})
	}
}

// M3: a gate that is not open, or is past ClosesAt, is not streamed from.
func TestSyncRoomClosing(t *testing.T) {
	for name, act := range map[string]func(*env){
		"closing": func(e *env) { e.editGate(func(g *GateRecord) { g.State = GateClosing }) },
		"past":    func(e *env) { e.clk.Set(e.gate(e.currentEpoch()).ClosesAt) },
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			x, f, room := started(t, e)
			act(e)
			if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrRoomClosing) {
				t.Fatal(err)
			}
			if len(f.sent()) != 0 || !slices.Equal(f.stopped(), []string{room}) {
				t.Fatal(f.sent(), f.stopped())
			}
		})
	}
}

// m8: a stored on-air list longer than c.MaxOnAir is refused.
func TestSyncStoredOnAirTooLong(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	var r RoomRecord
	e.get(RoomKey(loc), &r)
	for i := range c.MaxOnAir {
		r.Stage.OnAir = append(r.Stage.OnAir, "u"+strconv.Itoa(10+i))
	}
	e.put(RoomKey(loc), &r)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrInvalidRequest) || !slices.Equal(f.stopped(), []string{room}) {
		t.Fatal(err, f.stopped())
	}
}

// A room record whose current epoch has no gate is treated as no room; the
// stream that was started is stopped.
func TestSyncWithoutGate(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, EpochKey(loc, e.currentEpoch()))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, c.ErrNoRoom) || !slices.Equal(f.stopped(), []string{room}) {
		t.Fatal(err, f.stopped())
	}
}

// truncatedTransport lists the room's real presence but reports it
// truncated, as a page cut would.
type truncatedTransport struct{ p.Transport }

func (t truncatedTransport) Presence(ctx context.Context, room string) ([]p.PresentParticipant, error) {
	pp, err := t.Transport.Presence(ctx, room)
	if err != nil {
		return nil, err
	}
	return pp, p.ErrTruncated
}

// M6: a truncated presence listing is refused even when it lists the on-air
// person: a partial page cannot tell which of their devices is newest.
func TestSyncTruncatedPresence(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f, room := started(t, e)
	e.svc.cf.transport = truncatedTransport{e.svc.cf.transport}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, p.ErrTruncated) {
		t.Fatal(err)
	}
	if len(f.sent()) != 0 || !slices.Equal(f.stopped(), []string{room}) {
		t.Fatal(f.sent(), f.stopped())
	}
}

// M7: one call at a time, and every call reads the stage under the lock. A
// Sync queued behind one that is still sending [u1, u2] sends the stage as it
// is when it runs ([u1]), never the list it would have read while waiting.
func TestSyncOneAtATime(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1", "u2"))
	f.entered, f.hold = make(chan struct{}, 4), make(chan struct{})
	var wg sync.WaitGroup
	syncs := func(n int) {
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = x.Sync(e.ctx, stageSubject, mark)
			}()
		}
	}
	syncs(1)
	<-f.entered // the first Sync holds the lock inside UpdateStream
	syncs(2)
	e.setStage(stageChange(1, "u1"))
	close(f.hold)
	wg.Wait()
	s := f.sent()
	if f.maxIn != 1 || len(s) != 3 || !slices.Equal(s[0].Layout.OnAir, []string{sessions[0], sessions[1]}) {
		t.Fatalf("max concurrent %d, sent %+v", f.maxIn, s)
	}
	for _, u := range s[1:] {
		if !slices.Equal(u.Layout.OnAir, []string{sessions[0]}) {
			t.Fatalf("a queued Sync sent an old list: %+v", s)
		}
	}
}

func alias(t *testing.T, s string) p.Alias {
	t.Helper()
	a, err := p.ParseAlias(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The newest connection of each person goes on air; a tie on the join time
// is broken by the larger session id, so the choice is deterministic.
func TestOnAirSessionsPicksNewest(t *testing.T) {
	aA, aB := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	gate := &GateRecord{Participants: []ParticipantEntry{{UserID: "u1", Alias: aA}, {UserID: "u2", Alias: aB}}}
	t0 := time.Unix(1_800_000_000, 0)
	present := []p.PresentParticipant{
		{SessionID: "s-old", Alias: alias(t, aA), Slot: 1, JoinedAt: t0},
		{SessionID: "s-new", Alias: alias(t, aA), Slot: 2, JoinedAt: t0.Add(time.Minute)},
		{SessionID: "s-b1", Alias: alias(t, aB), Slot: 1, JoinedAt: t0},
		{SessionID: "s-b2", Alias: alias(t, aB), Slot: 2, JoinedAt: t0},
	}
	sessions, missing := onAirSessions([]string{"u1", "u2", "u3"}, gate, present)
	if !slices.Equal(sessions, []string{"s-new", "s-b2"}) || !slices.Equal(missing, []string{"u3"}) {
		t.Fatal(sessions, missing)
	}
	// Order of the listing does not matter.
	slices.Reverse(present)
	if sessions, _ = onAirSessions([]string{"u1", "u2"}, gate, present); !slices.Equal(sessions, []string{"s-new", "s-b2"}) {
		t.Fatal(sessions)
	}
}

// m8: a malformed gate entry with an empty alias never matches a connection
// whose alias is empty too.
func TestOnAirSessionsEmptyAlias(t *testing.T) {
	gate := &GateRecord{Participants: []ParticipantEntry{{UserID: "u1"}}}
	sessions, missing := onAirSessions([]string{"u1"}, gate, []p.PresentParticipant{{SessionID: "s1"}})
	if len(sessions) != 0 || !slices.Equal(missing, []string{"u1"}) {
		t.Fatal(sessions, missing)
	}
}

// A failed read of the room or of its gate is returned and nothing is sent.
// With no stream running nothing is stopped; after a start, it is stopped.
func TestSyncReadFaults(t *testing.T) {
	for name, fault := range map[string]func() func(string, string) error{
		"room": func() func(string, string) error {
			return func(op, _ string) error {
				if op == "read" {
					return errors.New("injected read fault")
				}
				return nil
			}
		},
		"gate":       func() func(string, string) error { return failNth("read", "/epochs/", 1) },
		"revocation": func() func(string, string) error { return failNth("read", "/revocations/", 1) },
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			x, f := newStageStream(t, e)
			room := e.gate(e.currentEpoch()).RoomName
			e.setStage(stageChange(0, "u1"))
			setFault := func(fn func(string, string) error) {
				e.db.mu.Lock()
				e.db.fault = fn
				e.db.mu.Unlock()
			}
			setFault(fault())
			_, err := x.Sync(e.ctx, stageSubject, mark)
			if err == nil || errors.Is(err, c.ErrNoRoom) || errors.Is(err, ErrStreamStopped) || errors.Is(err, ErrStreamNotCleared) {
				t.Fatal("no stream:", err)
			}
			if len(f.sent()) != 0 || len(f.stopped()) != 0 {
				t.Fatal("sent or stopped")
			}
			setFault(nil)
			if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
				t.Fatal(err)
			}
			setFault(fault())
			if _, err = x.Sync(e.ctx, stageSubject, mark); err == nil || !errors.Is(err, ErrStreamStopped) {
				t.Fatal("after a start:", err)
			}
			if len(f.sent()) != 0 || !slices.Equal(f.stopped(), []string{room}) {
				t.Fatal(f.sent(), f.stopped())
			}
		})
	}
}

// OnAirLayout refuses an unbound product on its own (Sync checks first).
func TestOnAirLayoutRefusesUnbound(t *testing.T) {
	e := newEnv(t)
	other := stageSubject
	other.Product = "other"
	if _, err := e.svc.OnAirLayout(e.ctx, other, mark); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
}

func TestShowStreamUsesCurrentBroadcastConsentWithStaleStage(t *testing.T) {
	e, sessions, _ := twoConnected(t, withRoomKind(RoomShow))
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1", "u2"))
	e.consent("u1", c.ConsentYes, "wording")
	picture, err := x.Start(e.ctx, stageSubject, mark, target)
	if err != nil || !slices.Equal(picture.Layout.OnAir, []string{sessions[0]}) {
		t.Fatalf("initially only the first person consented: %+v %v", picture, err)
	}
	e.consent("u2", c.ConsentYes, "wording")
	e.consent("u1", c.ConsentWithdrawn, "wording")
	picture, err = x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Equal(picture.Layout.OnAir, []string{sessions[1]}) || !slices.Equal(f.sent()[0].Layout.OnAir, []string{sessions[1]}) {
		t.Fatalf("withdrawn person still selected by stage: %+v %v", picture, err)
	}
	e.consent("u2", c.ConsentWithdrawn, "wording")
	_, err = x.Sync(e.ctx, stageSubject, mark)
	if !stoppedClosed(err, ErrNothingOnAir) || len(f.stopped()) != 1 {
		t.Fatalf("last consent withdrawn: %v, stops %v", err, f.stopped())
	}
}

func TestShowStreamOmitsExpiredTurnWhileStageCleanupIsPending(t *testing.T) {
	e, sessions, _ := twoConnected(t, withRoomKind(RoomShow))
	e.consent("u1", c.ConsentYes, "wording")
	e.consent("u2", c.ConsentYes, "wording")
	end := e.clk.Now().Add(time.Minute)
	e.promptAndTurn(end)
	x, _ := newStageStream(t, e)
	picture, err := x.Start(e.ctx, stageSubject, mark, target)
	if err != nil || !slices.Equal(picture.Layout.OnAir, sessions[:]) {
		t.Fatalf("active turn: %+v %v", picture, err)
	}
	e.clk.Set(end)
	picture, err = x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Equal(picture.Layout.OnAir, sessions[:1]) {
		t.Fatalf("ended turn: %+v %v", picture, err)
	}
}

func TestShowStreamStopsWhenConsentCannotBeRead(t *testing.T) {
	e, _, _ := twoConnected(t, withRoomKind(RoomShow))
	e.consent("u1", c.ConsentYes, "wording")
	x, f, room := started(t, e)
	e.db.mu.Lock()
	e.db.fault = failNth("read", "/attendees/u1", 1)
	e.db.mu.Unlock()
	_, err := x.Sync(e.ctx, stageSubject, mark)
	if !errors.Is(err, ErrStreamStopped) || !slices.Equal(f.stopped(), []string{room}) || len(f.sent()) != 0 {
		t.Fatalf("unreadable consent: %v stops %v", err, f.stopped())
	}
}

func TestShowStreamRechecksEvidenceAfterProviderIO(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*env)
		want   error
	}{
		{"consent withdrawn", func(e *env) { e.consent("u1", c.ConsentWithdrawn, "words") }, ErrNothingOnAir},
		{"room closing", func(e *env) { e.editGate(func(g *GateRecord) { g.State = GateClosing }) }, ErrRoomClosing},
		{"room replaced", func(e *env) { e.editGate(func(g *GateRecord) { g.RoomName = "replacement-room" }) }, ErrRoomClosing},
		{"gate missing", func(e *env) {
			epoch := e.currentEpoch()
			if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Delete(ctx, EpochKey(loc, epoch))
			}); err != nil {
				e.t.Fatal(err)
			}
		}, c.ErrNoRoom},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, _, _ := twoConnected(t, withRoomKind(RoomShow))
			e.setStage(stageChange(0, "u1"))
			e.consent("u1", c.ConsentYes, "words")
			x, f := newStageStream(t, e)
			e.tr.presenceHook = func() { test.change(e) }
			if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, test.want) || len(f.started()) != 0 {
				t.Fatal(err, f.started())
			}
		})
	}
	t.Run("withdrawal while stopping an earlier stream", func(t *testing.T) {
		e, _, _ := twoConnected(t, withRoomKind(RoomShow))
		e.setStage(stageChange(0, "u1"))
		e.consent("u1", c.ConsentYes, "words")
		x, f := newStageStream(t, e)
		x.track(loc, "old-room")
		f.onStop = func() { e.consent("u1", c.ConsentWithdrawn, "words") }
		if _, err := x.Start(e.ctx, stageSubject, mark, target); !errors.Is(err, ErrNothingOnAir) || len(f.started()) != 0 || !slices.Equal(f.stopped(), []string{"old-room"}) {
			t.Fatal(err, f.started(), f.stopped())
		}
	})
}
