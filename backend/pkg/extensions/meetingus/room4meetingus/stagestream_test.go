package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// fakeStreamer records UpdateStream and StopStream calls; it never reaches a
// provider.
type fakeStreamer struct {
	mu      sync.Mutex
	updates []p.StreamUpdate
	stops   []string
	err     error
	stopErr error
	inside  int // concurrent UpdateStream calls right now
	maxIn   int // the most seen at once
	hold    chan struct{}
}

func (f *fakeStreamer) StartStream(context.Context, p.StreamStart) error { return errors.New("unused") }
func (f *fakeStreamer) StopStream(_ context.Context, room string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, room)
	return f.stopErr
}

func (f *fakeStreamer) stopped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stops...)
}

// stoppedClosed: err carries the cause and ErrStreamStopped.
func stoppedClosed(err, cause error) bool {
	return errors.Is(err, cause) && errors.Is(err, ErrStreamStopped) && !errors.Is(err, ErrStreamNotCleared)
}
func (f *fakeStreamer) UpdateStream(_ context.Context, u p.StreamUpdate) error {
	f.mu.Lock()
	f.inside++
	f.maxIn = max(f.maxIn, f.inside)
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inside--
	f.updates = append(f.updates, u)
	return f.err
}

func (f *fakeStreamer) sent() []p.StreamUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]p.StreamUpdate(nil), f.updates...)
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

// The stage's on-air people, in stage order, become their provider sessions,
// and Sync sends exactly that layout (with the overlay) to the room's stream.
func TestSyncSendsOnAirSessions(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName

	e.setStage(stageChange(0, "u2", "u1"))
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if err != nil {
		t.Fatal(err)
	}
	want := p.StreamLayout{OnAir: []string{sessions[1], sessions[0]}, Overlay: mark}
	if oa.Room != room || !slices.Equal(oa.Layout.OnAir, want.OnAir) || oa.Layout.Overlay != mark || len(oa.Missing) != 0 || oa.Rev != 1 {
		t.Fatalf("%+v", oa)
	}
	if s := f.sent(); len(s) != 1 || s[0].Room != room || !slices.Equal(s[0].Layout.OnAir, want.OnAir) || s[0].Layout.Overlay != mark {
		t.Fatalf("%+v", s)
	}

	// The host takes u2 off air: the next Sync sends only u1.
	e.setStage(stageChange(1, "u1"))
	if _, err := x.Sync(e.ctx, stageSubject, ""); err != nil {
		t.Fatal(err)
	}
	if s := f.sent(); len(s) != 2 || !slices.Equal(s[1].Layout.OnAir, []string{sessions[0]}) || s[1].Layout.Overlay != "" {
		t.Fatalf("%+v", s)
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

// Fail closed: with nobody on air connected, no layout is sent (an empty
// participant list could let the provider show every camera) and the stream
// is stopped, so it cannot keep showing its last picture.
func TestSyncNothingOnAir(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal("no stage yet:", err)
	}
	e.setStage(stageChange(0))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal("empty stage:", err)
	}
	e.setStage(stageChange(1, "u9"))
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if !stoppedClosed(err, ErrNothingOnAir) || !slices.Equal(oa.Missing, []string{"u9"}) {
		t.Fatal("nobody connected:", oa, err)
	}
	if len(f.sent()) != 0 {
		t.Fatal("sent with nobody on air")
	}
	if s := f.stopped(); !slices.Equal(s, []string{room, room, room}) {
		t.Fatal("each Sync must stop the stream:", s)
	}
}

