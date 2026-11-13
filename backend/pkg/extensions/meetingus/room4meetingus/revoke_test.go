package room4meetingus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func revocationOf(uid string, r c.Reason) c.Revocation {
	return c.Revocation{Product: product, SpaceID: space, MeetingID: meetingID, UserID: uid, Reason: r}
}

func (e *env) revoke(uid string, r c.Reason) {
	e.t.Helper()
	if err := e.svc.Revoke(e.ctx, revocationOf(uid, r)); err != nil {
		e.t.Fatal(err)
	}
}

// present counts the room's connected sessions, read past the counting transport.
func (e *env) present(room string) int {
	e.t.Helper()
	pp, err := e.tr.Transport.Presence(e.ctx, room)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(pp)
}

func (e *env) ejection(uid string) EjectionEntry {
	e.t.Helper()
	g := e.gate(e.currentEpoch())
	i := g.ejectionOf(uid)
	if i < 0 {
		e.t.Fatal("no ejection for", uid)
	}
	return g.Ejections[i]
}

// Revoked before the session: refused at the opening with the revocation's
// reason on every path, nothing allocated, no provider call for them.
func TestRevokeBeforeTheSession(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart.Add(-time.Hour))
	e.revoke("u1", c.ReasonRevokedMisconduct)
	e.revoke("u2", "") // the room does not say why: not_found, as for a non-member
	if e.roomExists() || e.tr.providerCalls() != 0 {
		t.Fatal("a revocation before the session allocated something")
	}
	e.clk.Set(tStart)
	res := e.enter("u1", 1)
	if res.Reason != c.ReasonRevokedMisconduct || res.Class != c.ClassPolicy || e.roomExists() {
		t.Fatalf("%+v", res)
	}
	if a := e.attempt("u1", 1); a.State != AttemptRefusedPolicy || !a.ReviewExcluded {
		t.Fatalf("%+v", a)
	}
	if s := e.state("u1"); s.Reason != c.ReasonRevokedMisconduct || s.Open || s.Lifecycle != "" {
		t.Fatalf("%+v", s)
	}
	if res := e.enter("u2", 2); res.Reason != c.ReasonNotFound {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u2"); s != notFound() {
		t.Fatalf("%+v", s)
	}
	if e.tr.providerCalls() != 0 {
		t.Fatal("provider calls")
	}
	// others enter as usual
	e.mustAdmit("u3", 3)
}

// pg-room-departed-during-session: M (u1) departed the group at 19:10 but
// keeps the session (the product keeps allowing them until the end); X (u2)
// is revoked for misconduct at 19:06: disconnected through the provider and
// refused. At 19:21 the product refuses M (ended): the room refuses too.
func TestRoomDepartedDuringSession(t *testing.T) {
	e, sess, _ := twoConnected(t)
	room := e.gate(1).RoomName
	e.clk.Set(tStart.Add(6 * time.Minute))
	fresh := e.mustAdmit("u2", 9) // X holds an unexpired token on the second slot
	e.revoke("u2", c.ReasonRevokedMisconduct)
	if e.tr.bans.Load() != 1 || e.present(room) != 1 {
		t.Fatal("X not banned and disconnected", e.tr.bans.Load(), e.present(room))
	}
	ej := e.ejection("u2")
	if ej.BannedAt == nil || ej.ConfirmedAt != nil || ej.Reason != c.ReasonRevokedMisconduct || ej.Attempts != 1 {
		t.Fatalf("%+v", ej)
	}
	if res := e.enter("u2", 3); res.Reason != c.ReasonRevokedMisconduct {
		t.Fatalf("%+v", res)
	}
	if _, err := e.fake.Join(room, fresh.Credential.Reveal()); !errors.Is(err, dailyfake.ErrBanned) {
		t.Fatal("the old token rejoined", err)
	}
	// a readback after the ban confirms it; X's credentials retire
	e.clk.Add(DefaultReadbackInterval)
	if r := e.tick(); r.Ejected != 1 {
		t.Fatalf("%+v", r)
	}
	if ej := e.ejection("u2"); ej.ConfirmedAt == nil {
		t.Fatalf("%+v", ej)
	}
	if cr, ok := e.logged("u2", 9); !ok || cr.RetiredBy != retiredRevoked {
		t.Fatal(cr, ok)
	}
	if g := e.gate(1); eventTypes(g) != "opened:,revoked:revoked_misconduct" {
		t.Fatal(eventTypes(g))
	}
	// M is never disconnected and gets a token at 19:12
	e.clk.Set(tStart.Add(12 * time.Minute))
	e.leave(sess[0])
	e.join(e.mustAdmit("u1", 4))
	// at 19:21 the product refuses M (the scheduled end passed)
	e.clk.Set(tStart.Add(21 * time.Minute))
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		if q.UserID == "u1" {
			return c.EntryDecision{Reason: c.ReasonEnded}, nil
		}
		return allow(q.UserID, q.At), nil
	})
	if res := e.enter("u1", 5); res.Reason != c.ReasonEnded {
		t.Fatalf("%+v", res)
	}
	// a second revocation keeps the first
	e.revoke("u2", c.ReasonSuspendedForFunding)
	var rv RevocationRecord
	if !e.get(RevocationKey(loc, "u2"), &rv) || rv.Reason != c.ReasonRevokedMisconduct || !rv.RevokedAt.Equal(tStart.Add(6*time.Minute)) {
		t.Fatal(rv)
	}
}

