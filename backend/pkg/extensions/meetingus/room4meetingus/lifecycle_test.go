package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ---- helpers ----------------------------------------------------------------

func (e *env) tick() TickResult {
	e.t.Helper()
	r, err := e.svc.Tick(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// join connects the admitted request's credential to the fake provider room.
func (e *env) join(res EnterResult) string {
	e.t.Helper()
	s, err := e.fake.Join(e.gate(e.currentEpoch()).RoomName, res.Credential.Reveal())
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) leave(session string) {
	e.t.Helper()
	if err := e.fake.Leave(session); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) currentEpoch() int {
	var r RoomRecord
	if !e.get(RoomKey(loc), &r) {
		e.t.Fatal("no room")
	}
	return r.CurrentEpoch
}

func (e *env) sweepQueued(epoch int) (SweepRecord, bool) {
	var r SweepRecord
	ok := e.get(SweepKey(loc, epoch), &r)
	return r, ok
}

func eventTypes(g GateRecord) string {
	var ts []string
	for _, ev := range g.Events {
		ts = append(ts, ev.Type+":"+ev.Reason)
	}
	return strings.Join(ts, ",")
}

// assertClosed checks a closed epoch: the reason, every credential retired
// (none left on the gate), no work queued, the events in order.
func (e *env) assertClosed(epoch int, reason CloseReason) GateRecord {
	e.t.Helper()
	g := e.gate(epoch)
	if g.State != GateClosed || g.CloseReason != reason || g.ClosedAt == nil || g.ClosingAt == nil || len(g.Credentials) != 0 {
		e.t.Fatalf("not closed (%s): %+v", reason, g)
	}
	if want := "opened:,closing:" + string(reason) + ",closed:" + string(reason); !strings.HasSuffix(eventTypes(g), "closing:"+string(reason)+",closed:"+string(reason)) ||
		!strings.HasPrefix(eventTypes(g), "opened:") {
		e.t.Fatalf("events %s, want %s", eventTypes(g), want)
	}
	if _, queued := e.sweepQueued(epoch); queued {
		e.t.Fatal("a closed epoch stays queued")
	}
	return g
}

// two admitted, connected members at the start.
func twoConnected(t *testing.T, opts ...Option) (*env, [2]string, [2]EnterResult) {
	e := newEnv(t, opts...)
	e.clk.Set(tStart)
	a, b := e.mustAdmit("u1", 1), e.mustAdmit("u2", 2)
	return e, [2]string{e.join(a), e.join(b)}, [2]EnterResult{a, b}
}

// ---- ACs ----------------------------------------------------------------------

// pg-empty-session-no-room: a session nobody tries to enter allocates no
// provider room, and the join page says it ended.
func TestEmptySessionNoRoom(t *testing.T) {
	e := newEnv(t)
	for _, at := range []time.Duration{-10 * time.Minute, 0, 20 * time.Minute, 30 * time.Minute, 2 * time.Hour} {
		e.clk.Set(tStart.Add(at))
		if r := e.tick(); r.Swept != 0 || !r.NextDueAt.IsZero() {
			t.Fatalf("%v: %+v", at, r)
		}
		if out, err := e.svc.SweepRoom(e.ctx, loc); err != nil || out.Epoch != 0 {
			t.Fatal(out, err)
		}
	}
	if e.tr.providerCalls() != 0 || e.http.creates.Load() != 0 || e.roomExists() {
		t.Fatal("an empty session touched the provider or stored a room")
	}
	e.clk.Set(tStart.Add(20 * time.Minute))
	if s := e.state("u1"); s.Lifecycle != LifecycleClosed || s.Reason != c.ReasonEnded || s.Open {
		t.Fatalf("%+v", s)
	}
	if res := e.enter("u1", 1); res.Reason != c.ReasonEnded || e.roomExists() {
		t.Fatalf("%+v", res)
	}
	e.clk.Set(tStart.Add(time.Hour))
	if s := e.state("u1"); s.Lifecycle != LifecycleClosed || s.Reason != c.ReasonEnded {
		t.Fatalf("%+v", s)
	}
	if e.tr.providerCalls() != 0 {
		t.Fatal("provider calls")
	}
}

// pg-extension-ten-minutes: two members stay connected after the end; the
// room closes at end + 10 for both.
func TestExtensionTenMinutes(t *testing.T) {
	e, _, _ := twoConnected(t)
	for _, at := range []time.Duration{20 * time.Minute, 25 * time.Minute, 29*time.Minute + 59*time.Second} {
		e.clk.Set(tStart.Add(at))
		if r := e.tick(); r.Swept != 1 || r.Transitions != 0 || e.gate(1).State != GateOpen {
			t.Fatalf("%v: %+v", at, r)
		}
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleOpen || !s.Open || s.EndsAt != tStart.Add(20*time.Minute) {
		t.Fatalf("%+v", s)
	}
	e.clk.Set(tStart.Add(30 * time.Minute))
	if r := e.tick(); r.Closed != 1 || r.Transitions != 2 || !r.NextDueAt.IsZero() {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseEnded)
	for _, n := range []int{1, 2} {
		if cr, ok := e.logged(fmt.Sprint("u", n), n); !ok || (cr.RetiredBy != retiredRoomClosed && cr.RetiredBy != retiredReadback) {
			t.Fatal(cr, ok)
		}
	}
	if e.fake.RoomCount() != 0 {
		t.Fatal("provider room left")
	}
	if res := e.enter("u1", 3); res.Reason != c.ReasonEnded {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleClosed || s.Reason != c.ReasonEnded {
		t.Fatalf("%+v", s)
	}
}

// pg-extension-all-leave: both leave during the extension; two empty
// readbacks close the room at once and nobody re-enters.
func TestExtensionAllLeave(t *testing.T) {
	e, sess, _ := twoConnected(t)
	e.clk.Set(tStart.Add(24 * time.Minute))
	e.leave(sess[0])
	e.leave(sess[1])
	e.tick()
	if g := e.gate(1); g.State != GateOpen || g.EmptySince != nil {
		t.Fatalf("presence still lists them (it lags departures): %+v", g)
	}
	e.clk.Add(PresenceDepartureLag)
	e.tick()
	if g := e.gate(1); g.State != GateOpen || g.EmptySince == nil {
		t.Fatalf("%+v", g)
	}
	e.clk.Add(DefaultConfirmInterval)
	if r := e.tick(); r.Closed != 1 {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseEmptied)
	if e.fake.RoomCount() != 0 || e.tr.closes.Load() != 1 || e.tr.gets.Load() != 1 {
		t.Fatal("room not deleted and read back", e.fake.RoomCount(), e.tr.closes.Load(), e.tr.gets.Load())
	}
	e.clk.Set(tStart.Add(26 * time.Minute))
	if res := e.enter("u1", 3); res.Outcome != OutcomeRefused || res.Reason != c.ReasonEnded {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleClosed {
		t.Fatalf("%+v", s)
	}
}

// pg-extension-rejoin-deadline: A leaves at 19:23 and reconnects at 19:26
// while B remains; the room closes at 19:30 for both. Nobody else enters
// during the extension, and nobody reconnects to an empty room.
func TestExtensionRejoinDeadline(t *testing.T) {
	e, sess, _ := twoConnected(t)
	e.clk.Set(tStart.Add(23 * time.Minute))
	e.leave(sess[0])
	e.tick()
	e.clk.Set(tStart.Add(26 * time.Minute))
	if res := e.enter("u3", 3); res.Reason != c.ReasonEnded { // never entered: no reconnect
		t.Fatalf("%+v", res)
	}
	res := e.mustAdmit("u1", 4)
	if res.CredentialExpiresAt.After(tStart.Add(30*time.Minute)) || res.ClosesAt != tStart.Add(30*time.Minute) {
		t.Fatalf("%+v", res)
	}
	e.join(res)
	e.clk.Set(tStart.Add(30 * time.Minute))
	e.tick()
	e.assertClosed(1, CloseEnded)
}

// Presence lags departures (~30 s, Daily 2026-11-13): right after the last
// other person left, a reconnect is still admitted (accepted, README); once
// the listing ages out the room is empty and a reconnect is ended.
func TestNoReconnectToAnEmptyRoom(t *testing.T) {
	e, sess, _ := twoConnected(t)
	e.clk.Set(tStart.Add(23 * time.Minute))
	e.leave(sess[0])
	e.leave(sess[1])
	if res := e.enter("u1", 2); res.Outcome != OutcomeAdmitted {
		t.Fatalf("within the presence lag: %+v", res)
	}
	tokens := e.tr.tokens.Load()
	e.clk.Add(PresenceDepartureLag)
	res := e.enter("u1", 3)
	if res.Reason != c.ReasonEnded || e.tr.tokens.Load() != tokens {
		t.Fatalf("%+v", res)
	}
	if a := e.admission("u1", 3); a.State != AdmissionRevoked {
		t.Fatal(a)
	}
}

// The extension's reconnect needs the snapshot: a failed readback is
// presence_unavailable, a throttled one checking_devices.
func TestReconnectReadbackFailures(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(23 * time.Minute))
	e.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
	if res := e.enter("u1", 3); res.Reason != c.ReasonPresenceUnavailable {
		t.Fatalf("%+v", res)
	}
	clearErr(&e.tr.presenceErr)
	// the failed readback is not repeated within the interval
	if res := e.enter("u1", 4); res.Reason != c.ReasonCheckingDevices || res.RetryAfter < time.Second {
		t.Fatalf("%+v", res)
	}
}

// Last departure before the end: the room stays re-enterable until the end.
func TestLastDepartureBeforeEnd(t *testing.T) {
	e, sess, _ := twoConnected(t)
	e.clk.Set(tStart.Add(10 * time.Minute))
	e.leave(sess[0])
	e.leave(sess[1])
	e.tick()
	e.clk.Add(DefaultConfirmInterval)
	e.tick()
	if g := e.gate(1); g.State != GateOpen || g.EmptySince != nil {
		t.Fatalf("%+v", g)
	}
	e.clk.Set(tStart.Add(15 * time.Minute))
	e.join(e.mustAdmit("u1", 3))
	// u3 never entered: before the end anyone allowed enters
	e.mustAdmit("u3", 4)
}

// A lost leave callback is healed by the sweep's readbacks: the marker the
// join left goes, the credential retires, and during the extension the room
// closes as empty.
func TestLostLeaveHealedBySweep(t *testing.T) {
	f := newConnFixture(t) // u1 admitted at T-5
	e := f.e
	s := e.join(f.res)
	f.e.mustApply(f.join(s, 1, e.clk.Now()))
	if g := e.gate(1); len(g.Connections) != 1 {
		t.Fatal(g.Connections)
	}
	e.leave(s) // the leave event is lost: only readbacks can tell
	e.clk.Add(reuseAfter + time.Second)
	e.tick()
	e.clk.Add(DefaultConfirmInterval)
	if r := e.tick(); r.Retired != 1 {
		t.Fatalf("%+v", r)
	}
	if g := e.gate(1); len(g.Connections) != 0 || len(g.Credentials) != 0 || g.State != GateOpen {
		t.Fatalf("%+v", g)
	}
	if cr, ok := e.logged("u1", 1); !ok || cr.RetiredBy != retiredReadback {
		t.Fatal(cr)
	}
}

func TestLostLeaveDuringExtensionClosesEmpty(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	s := e.join(f.res)
	f.e.mustApply(f.join(s, 1, e.clk.Now()))
	e.leave(s)
	e.clk.Set(tStart.Add(21 * time.Minute)) // the marker still says connected
	e.tick()
	e.clk.Add(DefaultConfirmInterval)
	e.tick()
	e.assertClosed(1, CloseEmptied)
}

// An entry still under way (an open admission, a fresh token) keeps an
// empty-looking room open.
func TestEmptinessWaitsForEntriesUnderWay(t *testing.T) {
	e, sess, _ := twoConnected(t)
	e.clk.Set(tStart.Add(22 * time.Minute))
	e.leave(sess[1])
	res := e.mustAdmit("u2", 3) // a reconnect (u1 still there) that never joins
	e.leave(sess[0])
	e.clk.Add(DefaultReadbackInterval) // past the reconnect's cached snapshot
	if _, err := e.svc.SweepRoom(e.ctx, loc); err != nil {
		t.Fatal(err)
	}
	if g := e.gate(1); g.EmptySince != nil {
		t.Fatal("a fresh token's holder may still join")
	}
	e.clk.Set(res.CredentialExpiresAt.Add(p.TokenSkew + DefaultPresenceFreshness))
	e.tick()
	e.clk.Add(DefaultConfirmInterval)
	e.tick()
	e.assertClosed(1, CloseEmptied)
	// a run of empty readbacks is reset by one that shows someone
	g := GateRecord{State: GateOpen, EndsAt: tStart}
	at := tStart.Add(time.Minute)
	g.EmptySince = &at
	if !e.svc.applyEmptiness(&g, presenceSnapshot{At: at.Add(time.Second), Present: []p.PresentParticipant{{UserID: "x"}}}) || g.EmptySince != nil {
		t.Fatal("reset")
	}
	if e.svc.applyEmptiness(&g, presenceSnapshot{At: tStart.Add(-time.Second)}) || e.svc.applyEmptiness(&g, presenceSnapshot{At: at, Present: []p.PresentParticipant{{}}}) {
		t.Fatal("no change expected")
	}
}

// ---- closing: provider cleanup ---------------------------------------------------

// lazyClose: the epoch's own deadline is earlier than the schedule's (the
// extension minutes were raised after the room was created); an entry finds
// it due, closes the epoch and refuses.
func TestEntryClosesAnEpochPastItsDeadline(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.editGate(func(g *GateRecord) { g.ClosesAt = tStart.Add(25 * time.Minute) })
	e.clk.Set(tStart.Add(26 * time.Minute))
	if res := e.enter("u1", 3); res.Reason != c.ReasonEnded {
		t.Fatalf("%+v", res)
	}
	g := e.gate(1)
	if g.State != GateClosing || g.CloseReason != CloseEnded {
		t.Fatalf("%+v", g)
	}
	if sr, ok := e.sweepQueued(1); !ok || !sr.DueAt.Equal(e.clk.Now()) {
		t.Fatal(sr, ok)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleClosing || s.Open || s.Reason != c.ReasonEnded {
		t.Fatalf("%+v", s)
	}
	// the sweep ejects both (the provider room still exists) and deletes it
	if r := e.tick(); r.Closed != 1 {
		t.Fatalf("%+v", r)
	}
	g = e.assertClosed(1, CloseEnded)
	if e.tr.ejects.Load() != 1 || g.Cleanup.Ejected != 2 || g.Cleanup.Attempts != 0 || e.fake.RoomCount() != 0 {
		t.Fatal(e.tr.ejects.Load(), g.Cleanup)
	}
	// closing again and sweeping a closed epoch change nothing
	if g.beginClose(CloseMoved, e.clk.Now()) || g.finishClose(e.clk.Now()) {
		t.Fatal("transitions are idempotent")
	}
	if out, err := e.svc.SweepRoom(e.ctx, loc); err != nil || out.State != GateClosed || out.Transitions != 0 || !out.NextDue.IsZero() {
		t.Fatal(out, err)
	}
}

func TestStateShowsAClosePastTheDeadlineAsClosing(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.editGate(func(g *GateRecord) { g.ClosesAt = tStart.Add(25 * time.Minute) })
	e.clk.Set(tStart.Add(26 * time.Minute))
	if s := e.state("u1"); s.Lifecycle != LifecycleClosing || s.ClosesAt != tStart.Add(25*time.Minute) {
		t.Fatalf("%+v", s)
	}
	e.clk.Set(tStart.Add(31 * time.Minute)) // the schedule's deadline passed too, nothing swept yet
	if s := e.state("u1"); s.Lifecycle != LifecycleClosing || s.Reason != c.ReasonEnded {
		t.Fatalf("%+v", s)
	}
}

func TestCleanupFailuresAreRetried(t *testing.T) {
	unavailable := p.NewError(p.KindUnavailable, "x", 503)
	cases := map[string]struct {
		set     func(e *env)
		failure string
	}{
		"delete unknown outcome": {func(e *env) { e.tr.closeErr.Store(p.NewError(p.KindUnknownOutcome, "close_room", 503)) }, "unknown_outcome"},
		"delete unauthorised":    {func(e *env) { e.tr.closeErr.Store(p.NewError(p.KindUnauthorised, "close_room", 401)) }, "unauthorised"},
		"readback fails":         {func(e *env) { e.tr.getErr.Store(unavailable) }, "unavailable"},
		"delete not applied": {func(e *env) {
			e.fake.Inject("DELETE", "/v1/rooms/", dailyfake.Fault{Status: 200, Body: `{"deleted":true}`})
		}, "still_present"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			e.editGate(func(g *GateRecord) { g.ClosesAt = tStart.Add(25 * time.Minute) })
			e.clk.Set(tStart.Add(26 * time.Minute))
			tc.set(e)
			r := e.tick()
			g := e.gate(1)
			if r.Failures != 1 || g.State != GateClosing || g.Cleanup == nil || g.Cleanup.Attempts != 1 || g.Cleanup.LastFailure != tc.failure ||
				!g.Cleanup.NextAt.Equal(e.clk.Now().Add(5*time.Second)) || !r.NextDueAt.Equal(g.Cleanup.NextAt) || len(g.Credentials) != 2 {
				t.Fatalf("%+v %+v", r, g.Cleanup)
			}
			// not due yet: no provider call
			calls := e.tr.providerCalls()
			e.clk.Add(time.Second)
			if r := e.tick(); r.Swept != 0 || e.tr.providerCalls() != calls {
				t.Fatalf("%+v", r)
			}
			if out, _ := e.svc.SweepRoom(e.ctx, loc); out.State != GateClosing || e.tr.providerCalls() != calls {
				t.Fatal(out)
			}
			// the fault persists: the wait doubles
			e.clk.Set(g.Cleanup.NextAt)
			e.tick()
			if g := e.gate(1); g.Cleanup.Attempts != 2 && tc.failure != "still_present" || g.State == GateOpen {
				t.Fatalf("%+v", g.Cleanup)
			}
			clearErr(&e.tr.closeErr)
			clearErr(&e.tr.getErr)
			e.clk.Set(e.gate(1).Cleanup.NextAt)
			e.tick()
			if g := e.gate(1); g.State != GateClosed {
				t.Fatalf("%+v", g)
			}
			e.assertClosed(1, CloseEnded)
		})
	}
}

// Ejection and the presence readback of a closing epoch are best effort: the
// room is deleted (which disconnects everyone) either way.
func TestCleanupEjectIsBestEffort(t *testing.T) {
	for _, name := range []string{"eject fails", "presence fails"} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			e.editGate(func(g *GateRecord) { g.ClosesAt = tStart.Add(25 * time.Minute) })
			e.clk.Set(tStart.Add(26 * time.Minute))
			if name == "eject fails" {
				e.tr.ejectErr.Store(p.NewError(p.KindUnknownOutcome, "eject", 500))
			} else {
				e.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
			}
			e.tick()
			e.assertClosed(1, CloseEnded)
			if e.fake.RoomCount() != 0 {
				t.Fatal("room left")
			}
		})
	}
}

// A closing epoch whose creation claim is still held waits for the claim
// before deleting (an entrant may be creating the room right now).
func TestCleanupWaitsForACreationClaim(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	until := e.clk.Now().Add(20 * time.Second)
	e.editGate(func(g *GateRecord) {
		g.Provider.State, g.Provider.ClaimUntil = ProviderCreating, until
		g.ClosesAt = e.clk.Now()
	})
	calls := e.tr.providerCalls()
	out, err := e.svc.SweepRoom(e.ctx, loc)
	if err != nil || out.State != GateClosing || !out.NextDue.Equal(until) || e.tr.providerCalls() != calls {
		t.Fatal(out, err)
	}
	e.clk.Set(until)
	e.tick()
	e.assertClosed(1, CloseEnded)
}

// An epoch whose provider room was never claimed closes with zero provider calls.
func TestEpochWithoutProviderRoomClosesWithoutProviderCalls(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.svc.hooks.afterTx1 = func() { panic("crash after tx1") }
	func() {
		defer func() { _ = recover() }()
		e.enter("u1", 1)
	}()
	e.svc.hooks.afterTx1 = nil
	if g := e.gate(1); g.mayHaveProviderRoom() {
		t.Fatal(g.Provider)
	}
	calls := e.tr.providerCalls()
	e.clk.Set(tStart.Add(21 * time.Minute)) // the extension: an empty check without a readback
	e.tick()
	if g := e.gate(1); g.EmptySince == nil {
		t.Fatal("nobody can be in a room that was never created") // the open admission's deadline passed long ago
	}
	e.clk.Add(DefaultConfirmInterval)
	e.tick()
	e.assertClosed(1, CloseEmptied)
	if e.tr.providerCalls() != calls {
		t.Fatal("provider calls for a room that was never created")
	}
}

// Entries never reach an epoch that is not open, and never create a
// provider room for one.
func TestNoEntryIntoAClosingEpoch(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.editGate(func(g *GateRecord) { g.beginClose(CloseEnded, e.clk.Now()) })
	if res := e.enter("u2", 2); res.Reason != c.ReasonEnded || e.tr.tokens.Load() != 1 {
		t.Fatalf("%+v", res)
	}
	// closed between tx1 and the provider step: no claim, no room
	e2 := newEnv(t)
	e2.clk.Set(tStart)
	e2.svc.hooks.afterTx1 = func() { e2.editGate(func(g *GateRecord) { g.beginClose(CloseEnded, e2.clk.Now()) }) }
	if res := e2.enter("u1", 1); res.Reason != c.ReasonEnded || e2.tr.ensures.Load() != 0 {
		t.Fatalf("%+v", res)
	}
	if a := e2.admission("u1", 1); a.State != AdmissionRevoked {
		t.Fatal(a)
	}
	// closed between the provider step and tx2 / tx3
	for _, hook := range []string{"afterProvider", "afterMint"} {
		e3 := newEnv(t)
		e3.clk.Set(tStart)
		f := func() { e3.editGate(func(g *GateRecord) { g.beginClose(CloseEnded, e3.clk.Now()) }) }
		if hook == "afterProvider" {
			e3.svc.hooks.afterProvider = f
		} else {
			e3.svc.hooks.afterMint = f
		}
		if res := e3.enter("u1", 1); res.Reason != c.ReasonEnded || res.Credential.Reveal() != "" {
			t.Fatalf("%s: %+v", hook, res)
		}
	}
	// a claim transaction never claims for a closing epoch
	e4 := newEnv(t)
	e4.clk.Set(tStart)
	e4.mustAdmit("u1", 1)
	e4.editGate(func(g *GateRecord) {
		g.Provider = ProviderRecord{State: ProviderNone}
		g.beginClose(CloseEnded, e4.clk.Now())
	})
	en := &entry{s: e4.svc, loc: loc, id: AttemptID("u1", rid(9))}
	if g, claimed, err := en.claim(e4.ctx, 1); err != nil || claimed || g.Provider.State != ProviderNone {
		t.Fatal(g.Provider, claimed, err)
	}
}

// ---- concurrency ---------------------------------------------------------------

// Concurrent ticks, sweeps and entries at the deadline agree on one close.
func TestConcurrentTicksAndEntriesAtTheDeadline(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(30 * time.Minute))
	var wg sync.WaitGroup
	errs := make([]error, 6)
	results := make([]EnterResult, 6)
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch i % 3 {
			case 0:
				_, errs[i] = e.svc.Tick(e.ctx)
			case 1:
				_, errs[i] = e.svc.SweepRoom(e.ctx, loc)
			default:
				results[i], errs[i] = e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(10 + i), Role: c.RoleParticipant})
			}
		}()
	}
	wg.Wait()
	for i, err := range errs { // review minor 10: every concurrent call succeeds
		if err != nil {
			t.Fatal(i, err)
		}
		if i%3 == 2 && (results[i].Outcome != OutcomeRefused || results[i].Reason != c.ReasonEnded) {
			t.Fatalf("an entry at the deadline: %+v", results[i])
		}
	}
	e.clk.Add(time.Second)
	e.tick()
	g := e.assertClosed(1, CloseEnded)
	if n := strings.Count(eventTypes(g), "closing:"); n != 1 {
		t.Fatal(eventTypes(g))
	}
}

