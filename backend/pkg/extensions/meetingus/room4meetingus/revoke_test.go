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

// untilConfirmed ticks at each due time (at most 3 min of room clock) until
// uid's ejection is confirmed.
func (e *env) untilConfirmed(uid string) EjectionEntry {
	e.t.Helper()
	deadline := e.clk.Now().Add(3 * time.Minute)
	for e.ejection(uid).ConfirmedAt == nil {
		r := e.tick()
		if r.NextDueAt.IsZero() || r.NextDueAt.After(deadline) {
			e.t.Fatalf("not confirmed: %+v %+v", r, e.ejection(uid))
		}
		if e.ejection(uid).ConfirmedAt == nil {
			e.clk.Set(r.NextDueAt)
		}
	}
	return e.ejection(uid)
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

// pg-room-departed-during-session: M (u1) departs the group at 19:10. A
// departure is not a revocation (D-310): the product's entry authority
// answers M's NEW entries, and M is never banned or ejected: still
// connected until they leave. X (u2) is removed by an admin for misconduct
// at 19:06: banned, disconnected and refused.
func TestRoomDepartedDuringSession(t *testing.T) {
	e, sess, _ := twoConnected(t)
	room := e.gate(1).RoomName
	e.clk.Set(tStart.Add(6 * time.Minute))
	fresh := e.mustAdmit("u2", 9) // X holds an unexpired token on the second slot
	e.revoke("u2", c.ReasonRevokedMisconduct)
	if e.tr.bans.Load() != 1 || e.fake.Live(room) != 1 {
		t.Fatal("X not banned and disconnected", e.tr.bans.Load(), e.fake.Live(room))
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
	// a readback that leaves X out confirms it once X's fresh token can no
	// longer be used to join; X's credentials retire
	if ej := e.untilConfirmed("u2"); ej.ConfirmedAt.Before(e.gate(1).usableUntil("u2")) {
		t.Fatalf("%+v", ej)
	}
	if cr, ok := e.logged("u2", 9); !ok || cr.RetiredBy != retiredRevoked {
		t.Fatal(cr, ok)
	}
	if g := e.gate(1); eventTypes(g) != "opened:,revoked:revoked_misconduct" {
		t.Fatal(eventTypes(g))
	}
	// 19:10: M departs the group. The product does not revoke; its entry
	// authority refuses M's new entries from now on.
	e.clk.Set(tStart.Add(10 * time.Minute))
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		if q.UserID == "u1" {
			return c.EntryDecision{Reason: c.ReasonNotFound}, nil
		}
		return allow(q.UserID, q.At), nil
	})
	bans := e.tr.bans.Load()
	if res := e.enter("u1", 4); res.Reason != c.ReasonNotFound || res.Credential.Reveal() != "" {
		t.Fatalf("a departed member's new entry: %+v", res)
	}
	// still connected through the rest of the session: no ban, no ejection
	for at := 11 * time.Minute; at <= 19*time.Minute; at += time.Minute {
		e.clk.Set(tStart.Add(at))
		e.tick()
	}
	if e.fake.Live(room) != 1 || e.tr.bans.Load() != bans || func() bool { g := e.gate(1); return g.ejectionOf("u1") >= 0 }() {
		t.Fatal("a departed member was put out", e.fake.Live(room), e.tr.bans.Load())
	}
	e.leave(sess[0]) // M leaves when they choose
	// a funding refusal or a departure cannot be sent as a revocation
	if err := e.svc.Revoke(e.ctx, revocationOf("u1", c.ReasonSuspendedForFunding)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	// a second revocation keeps the first
	e.revoke("u2", "")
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
	e.untilConfirmed("u2") // once the departure ages out of presence
	// a malformed stored alias is a failed ban, never a crash
	e2, _, _ := twoConnected(t)
	e2.editGate(func(g *GateRecord) { g.Participants[1].Alias = "bad alias" })
	e2.revoke("u2", "")
	if ej := e2.ejection("u2"); ej.Attempts != 1 || ej.BannedAt != nil || ej.Reason != c.ReasonNotFound {
		t.Fatalf("%+v", ej)
	}
}

func TestRevokeInvalidationPanicKeepsEjectionRetry(t *testing.T) {
	var e *env
	hints := 0
	e, _, _ = twoConnected(t, WithStageInvalidation(func(_ context.Context, sub c.Subject) {
		hints++
		var r RevocationRecord
		if sub != stageSubject || !e.get(RevocationKey(loc, "u2"), &r) || r.Reason != c.ReasonRevokedMisconduct {
			t.Fatalf("observer did not see the committed revocation: subject=%+v record=%+v", sub, r)
		}
		gate := e.gate(1)
		if queued, ok := e.sweepQueued(1); !ok || !queued.DueAt.Equal(e.clk.Now()) || e.tr.bans.Load() != 0 ||
			gate.ejectionOf("u2") >= 0 {
			t.Fatalf("observer should run before the due sweep: queued=%+v bans=%d", queued, e.tr.bans.Load())
		}
		panic("synthetic observer panic")
	}))
	e.clk.Set(tStart.Add(6 * time.Minute))
	e.tr.banErr.Store(p.NewError(p.KindUnknownOutcome, "ban", 503))
	e.revoke("u2", c.ReasonRevokedMisconduct)

	failed := e.ejection("u2")
	if hints != 1 || e.tr.bans.Load() != 1 || failed.Attempts != 1 || failed.BannedAt != nil || !failed.NextAt.After(e.clk.Now()) {
		t.Fatalf("observer panic interrupted the first sweep: hints=%d bans=%d ejection=%+v", hints, e.tr.bans.Load(), failed)
	}
	clearErr(&e.tr.banErr)
	e.clk.Set(failed.NextAt)
	e.tick()
	if done := e.ejection("u2"); hints != 1 || e.tr.bans.Load() != 2 || done.BannedAt == nil {
		t.Fatalf("scheduled retry did not ban: hints=%d bans=%d ejection=%+v", hints, e.tr.bans.Load(), done)
	}
}

// A provider that reports a ban it did not apply: presence lags departures
// (PresenceDepartureLag), so a readback that still shows the person soon
// after the ban proves nothing; one PresenceDepartureLag after it does, and
// the room bans again after a backoff (never in a hot loop).
func TestRevokeStillConnectedIsBannedAgain(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(6 * time.Minute))
	banned := e.clk.Now()
	e.tr.banNoop.Store(true)
	e.revoke("u2", c.ReasonRevokedMisconduct)
	e.clk.Add(DefaultReadbackInterval)
	bans := e.tr.bans.Load()
	e.tick()
	if ej := e.ejection("u2"); ej.BannedAt == nil || !ej.NextAt.Equal(banned.Add(PresenceDepartureLag)) || e.tr.bans.Load() != bans {
		t.Fatalf("still shown within the lag is not a failed ban: %+v", ej)
	}
	for e.clk.Now().Before(banned.Add(PresenceDepartureLag)) { // nothing happens within the lag
		e.clk.Add(time.Second)
		e.tick()
	}
	if e.tr.bans.Load() != bans {
		t.Fatal("re-banned within the presence lag")
	}
	ej := e.ejection("u2")
	if ej.BannedAt != nil || ej.ConfirmedAt != nil || !ej.NextAt.Equal(e.clk.Now().Add(5*time.Second)) {
		t.Fatalf("%+v", ej)
	}
	e.tr.banNoop.Store(false)
	e.clk.Set(ej.NextAt)
	e.tick()
	if ej := e.untilConfirmed("u2"); ej.Attempts != 2 {
		t.Fatalf("%+v", ej)
	}
}

