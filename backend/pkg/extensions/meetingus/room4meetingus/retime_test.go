package room4meetingus

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func withRetime() Option {
	return func(cf *config) {
		b := cf.products[product]
		b.Retime = true
		cf.products[product] = b
	}
}

var retimeSubject = c.Subject{Product: product, SpaceID: space, MeetingID: meetingID}

// openRoom is a room whose epoch 1 is open with a ready provider room.
func openRoom(t *testing.T, opts ...Option) *env {
	t.Helper()
	e := newEnv(t, opts...)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	return e
}

// A binding that allows it moves an open room's close: the provider room's
// expiry first (read back), then the epoch's close and end, and the epoch is
// queued for a sweep now.
func TestRetimeMovesTheOpenRoom(t *testing.T) {
	e := openRoom(t, withRetime())
	g := e.gate(1)
	later := g.ClosesAt.Add(30 * time.Minute)
	got, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: later})
	if err != nil || !got.Equal(later) {
		t.Fatal(got, err)
	}
	g = e.gate(1)
	if !g.ClosesAt.Equal(later) || !g.EndsAt.Equal(later) {
		t.Fatalf("gate %v %v", g.ClosesAt, g.EndsAt)
	}
	room, err := e.tr.Transport.GetRoom(e.ctx, g.RoomName)
	if err != nil || !room.Profile.ExpiresAt.Equal(later) {
		t.Fatal(room.Profile.ExpiresAt, err)
	}
	var sw SweepRecord
	if !e.get(SweepKey(loc, 1), &sw) || !sw.DueAt.Equal(e.clk.Now()) {
		t.Fatalf("sweep %+v", sw)
	}
	// Earlier (an early end): the same path.
	sooner := e.clk.Now().Add(2 * time.Minute)
	if got, err = e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: sooner}); err != nil || !got.Equal(sooner) {
		t.Fatal(got, err)
	}
	if g = e.gate(1); !g.ClosesAt.Equal(sooner) {
		t.Fatal(g.ClosesAt)
	}
}

// The same value again changes nothing and calls no provider.
func TestRetimeIsIdempotent(t *testing.T) {
	e := openRoom(t, withRetime())
	later := e.gate(1).ClosesAt.Add(30 * time.Minute)
	if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: later}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	e.svc.cf.transport = &hookTransport{Transport: e.svc.cf.transport, after: func() { calls++ }}
	seq := e.gate(1).Seq
	got, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: later})
	if err != nil || !got.Equal(later) || calls != 0 || e.gate(1).Seq != seq {
		t.Fatal(got, err)
	}
}

// CommittedMe's behaviour: a binding that does not opt in is refused and
// nothing changes.
func TestRetimeNeedsTheBindingOptIn(t *testing.T) {
	e := openRoom(t)
	before := e.gate(1)
	if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: before.ClosesAt.Add(time.Hour)}); !errors.Is(err, c.ErrRetimeNotAllowed) {
		t.Fatal(err)
	}
	if after := e.gate(1); !after.ClosesAt.Equal(before.ClosesAt) || after.Seq != before.Seq {
		t.Fatal("changed")
	}
}

func TestRetimeRefusals(t *testing.T) {
	e := openRoom(t, withRetime())
	now := e.clk.Now()
	for name, at := range map[string]time.Time{
		"now":       now,
		"past":      now.Add(-time.Minute),
		"too far":   now.Add(c.MaxRetimeAhead + time.Second),
		"zero":      {},
		"fractions": now.Add(time.Hour + time.Millisecond),
	} {
		if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: at}); !errors.Is(err, c.ErrInvalidRetime) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := retimeSubject
	other.Product = "other"
	if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: other, ClosesAt: now.Add(time.Hour)}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("unbound:", err)
	}
	// No room yet.
	e2 := newEnv(t, withRetime())
	e2.clk.Set(tStart)
	if _, err := e2.svc.Retime(e2.ctx, c.Retime{Subject: retimeSubject, ClosesAt: tStart.Add(time.Hour)}); !errors.Is(err, c.ErrNoRoom) {
		t.Fatal("no room:", err)
	}
	// A closed epoch is not reopened.
	e3 := openRoom(t, withRetime())
	g := e3.gate(1)
	e3.clk.Set(g.ClosesAt)
	if _, err := e3.svc.Retime(e3.ctx, c.Retime{Subject: retimeSubject, ClosesAt: g.ClosesAt.Add(time.Hour)}); !errors.Is(err, c.ErrRoomNotOpen) {
		t.Fatal("closed:", err)
	}
}