// The review's case: u1 is on air, then the host takes the last person off
// the stage. The stale [u1] picture must not stay: no update is sent and the
// stream is stopped.
func TestSyncLastPersonOffStopsStream(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName
	e.setStage(stageChange(0, "u1"))
	if _, err := x.Sync(e.ctx, stageSubject, mark); err != nil {
		t.Fatal(err)
	}
	e.setStage(stageChange(1))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal(err)
	}
	if s := f.sent(); len(s) != 1 || !slices.Equal(s[0].Layout.OnAir, []string{sessions[0]}) {
		t.Fatalf("%+v", s)
	}
	if s := f.stopped(); !slices.Equal(s, []string{room}) {
		t.Fatal(s)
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
			if len(s) != before || !errors.Is(err, ErrStreamStopped) {
				t.Fatal(i, "a failed Sync must send nothing and stop:", err)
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

func TestSyncRefusals(t *testing.T) {
	e := newEnv(t)
	x, f0 := newStageStream(t, e)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, c.ErrNoRoom) || errors.Is(err, ErrStreamNotCleared) {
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

	e, _, _ = twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName
	e.setStage(stageChange(0, "u1"))
	if _, err := x.Sync(e.ctx, stageSubject, "two\nlines"); !stoppedClosed(err, p.ErrInvalidRequest) {
		t.Fatal("bad overlay:", err)
	}
	down := p.NewError(p.KindUnavailable, "presence", 0)
	e.tr.presenceErr.Store(down)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, down) {
		t.Fatal("presence error:", err)
	}
	e.tr.presenceErr.Store(errCleared)
	f.err = p.NewError(p.KindUnknownOutcome, "update_stream", 0)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !p.UnknownOutcome(err) || !errors.Is(err, ErrStreamStopped) {
		t.Fatal("provider error:", err)
	}
	if len(f.sent()) != 1 {
		t.Fatal("refusals must send nothing; the provider error was one send")
	}
	if s := f.stopped(); !slices.Equal(s, []string{room, room, room}) {
		t.Fatal(s)
	}
}

// A stop that fails is reported as ErrStreamNotCleared with both errors, so
// the host knows the stream may still show an old picture and retries.
func TestSyncStopFails(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	stopErr := p.NewError(p.KindUnavailable, "stop_stream", 0)
	f.stopErr = stopErr
	_, err := x.Sync(e.ctx, stageSubject, mark)
	if !errors.Is(err, ErrNothingOnAir) || !errors.Is(err, stopErr) || !errors.Is(err, ErrStreamNotCleared) || errors.Is(err, ErrStreamStopped) {
		t.Fatal(err)
	}
}

// A room whose provider room changed since the last send (a new epoch) gets
// both streams stopped: the one read and the one last sent to.
func TestSyncStopsReadAndLastSentRooms(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	room := e.gate(e.currentEpoch()).RoomName
	x.rooms[loc] = "earlier-room"
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal(err)
	}
	if s := f.stopped(); !slices.Equal(s, []string{room, "earlier-room"}) {
		t.Fatal(s)
	}
}

// A room record whose current epoch has no gate is treated as no room; with
// nothing sent before there is no stream to stop, but once a picture was
// sent, that stream is stopped.
func TestSyncWithoutGate(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	room := e.gate(e.currentEpoch()).RoomName
	if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, EpochKey(loc, e.currentEpoch()))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, c.ErrNoRoom) || errors.Is(err, ErrStreamStopped) {
		t.Fatal(err)
	}
	if len(f.stopped()) != 0 {
		t.Fatal("nothing to stop")
	}
	x.rooms[loc] = room
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, c.ErrNoRoom) {
		t.Fatal(err)
	}
	if s := f.stopped(); !slices.Equal(s, []string{room}) {
		t.Fatal(s)
	}
}

// A truncated presence listing is read as "everyone shown": the partial list
// is used, not refused.
func TestSyncTruncatedPresence(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	e.tr.presenceErr.Store(p.ErrTruncated)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !stoppedClosed(err, ErrNothingOnAir) {
		t.Fatal("an empty truncated list is nobody connected:", err)
	}
	if len(f.sent()) != 0 {
		t.Fatal("sent")
	}
}

// One Sync at a time, across every room the StageStream serves.
func TestSyncOneAtATime(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	f.hold = make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = x.Sync(e.ctx, stageSubject, mark)
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(f.hold)
	wg.Wait()
	if f.maxIn != 1 || len(f.sent()) != 3 {
		t.Fatalf("max concurrent %d, sent %d", f.maxIn, len(f.sent()))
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

// A failed read of the room or of its gate is returned and nothing is sent.
// The provider room cannot be read, so the stream last sent to is stopped;
// with none sent before, the host is told the stream is not cleared.
func TestSyncReadFaults(t *testing.T) {
	for name, fault := range map[string]func(string, string) error{
		"room": func(op, _ string) error {
			if op == "read" {
				return errors.New("injected read fault")
			}
			return nil
		},
		"gate": failNth("read", "/epochs/", 1),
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
			setFault(fault)
			_, err := x.Sync(e.ctx, stageSubject, mark)
			if err == nil || errors.Is(err, c.ErrNoRoom) || !errors.Is(err, ErrStreamNotCleared) {
				t.Fatal("nothing sent before:", err)
			}
			if len(f.sent()) != 0 || len(f.stopped()) != 0 {
				t.Fatal("sent or stopped")
			}
			setFault(nil)
			if _, err := x.Sync(e.ctx, stageSubject, mark); err != nil {
				t.Fatal(err)
			}
			e.setStage(stageChange(1))
			setFault(fault)
			if _, err = x.Sync(e.ctx, stageSubject, mark); err == nil || !errors.Is(err, ErrStreamStopped) {
				t.Fatal("after a send:", err)
			}
			if len(f.sent()) != 1 || !slices.Equal(f.stopped(), []string{room}) {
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