// A ban answered 404 (Daily: no call in progress; nothing is recorded, the
// banned user could join afterwards) is neither done nor a failure: the
// person is watched. A readback that leaves them out once their credentials
// are unusable confirms it; one that shows them bans them.
func TestRevokeBanFindsNoCall(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(6 * time.Minute))
	e.tr.banErr.Store(p.NewError(p.KindNotFound, "ban", 404))
	e.revoke("u2", c.ReasonRevokedMisconduct)
	ej := e.ejection("u2")
	if ej.BannedAt != nil || ej.IdleAt == nil || ej.ConfirmedAt != nil || !ej.NextAt.Equal(e.clk.Now().Add(DefaultReadbackInterval)) {
		t.Fatalf("%+v", ej)
	}
	// still connected (the 404 was wrong about the call): banned at once
	e.clk.Set(ej.NextAt)
	clearErr(&e.tr.banErr)
	if r := e.tick(); r.Failures != 0 || e.ejection("u2").IdleAt != nil || e.ejection("u2").BannedAt != nil {
		t.Fatalf("%+v %+v", r, e.ejection("u2"))
	}
	bans := e.tr.bans.Load()
	e.clk.Add(DefaultReadbackInterval)
	e.tick()
	if e.tr.bans.Load() != bans+1 || e.ejection("u2").BannedAt == nil {
		t.Fatalf("%+v", e.ejection("u2"))
	}
	e.untilConfirmed("u2")
	// gone (and aged out of presence), their credentials unusable: confirmed without a ban
	e2, sess, _ := twoConnected(t)
	e2.clk.Set(tStart.Add(6 * time.Minute))
	e2.leave(sess[1])
	e2.clk.Add(PresenceDepartureLag)
	e2.tr.banErr.Store(p.NewError(p.KindNotFound, "ban", 404))
	e2.revoke("u2", c.ReasonRevokedMisconduct)
	e2.clk.Add(DefaultReadbackInterval)
	if r := e2.tick(); r.Ejected != 1 {
		t.Fatalf("%+v %+v", r, e2.ejection("u2"))
	}
	// and refused at entry: the room never relied on the provider's ban
	if res := e2.enter("u2", 7); res.Reason != c.ReasonRevokedMisconduct {
		t.Fatalf("%+v", res)
	}
}