// A room record whose epoch has no gate is no room.
func TestRetimeWithoutGate(t *testing.T) {
	e := openRoom(t, withRetime())
	g := e.gate(1)
	if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, EpochKey(loc, 1))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: g.ClosesAt.Add(time.Hour)}); !errors.Is(err, c.ErrNoRoom) {
		t.Fatal(err)
	}
}

// Fail closed: a provider refusal or a failed read-back stores nothing.
func TestRetimeProviderFailureStoresNothing(t *testing.T) {
	e := openRoom(t, withRetime())
	before := e.gate(1)
	e.fake.Inject(http.MethodPost, "/v1/rooms/"+before.RoomName, dailyfake.Fault{Status: http.StatusBadRequest})
	if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: before.ClosesAt.Add(time.Hour)}); err == nil || !p.DefinitelyNotApplied(err) {
		t.Fatal(err)
	}
	if after := e.gate(1); !after.ClosesAt.Equal(before.ClosesAt) || after.Seq != before.Seq {
		t.Fatal("stored after a provider failure")
	}
}

// The epoch closed while the provider call ran: nothing is stored.
func TestRetimeEpochClosedMeanwhile(t *testing.T) {
	e := openRoom(t, withRetime())
	g := e.gate(1)
	e.svc.cf.transport = &hookTransport{Transport: e.svc.cf.transport, after: func() { e.clk.Set(g.ClosesAt) }}
	if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: g.ClosesAt.Add(time.Minute)}); !errors.Is(err, c.ErrRoomNotOpen) {
		t.Fatal(err)
	}
	if after := e.gate(1); !after.ClosesAt.Equal(g.ClosesAt) {
		t.Fatal("stored")
	}
}

func TestRetimeStorageFaults(t *testing.T) {
	for name, f := range map[string]func(string, string) error{
		"room read":   failNth("read", "/rooms/", 1),
		"gate read":   failNth("read", "/epochs/", 1),
		"gate reread": failNth("read", "/epochs/", 2),
		"gate write":  failNth("write", "/epochs/", 1),
		"room reread": failNth("read", "/rooms/", 3),
	} {
		t.Run(name, func(t *testing.T) {
			e := openRoom(t, withRetime())
			g := e.gate(1)
			e.db.mu.Lock()
			e.db.fault = f
			e.db.mu.Unlock()
			if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: g.ClosesAt.Add(time.Hour)}); err == nil {
				t.Fatal("no error")
			}
		})
	}
}

// hookTransport runs after once a provider room expiry was set.
type hookTransport struct {
	p.Transport
	after func()
}

func (h *hookTransport) SetRoomExpiry(ctx context.Context, name string, exp time.Time) (p.Room, error) {
	r, err := h.Transport.SetRoomExpiry(ctx, name, exp)
	h.after()
	return r, err
}

// A new epoch began while the provider call ran: its new provider room is
// not the one re-timed, so nothing is stored.
func TestRetimeEpochChangedMeanwhile(t *testing.T) {
	e := openRoom(t, withRetime())
	g := e.gate(1)
	e.svc.cf.transport = &hookTransport{Transport: e.svc.cf.transport, after: func() {
		if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			moved := g
			moved.Epoch = 2 // as if the room had rolled over
			return tx.Set(ctx, record.NewRecordWithData(EpochKey(loc, 1), &moved))
		}); err != nil {
			t.Fatal(err)
		}
	}}
	if _, err := e.svc.Retime(e.ctx, c.Retime{Subject: retimeSubject, ClosesAt: g.ClosesAt.Add(time.Minute)}); !errors.Is(err, c.ErrRoomNotOpen) {
		t.Fatal(err)
	}
}
