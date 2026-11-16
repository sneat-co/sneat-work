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

// fakeStreamer records UpdateStream calls; it never reaches a provider.
type fakeStreamer struct {
	mu      sync.Mutex
	updates []p.StreamUpdate
	err     error
	inside  int // concurrent UpdateStream calls right now
	maxIn   int // the most seen at once
	hold    chan struct{}
}

func (f *fakeStreamer) StartStream(context.Context, p.StreamStart) error { return errors.New("unused") }
func (f *fakeStreamer) StopStream(context.Context, string) error         { return errors.New("unused") }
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

// Fail closed: with nobody on air connected, nothing is sent (an empty
// participant list could let the provider show every camera).
func TestSyncNothingOnAir(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrNothingOnAir) {
		t.Fatal("no stage yet:", err)
	}
	e.setStage(stageChange(0))
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrNothingOnAir) {
		t.Fatal("empty stage:", err)
	}
	e.setStage(stageChange(1, "u9"))
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if !errors.Is(err, ErrNothingOnAir) || !slices.Equal(oa.Missing, []string{"u9"}) {
		t.Fatal("nobody connected:", oa, err)
	}
	if len(f.sent()) != 0 {
		t.Fatal("sent with nobody on air")
	}
}

func TestSyncRefusals(t *testing.T) {
	e := newEnv(t)
	x, _ := newStageStream(t, e)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, c.ErrNoRoom) {
		t.Fatal("no room:", err)
	}
	other := stageSubject
	other.Product = "other"
	if _, err := x.Sync(e.ctx, other, mark); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("unbound product:", err)
	}

	e, _, _ = twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	if _, err := x.Sync(e.ctx, stageSubject, "two\nlines"); !errors.Is(err, p.ErrInvalidRequest) {
		t.Fatal("bad overlay:", err)
	}
	down := p.NewError(p.KindUnavailable, "presence", 0)
	e.tr.presenceErr.Store(down)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, down) {
		t.Fatal("presence error:", err)
	}
	e.tr.presenceErr.Store(errCleared)
	f.err = p.NewError(p.KindUnknownOutcome, "update_stream", 0)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !p.UnknownOutcome(err) {
		t.Fatal("provider error:", err)
	}
	if len(f.sent()) != 1 {
		t.Fatal("refusals must send nothing; the provider error was one send")
	}
}

// A room record whose current epoch has no gate is treated as no room.
func TestSyncWithoutGate(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, _ := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, EpochKey(loc, e.currentEpoch()))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, c.ErrNoRoom) {
		t.Fatal(err)
	}
}

// A truncated presence listing is read as "everyone shown": the partial list
// is used, not refused.
func TestSyncTruncatedPresence(t *testing.T) {
	e, _, _ := twoConnected(t)
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u1"))
	e.tr.presenceErr.Store(p.ErrTruncated)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrNothingOnAir) {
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
			e.setStage(stageChange(0, "u1"))
			e.db.mu.Lock()
			e.db.fault = fault
			e.db.mu.Unlock()
			if _, err := x.Sync(e.ctx, stageSubject, mark); err == nil || errors.Is(err, c.ErrNoRoom) {
				t.Fatal(err)
			}
			if len(f.sent()) != 0 {
				t.Fatal("sent")
			}
		})
	}
}