// The ejection steps that need a synthetic readback: a confirmation due
// with no readback is re-dated (throttle wait, or backoff on a failure),
// never left due "now"; a readback older than the ban decides nothing; a
// confirmed ejection whose alias a later readback shows is reopened.
func TestApplyEjectionReadbacks(t *testing.T) {
	s := newEnv(t).svc
	now := tStart.Add(time.Hour)
	banned := now.Add(-10 * time.Second)
	alias := "PjKDKBiF3t8bY3gS8NUKzzYXxP8OZ7fN"
	a, _ := p.ParseAlias(alias)
	shown := &presenceSnapshot{At: now, Present: []p.PresentParticipant{{UserID: p.UserID(a, 1)}}}
	run := func(ej EjectionEntry, w providerWork) EjectionEntry {
		w.probed = true
		g := &GateRecord{Ejections: []EjectionEntry{ej}}
		n := 0
		s.applyEjection(g, &g.Ejections[0], w, now, &n)
		return g.Ejections[0]
	}
	due := EjectionEntry{UserID: "u1", Alias: alias, BannedAt: &banned, NextAt: now}
	if ej := run(due, providerWork{throttled: 3 * time.Second}); !ej.NextAt.Equal(now.Add(3*time.Second)) || ej.Attempts != 0 {
		t.Fatalf("throttled: %+v", ej)
	}
	if ej := run(due, providerWork{failed: true}); !ej.NextAt.Equal(now.Add(5*time.Second)) || ej.Attempts != 1 {
		t.Fatalf("failed: %+v", ej)
	}
	if ej := run(due, providerWork{snap: &presenceSnapshot{At: banned}}); !ej.NextAt.Equal(now.Add(DefaultReadbackInterval)) || ej.ConfirmedAt != nil {
		t.Fatalf("stale readback: %+v", ej)
	}
	// left out, but a credential of theirs could still join: watched until it cannot
	usable := now.Add(time.Minute)
	g := &GateRecord{Credentials: []CredentialEntry{{UserID: "u1", PlannedExpiry: usable}}, Ejections: []EjectionEntry{due}}
	n := 0
	s.applyEjection(g, &g.Ejections[0], providerWork{probed: true, snap: &presenceSnapshot{At: now}}, now, &n)
	if ej := g.Ejections[0]; ej.ConfirmedAt != nil || !ej.NextAt.Equal(usable.Add(p.TokenSkew)) {
		t.Fatalf("still usable: %+v", ej)
	}
	confirmed := EjectionEntry{UserID: "u1", Alias: alias, ConfirmedAt: &banned, NextAt: banned}
	if ej := run(confirmed, providerWork{snap: shown}); ej.ConfirmedAt != nil || !ej.NextAt.Equal(now) {
		t.Fatalf("reopen: %+v", ej)
	}
	if ej := run(confirmed, providerWork{snap: &presenceSnapshot{At: now}}); ej.ConfirmedAt == nil {
		t.Fatalf("left out: %+v", ej)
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

// Review 2 minor 2: ban confirmation with the provider at the very edge of
// the lag (listed until PresenceDepartureLag-1s after the ban): no second
// ban, confirmed once the listing ages out.
func TestBanConfirmationAtTheLagEdge(t *testing.T) {
	e := newEnvWith(t, []dailyfake.Option{dailyfake.WithPresenceLag(PresenceDepartureLag - time.Second)})
	e.clk.Set(tStart)
	e.join(e.mustAdmit("u1", 1))
	e.join(e.mustAdmit("u2", 2))
	e.clk.Set(tStart.Add(6 * time.Minute))
	e.revoke("u2", c.ReasonRevokedMisconduct)
	if ej := e.untilConfirmed("u2"); ej.Attempts != 1 || e.tr.bans.Load() != 1 {
		t.Fatalf("%+v bans=%d", ej, e.tr.bans.Load())
	}
}

// Review 3 minor 3: a truncated listing never reopens a confirmed ejection.
func TestTruncatedListingKeepsConfirmedEjections(t *testing.T) {
	e := newEnv(t)
	at := tStart
	ej := EjectionEntry{UserID: "u2", Alias: "a2", ConfirmedAt: &at}
	snap := presenceSnapshot{At: tStart.Add(time.Minute), Truncated: true}
	n := 0
	if e.svc.applyEjection(&GateRecord{}, &ej, providerWork{snap: &snap, probed: true}, snap.At, &n) || ej.ConfirmedAt == nil {
		t.Fatalf("%+v", ej)
	}
}
