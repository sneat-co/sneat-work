package room4meetingus

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// TestLifecycleProperties drives random interleavings of enter, join,
// leave, tick, move, cancel and revoke (fixed seeds, the test clock) and
// checks after every step that
//
//	(a) no closed epoch holds a live credential or a provider room;
//	(b) a session nobody tried to enter makes no provider call, and once
//	    everything is swept after the close no provider room is left;
//	(c) no revealed token is valid past any decision the entry was given,
//	    nor past its epoch's close; no revoked person is admitted.
func TestLifecycleProperties(t *testing.T) {
	var st propStats
	for seed := range uint64(120) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { lifecycleRun(t, seed, &st) })
	}
	// the runs are not vacuous: every kind of transition happened
	if st.admitted < 100 || st.rollovers == 0 || st.ejected == 0 || st.closed[CloseEnded]+st.closed[CloseEmptied] == 0 ||
		st.pendingMoves == 0 || st.closed[CloseCancelled] == 0 || st.faults == 0 {
		t.Fatalf("%+v", st)
	}
}

type propStats struct {
	admitted, rollovers, ejected int
	pendingMoves, faults         int
	closed                       map[CloseReason]int
}

func lifecycleRun(t *testing.T, seed uint64, st *propStats) {
	rng := rand.New(rand.NewPCG(seed, 0x5eed))
	e := newEnv(t)
	e.clk.Set(tStart.Add(-6 * time.Minute))
	users := []string{"u1", "u2", "u3"}
	var horizon []time.Time // the ValidUntil of every decision given during the current Enter
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.ValidUntil = q.At.Add(c.MinDecisionHorizon + time.Duration(rng.IntN(240))*time.Second)
		horizon = append(horizon, d.ValidUntil)
		return d, nil
	})
	enters := seed%7 != 0 // some runs never try to enter
	revoked := map[string]bool{}
	var sessions []string
	moves, req := 0, 0
	for step := range 90 {
		e.clk.Add(time.Duration(rng.IntN(75)) * time.Second)
		switch k := rng.IntN(20); {
		case k < 7 && enters:
			uid := users[rng.IntN(len(users))]
			req++
			horizon = nil
			res := e.enter(uid, req)
			if res.Outcome != OutcomeAdmitted {
				break
			}
			st.admitted++
			if revoked[uid] {
				t.Fatalf("step %d: revoked %s admitted", step, uid)
			}
			for _, h := range horizon {
				if res.CredentialExpiresAt.After(h) {
					t.Fatalf("step %d: token past a decision horizon: %v > %v", step, res.CredentialExpiresAt, h)
				}
			}
			if res.CredentialExpiresAt.After(res.ClosesAt) {
				t.Fatalf("step %d: token past the close", step)
			}
			if rng.IntN(3) > 0 {
				if s, err := e.fake.Join(e.gate(e.currentEpoch()).RoomName, res.Credential.Reveal()); err == nil {
					sessions = append(sessions, s)
				}
			}
		case k < 10 && len(sessions) > 0:
			i := rng.IntN(len(sessions))
			_ = e.fake.Leave(sessions[i]) // already gone (ejected, deleted) is fine
			sessions = append(sessions[:i], sessions[i+1:]...)
		case k < 15:
			r, err := e.svc.Tick(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			// review M1/M2: a Tick never leaves work due in the past unless it says More
			if !r.More && !r.NextDueAt.IsZero() && !r.NextDueAt.After(e.clk.Now()) {
				t.Fatalf("step %d: NextDueAt %v not after now %v: %+v", step, r.NextDueAt, e.clk.Now(), r)
			}
		case k < 17 && moves < 4:
			moves++
			e.sched.Move(fmt.Sprintf("rev-%d-%d", seed, moves), time.Duration(rng.IntN(20)-5)*time.Minute)
			if rng.IntN(2) == 0 {
				if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
					t.Fatal(err)
				}
			}
		case k == 17 && rng.IntN(4) == 0:
			e.sched.Cancel()
		case k == 17:
			// a provider fault for the next few calls (presence, ban, delete)
			st.faults++
			e.fake.Inject("", "/rooms/", dailyfake.Fault{Status: 503}, dailyfake.Fault{Status: 503})
		case k >= 18:
			uid := users[rng.IntN(len(users))]
			revoked[uid] = true
			e.revoke(uid, c.ReasonRevokedMisconduct)
		}
		checkClosedEpochs(t, e, step)
		checkEpochs(t, e, step)
		if e.roomExists() && e.gate(e.currentEpoch()).PendingRevision != "" {
			st.pendingMoves++
		}
		if !enters && e.tr.providerCalls() != 0 {
			t.Fatalf("step %d: provider calls for a session nobody entered", step)
		}
	}
	// after the close (whatever the schedule became), sweeping until nothing
	// is due leaves no provider room
	e.clk.Set(tStart.Add(6 * time.Hour))
	for i := 0; ; i++ {
		r, err := e.svc.Tick(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if r.NextDueAt.IsZero() {
			break
		}
		if i > 50 {
			t.Fatalf("the queue never drains: %+v", r)
		}
		e.clk.Set(r.NextDueAt.Add(time.Second))
	}
	checkClosedEpochs(t, e, -1)
	if st.closed == nil {
		st.closed = map[CloseReason]int{}
	}
	if e.roomExists() {
		st.rollovers += e.currentEpoch() - 1
		for ep := 1; ep <= e.currentEpoch(); ep++ {
			g := e.gate(ep)
			st.closed[g.CloseReason]++
			for _, ej := range g.Ejections {
				st.ejected += btoi(ej.ConfirmedAt != nil)
			}
		}
	}
	if n := e.fake.RoomCount(); n != 0 {
		t.Fatalf("%d provider rooms left after every epoch closed", n)
	}
	if e.roomExists() {
		for ep := 1; ep <= e.currentEpoch(); ep++ {
			if g := e.gate(ep); g.State != GateClosed {
				t.Fatalf("epoch %d not closed: %s", ep, g.State)
			}
		}
	}
}