// ---- Tick plumbing -------------------------------------------------------------

func TestTickBatchesAndDropsOrphans(t *testing.T) {
	e := newEnv(t)
	at := e.clk.Now()
	for i := range TickBatch + 1 {
		l := Location{Product: product, SpaceID: space, MeetingID: fmt.Sprintf("orphan%d", i)}
		e.put(SweepKey(l, 1), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: l.MeetingID, Epoch: 1, DueAt: at,
			Due: dueKey(string(product), at, sweepID(l, 1))})
	}
	// a future one is not due
	later := Location{Product: product, SpaceID: space, MeetingID: "later"}
	e.put(SweepKey(later, 1), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: "later", Epoch: 1,
		DueAt: at.Add(time.Hour), Due: dueKey(string(product), at.Add(time.Hour), sweepID(later, 1))})
	r := e.tick()
	if r.Swept != TickBatch || !r.More || !r.NextDueAt.Equal(at) {
		t.Fatalf("%+v", r)
	}
	if r = e.tick(); r.Swept != 1 || r.More || !r.NextDueAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("%+v", r)
	}
	// invalid queue records are counted as failures
	bad := Location{Product: "commitius", SpaceID: "bad-space", MeetingID: "m"}
	e.put(SweepKey(bad, 1), &SweepRecord{Product: "commitius", SpaceID: "bad-space", MeetingID: "m", Epoch: 1, DueAt: at, Due: dueKey(string(product), at, "0")})
	unbound := Location{Product: "other", SpaceID: space, MeetingID: "m"}
	mismatch := Location{Product: "other", SpaceID: space, MeetingID: "mismatch"}
	e.put(SweepKey(mismatch, 1), &SweepRecord{Product: "other", SpaceID: string(space), MeetingID: "mismatch", Epoch: 1, DueAt: at, Due: dueKey(string(product), at, "1")})
	// another product's row is outside this service's due range: never
	// seen, never parked (N1); one of ours that is invalid (or whose
	// product field disagrees with its due key) is parked at once
	e.put(SweepKey(unbound, 1), &SweepRecord{Product: "other", SpaceID: string(space), MeetingID: "m", Epoch: 1, DueAt: at, Due: dueKey("other", at, "2")})
	if r = e.tick(); r.Failures != 2 || r.Parked != 2 || r.Swept != 0 || r.More {
		t.Fatalf("%+v", r)
	}
	// invalid rows are counted apart, so the ParkedSweeps alert can clear (review 3 minor 2)
	if n, err := e.svc.ParkedSweeps(e.ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := e.svc.InvalidSweeps(e.ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if r = e.tick(); r.Failures != 0 || r.Parked != 0 || !r.NextDueAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("%+v", r)
	}
	// an invalid row is never restored, automatically or by RequeueParked
	e.clk.Add(2 * ParkedRetryAfter)
	if r = e.tick(); r.Restored != 0 {
		t.Fatalf("%+v", r)
	}
	if n, err := e.svc.RequeueParked(e.ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	// review 3 minor 1: the other product's row, bound nowhere, is stale
	if n, err := e.svc.StaleSweeps(e.ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	e.put(ParkedSweepKey("retryable"), &SweepRecord{Product: string(product), LastError: "sweep_failed", Due: "y"})
	if n, err := e.svc.PurgeInvalidSweeps(e.ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, _ := e.svc.InvalidSweeps(e.ctx); n != 0 {
		t.Fatal(n)
	}
	if n, _ := e.svc.ParkedSweeps(e.ctx); n != 1 { // a retryable one is never purged
		t.Fatal(n)
	}
	e.deleteDoc(ParkedSweepKey("retryable"))
	// storage errors
	for _, f := range []func() error{
		func() error { _, err := e.svc.StaleSweeps(noDB()); return err },
		func() error { _, err := e.svc.InvalidSweeps(noDB()); return err },
		func() error { _, err := e.svc.PurgeInvalidSweeps(noDB()); return err },
	} {
		if f() == nil {
			t.Fatal("no database")
		}
	}
	base := e.db.queries
	e.db.queryErr = func(n int) error {
		if n == base+1 {
			return errors.New("query down")
		}
		return nil
	}
	if _, err := e.svc.StaleSweeps(e.ctx); err == nil {
		t.Fatal("query error")
	}
	e.db.queryErr = nil
	e.db.nextErr = errors.New("next down")
	if _, err := e.svc.StaleSweeps(e.ctx); err == nil {
		t.Fatal("reader error")
	}
	e.db.nextErr = nil
	e.put(ParkedSweepKey("bad"), &SweepRecord{Product: string(product), LastError: lastErrorInvalid, Due: "x"})
	e.db.fault = failNth("write", "roomSweepsParked", 1)
	if _, err := e.svc.PurgeInvalidSweeps(e.ctx); err == nil {
		t.Fatal("delete error")
	}
	e.db.fault = nil
}

func TestTickAndSweepErrors(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Tick(noDB()); err == nil {
		t.Fatal("no database")
	}
	for _, nth := range []int{1, 2, 3} { // the parked restore, the due rows, the next due
		base := e.db.queries
		e.db.queryErr = func(n int) error {
			if n == base+nth {
				return errors.New("query down")
			}
			return nil
		}
		if _, err := e.svc.Tick(e.ctx); err == nil {
			t.Fatal("query error", nth)
		}
	}
	e.db.queryErr = nil
	e.db.nextErr = errors.New("next down")
	if _, err := e.svc.Tick(e.ctx); err == nil {
		t.Fatal("reader error")
	}
	e.db.nextErr = nil
	if _, err := e.svc.SweepRoom(e.ctx, Location{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := e.svc.SweepRoom(e.ctx, Location{Product: "other", SpaceID: space, MeetingID: "m"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := e.svc.sweepEpoch(e.ctx, Location{Product: "other", SpaceID: space, MeetingID: "m"}, 1); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := e.svc.SweepRoom(noDB(), loc); err == nil {
		t.Fatal("no database")
	}
	// a sweep whose transaction fails is a Tick failure, retried next time
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.clk.Set(tStart.Add(30 * time.Minute))
	e.db.fault = failNth("read", "/roomSweeps/", 1)
	if r := e.tick(); r.Failures != 1 || r.Deferred != 1 || e.gate(1).State != GateOpen || !r.NextDueAt.After(e.clk.Now()) || r.More {
		t.Fatalf("%+v", r)
	}
	e.db.fault = nil
	if sr, _ := e.sweepQueued(1); sr.Attempts != 1 || !sr.DueAt.Equal(e.clk.Now().Add(5*time.Second)) || sr.LastError != "sweep_failed" {
		t.Fatalf("%+v", sr)
	}
	e.clk.Add(5 * time.Second)
	e.tick()
	e.assertClosed(1, CloseEnded)
	// later transactions of the sweep fail: each is an error, nothing half-done
	for n := 1; n <= 2; n++ {
		e2 := newEnv(t)
		e2.clk.Set(tStart)
		e2.mustAdmit("u1", 1)
		e2.clk.Set(tStart.Add(30 * time.Minute))
		e2.db.fault = failNth("read", "/roomSweeps/", n)
		if _, err := e2.svc.SweepRoom(e2.ctx, loc); err == nil {
			t.Fatal(n, "expected an error")
		}
		e2.db.fault = nil
		e2.clk.Add(time.Second) // a swept row is never due again at once
		e2.tick()
		e2.assertClosed(1, CloseEnded)
	}
}

// The open sweep's readback failures are reported, change nothing and are
// retried by the next sweep.
func TestSweepReadbackFailures(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(21 * time.Minute))
	e.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
	if r := e.tick(); r.Failures != 1 || e.gate(1).EmptySince != nil {
		t.Fatalf("%+v", r)
	}
	clearErr(&e.tr.presenceErr)
	// throttled (the failed readback is not repeated within the interval): no change
	if out, err := e.svc.SweepRoom(e.ctx, loc); err != nil || out.Failed {
		t.Fatal(out, err)
	}
	// the room is gone at the provider: nobody is in it
	e.tr.presenceErr.Store(p.NewError(p.KindNotFound, "presence", 404))
	e.clk.Add(DefaultReadbackInterval)
	if _, err := e.svc.SweepRoom(e.ctx, loc); err != nil {
		t.Fatal(err)
	}
	if g := e.gate(1); g.EmptySince == nil {
		t.Fatal("not found is empty")
	}
	clearErr(&e.tr.presenceErr)
	// applying the readback fails
	e.clk.Add(DefaultReadbackInterval)
	e.db.fault = failNth("read", "/connections/", 1)
	if out, err := e.svc.SweepRoom(e.ctx, loc); err != nil || !out.Failed {
		t.Fatal(out, err)
	}
	e.db.fault = nil
}

// ---- pure helpers ----------------------------------------------------------------

func TestLifecycleHelpers(t *testing.T) {
	if cleanupBackoff(1) != 5*time.Second || cleanupBackoff(2) != 10*time.Second || cleanupBackoff(20) != cleanupBackoffMax {
		t.Fatal("backoff")
	}
	for r, want := range map[CloseReason]c.Reason{CloseCancelled: c.ReasonCancelled, CloseMoved: c.ReasonMoved,
		CloseProviderFailed: c.ReasonProviderUnavailable, CloseEnded: c.ReasonEnded, CloseEmptied: c.ReasonEnded} {
		if g := (GateRecord{CloseReason: r}); g.closedRefusal() != want {
			t.Fatal(r)
		}
	}
	cf := &config{sweep: time.Minute, confirm: 20 * time.Second, readback: 5 * time.Second, freshness: 15 * time.Second}
	now := tStart
	g := GateRecord{State: GateOpen, EndsAt: now.Add(time.Hour), ClosesAt: now.Add(2 * time.Hour)}
	if !g.dueAt(now, cf).Equal(now.Add(time.Minute)) {
		t.Fatal("floor")
	}
	g.EndsAt = now.Add(10 * time.Second)
	if !g.dueAt(now, cf).Equal(g.EndsAt) {
		t.Fatal("ends")
	}
	g.EndsAt = now.Add(-time.Minute)
	if !g.dueAt(now, cf).Equal(now.Add(10 * time.Second)) {
		t.Fatal("extension checks")
	}
	since := now.Add(-5 * time.Second)
	g.EmptySince = &since
	if !g.dueAt(now, cf).Equal(since.Add(20 * time.Second)) {
		t.Fatal("confirm")
	}
	g.EmptySince = nil
	g.OpenAdmissions = []OpenAdmissionEntry{{Deadline: now.Add(3 * time.Second)}}
	if !g.dueAt(now, cf).Equal(now.Add(3*time.Second)) || g.enteringUntil(now, cf.freshness) != now.Add(3*time.Second) {
		t.Fatal("entering")
	}
	g.OpenAdmissions = nil
	g.Ejections = []EjectionEntry{{NextAt: now.Add(-time.Second)}}
	if !g.dueAt(now, cf).Equal(now) {
		t.Fatal("never before now")
	}
	g.Ejections = nil
	g.ClosesAt = now.Add(2 * time.Second)
	if !g.dueAt(now, cf).Equal(g.ClosesAt) {
		t.Fatal("closes")
	}
	g.State = GateClosing
	if !g.dueAt(now, cf).Equal(now) {
		t.Fatal("closing without cleanup is due now")
	}
	g.State = GateClosed
	if !g.dueAt(now, cf).IsZero() {
		t.Fatal("closed")
	}
	if !slices.Equal([]string{"not_open", "open", "closing", "closed", "cancelled", "moved"}, []string{string(LifecycleNotOpen), string(LifecycleOpen),
		string(LifecycleClosing), string(LifecycleClosed), string(LifecycleCancelled), string(LifecycleMoved)}) {
		t.Fatal("wire values")
	}
	if (&closedError{reason: c.ReasonEnded}).Error() == "" {
		t.Fatal("error text")
	}
	_ = coretypes.ExtID("")
	_ = context.Background()
}

// Sweeps before the end with nothing to retire make no provider call.
func TestEarlySweepMakesNoProviderCall(t *testing.T) {
	e := newEnv(t, WithSweepInterval(30*time.Second))
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	calls := e.tr.providerCalls()
	out, err := e.svc.SweepRoom(e.ctx, loc)
	if err != nil || out.State != GateOpen || !out.NextDue.Equal(tStart.Add(30*time.Second)) || e.tr.providerCalls() != calls {
		t.Fatal(out, err)
	}
	if _, err := New(append(validOpts(), WithSweepInterval(time.Second))...); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
}

// Two empty readbacks less than ConfirmInterval apart do not close.
func TestEmptinessNeedsTheConfirmInterval(t *testing.T) {
	e, sess, _ := twoConnected(t)
	e.clk.Set(tStart.Add(21 * time.Minute))
	e.leave(sess[0])
	e.leave(sess[1])
	e.tick()
	e.clk.Add(DefaultReadbackInterval)
	if _, err := e.svc.SweepRoom(e.ctx, loc); err != nil || e.gate(1).State != GateOpen {
		t.Fatal(err)
	}
}

// A failed provider room closes its epoch (provider_failed).
func TestFailedProviderRoomCloses(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed })
	if _, err := e.svc.SweepRoom(e.ctx, loc); err != nil {
		t.Fatal(err)
	}
	e.assertClosed(1, CloseProviderFailed)
}

// A closing epoch stored without a cleanup record gets one.
func TestClosingWithoutCleanupRecord(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.tr.closeErr.Store(p.NewError(p.KindUnavailable, "close_room", 503))
	e.editGate(func(g *GateRecord) {
		g.beginClose(CloseEnded, e.clk.Now())
		g.Cleanup = nil
	})
	_, _ = e.svc.SweepRoom(e.ctx, loc) // the delete fails: the error is the point
	if g := e.gate(1); g.Cleanup == nil || g.Cleanup.Attempts != 1 {
		t.Fatalf("%+v", g)
	}
}

// An entry whose tx2 or tx3 runs after the end (or past the epoch's own
// deadline) without the extension's reconnect check is refused.
func TestEntryCrossingTheEnd(t *testing.T) {
	for _, name := range []string{"end", "deadline"} {
		e := newEnv(t)
		e.clk.Set(tStart.Add(19*time.Minute + 50*time.Second))
		e.svc.hooks.afterProvider = func() {
			if name == "end" {
				e.clk.Add(15 * time.Second)
			} else {
				e.editGate(func(g *GateRecord) { g.ClosesAt = e.clk.Now() })
			}
		}
		if res := e.enter("u1", 1); res.Reason != c.ReasonEnded || e.tr.tokens.Load() != 0 {
			t.Fatalf("%s: %+v", name, res)
		}
	}
}

func TestLifecycleStorageFaults(t *testing.T) {
	// the lazy close of an entry cannot be written: the entry is a service refusal
	e, _, _ := twoConnected(t)
	e.editGate(func(g *GateRecord) { g.ClosesAt = tStart.Add(25 * time.Minute) })
	e.clk.Set(tStart.Add(26 * time.Minute))
	e.db.fault = failNth("write", "/epochs/1$", 1)
	if res := e.enter("u1", 3); res.Class != c.ClassService {
		t.Fatalf("%+v", res)
	}
	e.db.fault = nil
	if g := e.gate(1); g.State != GateOpen {
		t.Fatal("nothing half-written")
	}
	// the room record cannot be read
	e.db.fault = failNth("read", "~"+meetingID+"$", 1)
	if _, err := e.svc.SweepRoom(e.ctx, loc); err == nil {
		t.Fatal("room read")
	}
	// the open epoch's second transaction (after the readback) fails
	e2, _, _ := twoConnected(t)
	e2.clk.Set(tStart.Add(21 * time.Minute))
	e2.db.fault = failNth("read", "/roomSweeps/", 2)
	if _, err := e2.svc.SweepRoom(e2.ctx, loc); err == nil {
		t.Fatal("second advance")
	}
	// the closing epoch's final write fails: it stays closing and is retried
	e.db.fault = nil
	e.enter("u1", 4) // closes lazily
	e.db.fault = failNth("write", "/epochs/1$", 1)
	if _, err := e.svc.SweepRoom(e.ctx, loc); err == nil {
		t.Fatal("final write")
	}
	e.db.fault = nil
	if g := e.gate(1); g.State != GateClosing {
		t.Fatal(g.State)
	}
	e.clk.Add(time.Second)
	e.tick()
	e.assertClosed(1, CloseEnded)
	// an epoch whose gate and queue record are both gone is nothing to sweep
	e.deleteDoc(EpochKey(loc, 1))
	if out, err := e.svc.SweepRoom(e.ctx, loc); err != nil || out.State != "" {
		t.Fatal(out, err)
	}
}

func TestEnteringHelpers(t *testing.T) {
	g := GateRecord{OpenAdmissions: []OpenAdmissionEntry{{Deadline: tStart.Add(time.Second)}}}
	if !g.entering(tStart, time.Second) || g.entering(tStart.Add(time.Second), time.Second) {
		t.Fatal("open admission")
	}
	cf := &config{sweep: time.Minute, confirm: 20 * time.Second, readback: 5 * time.Second}
	g = GateRecord{State: GateOpen, EndsAt: tStart.Add(time.Hour), ClosesAt: tStart.Add(2 * time.Hour), LiveSuperseded: []string{"a"}}
	if !g.dueAt(tStart, cf).Equal(tStart.Add(20 * time.Second)) {
		t.Fatal("an unresolved contradiction needs readbacks")
	}
	g.LiveSuperseded = nil
	g.Credentials = []CredentialEntry{{PlannedExpiry: tStart.Add(-time.Hour)}, {PlannedExpiry: tStart.Add(10 * time.Second)}}
	if !g.dueAt(tStart, cf).Equal(tStart.Add(10 * time.Second)) {
		t.Fatal("retirement")
	}
}

func TestFinishCloseConfirmsEjections(t *testing.T) {
	done := tStart.Add(-time.Minute)
	g := GateRecord{State: GateClosing, Ejections: []EjectionEntry{{UserID: "a"}, {UserID: "b", ConfirmedAt: &done}}}
	if !g.finishClose(tStart) || !g.Ejections[0].ConfirmedAt.Equal(tStart) || !g.Ejections[1].ConfirmedAt.Equal(done) {
		t.Fatalf("%+v", g.Ejections)
	}
}

// The status lifecycle of every verdict (pure: State never writes).
func TestLifecycleOf(t *testing.T) {
	sched := c.Schedule{OccurrenceRevision: "rev2"}
	moved := &GateRecord{OccurrenceRevision: "rev1", State: GateOpen}
	cases := []struct {
		v     verdict
		gate  *GateRecord
		known bool
		want  Lifecycle
	}{
		{verdict{reason: c.ReasonCancelled, sched: sched}, moved, true, LifecycleCancelled},
		{verdict{reason: c.ReasonOpensLater, sched: sched}, moved, true, LifecycleMoved},
		{verdict{reason: c.ReasonOpensLater}, nil, false, LifecycleNotOpen},
		{verdict{sched: sched}, moved, true, LifecycleOpen},
		{verdict{sched: sched, extension: true}, moved, true, LifecycleClosed},
		{verdict{reason: c.ReasonEnded}, nil, false, LifecycleClosed},
		{verdict{extension: true}, &GateRecord{State: GateOpen}, false, LifecycleClosed},
		{verdict{}, nil, false, LifecycleOpen},
		{verdict{}, &GateRecord{State: GateClosing, CloseReason: CloseCancelled}, true, LifecycleCancelled},
		{verdict{}, &GateRecord{State: GateClosed, CloseReason: CloseEnded}, true, LifecycleClosed},
		{verdict{}, &GateRecord{State: GateClosing, CloseReason: CloseEnded}, true, LifecycleClosing},
		{verdict{reason: c.ReasonEnded}, &GateRecord{State: GateOpen, ClosesAt: tStart.Add(time.Hour)}, true, LifecycleClosing},
		{verdict{}, &GateRecord{State: GateOpen, ClosesAt: tStart}, true, LifecycleClosing},
		{verdict{}, &GateRecord{State: GateOpen, ClosesAt: tStart.Add(time.Hour)}, true, LifecycleOpen},
	}
	for i, tc := range cases {
		if got := lifecycleOf(tc.v, tc.gate, tStart, tc.known); got != tc.want {
			t.Errorf("%d: %s, want %s", i, got, tc.want)
		}
	}
}

// Review 2 minor 1: B leaves at 19:24:00 and its leave event has arrived;
// A reconnects at 19:24:20 while presence still lists B: B is not "another
// participant", so the reconnect is ended. Without the leave fact the
// listing is trusted (README ruling); an open connection marker counts.
func TestExtensionReconnectAfterTheOtherLeft(t *testing.T) {
	for _, tc := range []struct {
		name  string
		facts func(e *env, alias, sid string)
		want  c.Reason
	}{
		{"leave delivered", func(e *env, alias, sid string) {
			at, left := tStart.Add(time.Minute), tStart.Add(24*time.Minute)
			e.put(ConnectionsKey(loc, 1, alias), &ConnectionsRecord{Epoch: 1, Alias: alias,
				Sessions: []SessionFact{{SessionID: sid, Slot: 1, JoinAt: &at, LeaveAt: &left, Joins: 1, Leaves: 1}}})
		}, c.ReasonEnded},
		{"no facts", func(*env, string, string) {}, ""},
		{"open marker", func(e *env, alias, sid string) {
			e.editGate(func(g *GateRecord) {
				g.Connections = []ConnectionEntry{{SessionID: sid, Alias: alias, Slot: 1, JoinedAt: tStart}}
			})
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, sess, _ := twoConnected(t)
			e.clk.Set(tStart.Add(23 * time.Minute))
			e.leave(sess[0])
			e.clk.Set(tStart.Add(24 * time.Minute))
			e.leave(sess[1])
			var alias string
			for _, pe := range e.gate(1).Participants {
				if pe.UserID == "u2" {
					alias = pe.Alias
				}
			}
			tc.facts(e, alias, sess[1])
			e.clk.Set(tStart.Add(24*time.Minute + 20*time.Second))
			r := e.enter("u1", 3)
			if r.Reason != tc.want {
				t.Fatalf("%+v", r)
			}
		})
	}
	// a storage failure reading the facts: a service refusal, nothing admitted
	e, sess, _ := twoConnected(t)
	e.clk.Set(tStart.Add(23 * time.Minute))
	e.leave(sess[0])
	e.db.fault = failNth("read", "/connections/", 1)
	if r := e.enter("u1", 3); r.Outcome != OutcomeRefused || r.Class != c.ClassService {
		t.Fatalf("%+v", r)
	}
	e.db.fault = nil
}

// A presence listing longer than one Eject call takes (a full show room with
// churn: up to 8 x 30 entries) is ejected in batches of p.MaxEjectIDs.
func TestCleanupEjectsInBatches(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.editGate(func(g *GateRecord) { g.ClosesAt = tStart.Add(25 * time.Minute) })
	e.clk.Set(tStart.Add(26 * time.Minute))
	if res := e.enter("u1", 3); res.Reason != c.ReasonEnded {
		t.Fatalf("%+v", res)
	}
	listed := make([]p.PresentParticipant, p.MaxEjectIDs+50)
	for i := range listed {
		listed[i] = p.PresentParticipant{SessionID: fmt.Sprintf("listed-%d", i)}
	}
	e.tr.presenceOverride = func() []p.PresentParticipant { return listed }
	if r := e.tick(); r.Closed != 1 {
		t.Fatalf("%+v", r)
	}
	if !slices.Equal(e.tr.ejectSizes, []int{p.MaxEjectIDs, 50}) {
		t.Fatal(e.tr.ejectSizes)
	}
}