// A ban that fails is retried with backoff by Tick until it succeeds.
func TestRevokeBanFailuresAreRetried(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(6 * time.Minute))
	e.tr.banErr.Store(p.NewError(p.KindUnknownOutcome, "ban", 503))
	e.revoke("u2", c.ReasonRevokedMisconduct)
	ej := e.ejection("u2")
	if ej.BannedAt != nil || ej.Attempts != 1 || !ej.NextAt.Equal(e.clk.Now().Add(5*time.Second)) {
		t.Fatalf("%+v", ej)
	}
	if r := e.tick(); r.Swept != 0 { // not due yet
		t.Fatalf("%+v", r)
	}
	e.clk.Set(ej.NextAt)
	if r := e.tick(); r.Failures != 1 || e.ejection("u2").Attempts != 2 {
		t.Fatalf("%+v %+v", r, e.ejection("u2"))
	}
	clearErr(&e.tr.banErr)
	e.clk.Set(e.ejection("u2").NextAt)
	e.tick()
	if ej := e.ejection("u2"); ej.BannedAt == nil {
		t.Fatalf("%+v", ej)
	}
	e.clk.Add(DefaultReadbackInterval)
	e.tick()
	if ej := e.ejection("u2"); ej.ConfirmedAt == nil {
		t.Fatalf("%+v", ej)
	}
	// a malformed stored alias is a failed ban, never a crash
	e2, _, _ := twoConnected(t)
	e2.editGate(func(g *GateRecord) { g.Participants[1].Alias = "bad alias" })
	e2.revoke("u2", "")
	if ej := e2.ejection("u2"); ej.Attempts != 1 || ej.BannedAt != nil || ej.Reason != c.ReasonNotFound {
		t.Fatalf("%+v", ej)
	}
}

// A provider that reports a ban it did not apply: the readback after it
// still shows the person, so the room bans again after a backoff.
func TestRevokeStillConnectedIsBannedAgain(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(6 * time.Minute))
	e.tr.banNoop.Store(true)
	e.revoke("u2", c.ReasonRevokedMisconduct)
	e.clk.Add(DefaultReadbackInterval)
	e.tick()
	ej := e.ejection("u2")
	if ej.BannedAt != nil || ej.ConfirmedAt != nil || !ej.NextAt.Equal(e.clk.Now().Add(5*time.Second)) {
		t.Fatalf("%+v", ej)
	}
	e.tr.banNoop.Store(false)
	e.clk.Set(ej.NextAt)
	e.tick()
	e.clk.Add(DefaultReadbackInterval)
	e.tick()
	if ej := e.ejection("u2"); ej.ConfirmedAt == nil || ej.Attempts != 2 {
		t.Fatalf("%+v", ej)
	}
}

// A ban the provider answers "no such room" for counts as done: nobody can
// join a room the provider does not have.
func TestRevokeRoomGoneAtProvider(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(6 * time.Minute))
	e.tr.banErr.Store(p.NewError(p.KindNotFound, "ban", 404))
	e.revoke("u2", c.ReasonRevokedMisconduct)
	if ej := e.ejection("u2"); ej.BannedAt == nil {
		t.Fatalf("%+v", ej)
	}
}