// checkEpochs: at most one epoch is open (the current one), and an epoch
// nobody was admitted to has no provider room.
func checkEpochs(t *testing.T, e *env, step int) {
	t.Helper()
	if !e.roomExists() {
		return
	}
	for ep := 1; ep <= e.currentEpoch(); ep++ {
		g := e.gate(ep)
		if g.State == GateOpen && ep != e.currentEpoch() {
			t.Fatalf("step %d: epoch %d open besides the current %d", step, ep, e.currentEpoch())
		}
		if len(g.Participants) == 0 && len(g.OpenAdmissions) == 0 && g.Provider.State != ProviderNone && g.State == GateClosed {
			if _, err := e.tr.Transport.GetRoom(e.ctx, g.RoomName); !errors.Is(err, p.ErrNotFound) {
				t.Fatalf("step %d: epoch %d has a provider room but nobody was admitted", step, ep)
			}
		}
	}
}

// checkClosedEpochs: every closed epoch has no unretired credential and no
// provider room under its name.
func checkClosedEpochs(t *testing.T, e *env, step int) {
	t.Helper()
	if !e.roomExists() {
		return
	}
	for ep := 1; ep <= e.currentEpoch(); ep++ {
		g := e.gate(ep)
		if g.State != GateClosed {
			continue
		}
		for _, cr := range g.Credentials {
			if cr.RetiredAt == nil {
				t.Fatalf("step %d: live credential in closed epoch %d", step, ep)
			}
		}
		if _, err := e.tr.Transport.GetRoom(e.ctx, g.RoomName); !errors.Is(err, p.ErrNotFound) {
			t.Fatalf("step %d: closed epoch %d still has its provider room (%v)", step, ep, err)
		}
	}
}