// An epoch that never got a provider room confirms a revocation without a
// provider call; a revoked person who never entered the epoch gets no
// ejection.
func TestRevokeWithoutProviderRoom(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.editGate(func(g *GateRecord) { g.Provider = ProviderRecord{State: ProviderNone} })
	calls := e.tr.providerCalls()
	e.revoke("u1", c.ReasonRevokedMisconduct)
	e.revoke("u3", c.ReasonRevokedMisconduct) // not a participant
	g := e.gate(1)
	if len(g.Ejections) != 1 || g.Ejections[0].ConfirmedAt == nil || len(g.Credentials) != 0 || e.tr.providerCalls() != calls {
		t.Fatalf("%+v", g)
	}
	if cr, ok := e.logged("u1", 1); !ok || cr.RetiredBy != retiredRevoked {
		t.Fatal(cr)
	}
}

// A revoked participant's credentials are also retired when the room
// closes before the ejection was confirmed.
func TestRevokedThenClosed(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(6 * time.Minute))
	e.revoke("u2", c.ReasonRevokedMisconduct)
	e.sched.Cancel()
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	g := e.assertClosed(1, CloseCancelled)
	if g.Ejections[0].ConfirmedAt == nil {
		t.Fatalf("%+v", g.Ejections)
	}
}

func TestRevokeInputsAndFaults(t *testing.T) {
	e := newEnv(t)
	run := func(r c.Revocation) error {
		return facade.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return e.svc.RevokeInTx(ctx, tx, r)
		})
	}
	for name, r := range map[string]c.Revocation{
		"location": {UserID: "u1"},
		"unbound":  {Product: "other", SpaceID: space, MeetingID: meetingID, UserID: "u1"},
		"user":     revocationOf("bad user", ""),
		"timing":   revocationOf("u1", c.ReasonEnded),
		"room":     revocationOf("u1", c.ReasonTooManyDevices),
	} {
		if err := run(r); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(name, err)
		}
		if err := e.svc.Revoke(e.ctx, r); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(name, err)
		}
	}
	e.db.fault = failNth("read", "/revocations/u1$", 1)
	if err := run(revocationOf("u1", "")); err == nil {
		t.Fatal("read fault")
	}
	e.db.fault = nil
	// the sweep after a revocation fails: the revocation stands, Tick retries
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.db.fault = failNth("read", "/roomSweeps/", 1)
	e.revoke("u1", c.ReasonRevokedMisconduct)
	e.db.fault = nil
	if !e.has(RevocationKey(loc, "u1")) {
		t.Fatal("revocation lost")
	}
	e.tick()
	if g := e.gate(1); g.ejectionOf("u1") < 0 {
		t.Fatal("not ejected by Tick")
	}
	// the sweep cannot read the participants' revocations: an error, nothing changed
	e.db.fault = failNth("read", "/revocations/u", 1)
	e.editGate(func(g *GateRecord) { g.Ejections = nil })
	if _, err := e.svc.SweepRoom(e.ctx, loc); err == nil {
		t.Fatal("revocations read")
	}
	e.db.fault = nil
	// entry and State read the revocation: their faults are service refusals
	for _, hook := range []string{"tx1", "tx2", "state"} {
		e2 := newEnv(t)
		e2.clk.Set(tStart)
		switch hook {
		case "tx1":
			e2.db.fault = failNth("read", "/revocations/u1$", 1)
		case "tx2":
			e2.svc.hooks.afterTx1 = func() { e2.db.fault = failNth("read", "/revocations/u1$", 1) }
		default:
			e2.db.fault = failNth("read", "/revocations/u1$", 1)
			if s := e2.state("u1"); s.Class != c.ClassService {
				t.Fatalf("%+v", s)
			}
			continue
		}
		if res := e2.enter("u1", 1); res.Class != c.ClassService || res.Credential.Reveal() != "" {
			t.Fatalf("%s: %+v", hook, res)
		}
	}
	// a stored reason no product may give answers not_found
	if revokedReason("tampered") != c.ReasonNotFound || revokedReason(c.ReasonEnded) != c.ReasonNotFound {
		t.Fatal("tampered")
	}
	var g GateRecord
	if bans, confirming := g.ejectionsDue(tStart); bans != nil || confirming {
		t.Fatal("nothing due")
	}
	_ = time.Second
}
