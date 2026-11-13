package room4meetingus

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// applyConn runs ApplyConnection in one recorded read-write transaction and
// writes what it returns.
func (e *env) applyConn(in ConnectionInput) (ConnectionResult, error) {
	e.t.Helper()
	var res ConnectionResult
	err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		r, w, err := ApplyConnection(ctx, tx, in, e.clk.Now())
		if err != nil {
			return err
		}
		res = r
		if len(w) == 0 {
			return nil
		}
		return tx.SetMulti(ctx, w)
	})
	return res, err
}

func (e *env) mustApply(in ConnectionInput) ConnectionResult {
	e.t.Helper()
	res, err := e.applyConn(in)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) conns(alias string) (ConnectionsRecord, bool) {
	var d ConnectionsRecord
	ok := e.get(ConnectionsKey(loc, 1, alias), &d)
	return d, ok
}

// connEnv admits u1 (slot 1) and returns the env, the admission and a join
// builder for it.
type connFixture struct {
	e     *env
	room  string
	alias string
	adm   AdmissionRecord
	res   EnterResult
}

func newConnFixture(t *testing.T) *connFixture {
	e := newEnv(t)
	res := e.mustAdmit("u1", 1)
	g := e.gate(1)
	return &connFixture{e: e, room: g.RoomName, alias: g.Credentials[0].Alias, adm: e.admission("u1", 1), res: res}
}

func (f *connFixture) user(slot int) string { return f.alias + "-" + fmt.Sprint(slot) }

func (f *connFixture) join(session string, slot int, at time.Time) ConnectionInput {
	return ConnectionInput{Account: "acct1", Mode: string(p.ModeTest), RoomName: f.room, ProviderUserID: f.user(slot),
		SessionID: session, JoinedAt: at, ReceivedAt: f.e.clk.Now()}
}

func (f *connFixture) leave(session string, slot int, joined time.Time, d time.Duration) ConnectionInput {
	in := f.join(session, slot, joined)
	in.Left, in.LeftAt, in.DurationKnown = true, joined.Add(d), true
	return in
}

func TestApplyConnectionUnmatched(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	now := e.clk.Now()
	ok := f.join("s1", 1, now)
	for name, c := range map[string]struct {
		mut  func(*ConnectionInput)
		want ConnectionOutcome
	}{
		"unknown room":      {func(in *ConnectionInput) { in.RoomName = "grpt-" + strings.Repeat("x", 40) }, ConnectionUnknownRoom},
		"other account":     {func(in *ConnectionInput) { in.Account = "acct2" }, ConnectionUnknownRoom},
		"other mode":        {func(in *ConnectionInput) { in.Mode = string(p.ModeLive) }, ConnectionUnknownRoom},
		"bad user id":       {func(in *ConnectionInput) { in.ProviderUserID = "nobody" }, ConnectionUnknownIdentity},
		"unknown alias":     {func(in *ConnectionInput) { in.ProviderUserID = strings.Repeat("Z", 32) + "-1" }, ConnectionUnknownIdentity},
		"invalid session":   {func(in *ConnectionInput) { in.SessionID = "bad session" }, ConnectionUnknownIdentity},
		"empty session":     {func(in *ConnectionInput) { in.SessionID = "" }, ConnectionUnknownIdentity},
		"valid (reference)": {func(*ConnectionInput) {}, ConnectionApplied},
	} {
		in := ok
		c.mut(&in)
		if res := e.mustApply(in); res.Outcome != c.want {
			t.Fatal(name, res)
		}
		if c.want == ConnectionUnknownIdentity {
			if res := e.mustApply(in); res.Location != loc || res.Epoch != 1 {
				t.Fatal(name, res)
			}
		}
	}
	// a locator whose epoch gate is missing, or names another room
	var lr LocatorRecord
	e.get(LocatorKey("acct1", string(p.ModeTest), f.room), &lr)
	lr2 := lr
	lr2.Epoch = 2
	e.put(LocatorKey("acct1", string(p.ModeTest), f.room), &lr2)
	if res := e.mustApply(ok); res.Outcome != ConnectionUnknownEpoch || res.Epoch != 2 {
		t.Fatal(res)
	}
	e.put(LocatorKey("acct1", string(p.ModeTest), f.room), &lr)
	g := e.gate(1)
	g.RoomName = "grpt-" + strings.Repeat("y", 40)
	e.put(EpochKey(loc, 1), &g)
	if res := e.mustApply(ok); res.Outcome != ConnectionUnknownEpoch {
		t.Fatal(res)
	}
	// a locator that names another room (digest collision stand-in)
	lr3 := lr
	lr3.RoomName = "grpt-" + strings.Repeat("z", 40)
	e.put(LocatorKey("acct1", string(p.ModeTest), f.room), &lr3)
	if res := e.mustApply(ok); res.Outcome != ConnectionUnknownRoom {
		t.Fatal(res)
	}
}

func TestApplyConnectionJoinLeave(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	at := e.clk.Now().Add(time.Second)
	if f.adm.State != AdmissionMinted {
		t.Fatal(f.adm.State)
	}
	if res := e.mustApply(f.join("s1", 1, at)); res.Outcome != ConnectionApplied || res.Location != loc || res.Epoch != 1 {
		t.Fatal(res)
	}
	adm := e.admission("u1", 1)
	if adm.State != AdmissionJoined || !adm.JoinedAt.Equal(at) {
		t.Fatalf("%+v", adm)
	}
	g := e.gate(1)
	if len(g.Connections) != 1 || g.Connections[0].SessionID != "s1" || g.Connections[0].Slot != 1 || !g.Connections[0].JoinedAt.Equal(at) ||
		!g.connectionOpen(f.alias, 1) || g.connectionOpen(f.alias, 2) {
		t.Fatalf("%+v", g.Connections)
	}
	// a replay changes neither the gate nor the admission
	seq := g.Seq
	e.mustApply(f.join("s1", 1, at))
	if g := e.gate(1); g.Seq != seq {
		t.Fatal("gate rewritten by a replay")
	}
	// an earlier report of the same join (within tolerance) moves the instant and the marker
	earlier := at.Add(-500 * time.Millisecond)
	e.mustApply(f.join("s1", 1, earlier))
	if g := e.gate(1); !g.Connections[0].JoinedAt.Equal(earlier) || g.Seq != seq+1 {
		t.Fatalf("%+v", g.Connections)
	}
	if adm := e.admission("u1", 1); !adm.JoinedAt.Equal(earlier) {
		t.Fatal(adm.JoinedAt)
	}
	d, _ := e.conns(f.alias)
	if len(d.Gaps()) != 0 || d.Sessions[0].Joins != 3 || !d.Sessions[0].Open() {
		t.Fatalf("%+v %v", d, d.Gaps())
	}
	// the leave closes the session and removes the marker
	e.mustApply(f.leave("s1", 1, earlier, time.Minute))
	g = e.gate(1)
	if len(g.Connections) != 0 || g.connectionOpen(f.alias, 1) {
		t.Fatalf("%+v", g.Connections)
	}
	d, _ = e.conns(f.alias)
	iv := d.Intervals()
	if len(iv) != 1 || !iv[0].Start.Equal(earlier) || !iv[0].End.Equal(earlier.Add(time.Minute)) || iv[0].EndReceivedAt == nil ||
		d.Sessions[0].Open() || len(d.Gaps()) != 0 {
		t.Fatalf("%+v", d)
	}
	// a replayed leave neither re-adds a marker nor changes the gate
	seq = g.Seq
	e.mustApply(f.leave("s1", 1, earlier, time.Minute))
	if g := e.gate(1); g.Seq != seq || len(g.Connections) != 0 {
		t.Fatal("gate rewritten by a replayed leave")
	}
	// a later join of the same session is not "earlier": nothing changes on the admission
	e.mustApply(f.join("s1", 1, earlier.Add(time.Millisecond)))
	if adm := e.admission("u1", 1); !adm.JoinedAt.Equal(earlier) {
		t.Fatal(adm.JoinedAt)
	}
}

// Every order of join and leave of one session, and of two sessions on two
// slots, ends in the same document and the same markers.
func TestApplyConnectionOrderIndependent(t *testing.T) {
	type ev struct {
		session string
		slot    int
		left    bool
	}
	run := func(order []ev) (string, string) {
		t.Helper()
		e := newEnv(t)
		e.mustAdmit("u1", 1)
		e.mustAdmit("u1", 2) // slot 2
		g := e.gate(1)
		f := &connFixture{e: e, room: g.RoomName, alias: g.Credentials[0].Alias}
		base := e.clk.Now().Add(time.Second)
		for _, x := range order {
			joined := base.Add(time.Duration(x.slot) * time.Second)
			if x.left {
				e.mustApply(f.leave(x.session, x.slot, joined, time.Minute))
			} else {
				e.mustApply(f.join(x.session, x.slot, joined))
			}
		}
		d, _ := e.conns(f.alias)
		d.Alias = "" // the alias differs per environment
		b, _ := json.Marshal(d)
		g = e.gate(1)
		m, _ := json.Marshal(g.Connections)
		return string(b), string(m)
	}
	one := []ev{{"s1", 1, false}, {"s1", 1, true}}
	two := []ev{{"s1", 1, false}, {"s1", 1, true}, {"s2", 2, false}, {"s2", 2, true}}
	for _, set := range [][]ev{one, two} {
		var wantDoc, wantMarkers string
		for i, perm := range permutations(set) {
			doc, markers := run(perm)
			if i == 0 {
				wantDoc, wantMarkers = doc, markers
				if markers != "[]" && markers != "null" {
					t.Fatalf("markers left open: %s", markers)
				}
				continue
			}
			if doc != wantDoc || markers != wantMarkers {
				t.Fatalf("order %v:\n%s\n%s\nwant\n%s\n%s", perm, doc, markers, wantDoc, wantMarkers)
			}
		}
	}
}

func permutations[T any](xs []T) [][]T {
	if len(xs) <= 1 {
		return [][]T{slices.Clone(xs)}
	}
	var out [][]T
	for i := range xs {
		rest := append(slices.Clone(xs[:i]), xs[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]T{xs[i]}, p...))
		}
	}
	return out
}

func TestApplyConnectionAnomaliesAndGaps(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	now := e.clk.Now()
	g := e.gate(1)
	// join after the room closed (no credential covers it either)
	e.mustApply(f.join("s9", 1, g.ClosesAt))
	d, _ := e.conns(f.alias)
	if !slices.Equal(d.Gaps(), []string{AnomalyJoinAfterClose, AnomalyJoinUnattributed}) {
		t.Fatal(d.Gaps())
	}
	// conflicting join reports, a slot conflict, a leave without a duration, a leave without a join instant
	e.mustApply(f.join("s1", 1, now))
	e.mustApply(f.join("s1", 1, now.Add(2*time.Second)))
	e.mustApply(f.join("s2", 1, now))
	e.mustApply(f.join("s2", 2, now))
	in := f.leave("s3", 1, now, time.Minute)
	in.DurationKnown = false
	e.mustApply(in)
	in = f.leave("s4", 1, now, time.Minute)
	in.JoinedAt = time.Time{}
	e.mustApply(in)
	in = f.leave("s5", 1, now, time.Minute)
	e.mustApply(in)
	in.LeftAt = in.LeftAt.Add(5 * time.Second)
	e.mustApply(in)
	d, _ = e.conns(f.alias)
	want := []string{GapConflict, GapDurationUnknown, AnomalyJoinAfterClose, AnomalyJoinUnattributed, GapJoinUnknown}
	slices.Sort(want)
	if !slices.Equal(d.Gaps(), want) {
		t.Fatal(d.Gaps())
	}
	for _, s := range d.Sessions {
		if s.SessionID == "s2" && (s.Slot != 1 || !s.Conflict()) {
			t.Fatalf("%+v", s)
		}
		if s.SessionID == "s5" && !s.LeaveAt.Equal(now.Add(time.Minute+5*time.Second)) {
			t.Fatalf("%+v", s)
		}
	}
	if n := len(d.Intervals()); n != len(d.Sessions)-3 { // s4 has no known join; s9 and s2 (slot 2) are unattributed
		t.Fatal(n)
	}
}

func TestApplyConnectionAttribution(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	cr := e.gate(1).Credentials[0]
	// a join older than the credential's not-before: no credential explains it
	old := cr.PlannedAt.Add(-p.TokenSkew - time.Minute)
	e.mustApply(f.join("s0", 1, old))
	if adm := e.admission("u1", 1); adm.State != AdmissionMinted {
		t.Fatal(adm.State)
	}
	d, _ := e.conns(f.alias)
	if !slices.Equal(d.Anomalies, []string{AnomalyJoinUnattributed}) || !d.Sessions[0].Unattributed || len(d.Intervals()) != 0 ||
		GapClassOf(AnomalyJoinUnattributed) != GapManual {
		t.Fatalf("%+v", d)
	}
	// a leave without a join instant is neither attributed nor flagged
	f2 := newConnFixture(t)
	in := f2.leave("s0", 1, old, time.Minute)
	in.JoinedAt = time.Time{}
	f2.e.mustApply(in)
	if d, _ := f2.e.conns(f2.alias); len(d.Anomalies) != 0 || f2.e.admission("u1", 1).State != AdmissionMinted {
		t.Fatal(d.Anomalies)
	}
	// a join after the credential's expiry (plus skew), and one on a slot with no credential
	f3 := newConnFixture(t)
	f3.e.mustApply(f3.join("late", 1, cr.PlannedExpiry.Add(p.TokenSkew+time.Second)))
	f3.e.mustApply(f3.join("s7", 2, f3.e.clk.Now()))
	if d, _ := f3.e.conns(f3.alias); !slices.Equal(d.Anomalies, []string{AnomalyJoinUnattributed}) || len(d.Intervals()) != 0 {
		t.Fatalf("%+v", d)
	}
	// a join on an admission that is not minted (expired, say) is an anomaly
	f4 := newConnFixture(t)
	adm := f4.e.admission("u1", 1)
	adm.State = AdmissionExpired
	f4.e.put(AdmissionKey(loc, 1, AttemptID("u1", rid(1))), &adm)
	f4.e.mustApply(f4.join("s1", 1, f4.e.clk.Now()))
	if d, _ := f4.e.conns(f4.alias); !slices.Equal(d.Anomalies, []string{AnomalyJoinUnrevealed}) || len(d.Intervals()) != 1 {
		t.Fatal(d.Anomalies)
	}
}

// A late join of a credential retired by a readback is attributed through
// the credential log; one of a credential retired as not issued is not.
func TestApplyConnectionAttributionFromCredentialLog(t *testing.T) {
	for _, by := range []string{retiredReadback, retiredNotIssued} {
		f := newConnFixture(t)
		e := f.e
		g := e.gate(1)
		cr := g.Credentials[0]
		at := e.clk.Now()
		cr.RetiredAt, cr.RetiredBy = &at, by
		g.Credentials = nil
		e.put(EpochKey(loc, 1), &g)
		e.put(CredentialLogKey(loc, 1, cr.AdmissionID), &cr)
		// an unrelated logged credential of the slot that does not cover the join is skipped
		other := cr
		other.AdmissionID, other.PlannedAt, other.PlannedExpiry, other.ActualExpiry = "u1~other", at.Add(-time.Hour), at.Add(-59*time.Minute), nil
		e.put(CredentialLogKey(loc, 1, other.AdmissionID), &other)
		e.mustApply(f.join("s1", 1, at))
		d, _ := e.conns(f.alias)
		adm := e.admission("u1", 1)
		if by == retiredReadback && (len(d.Anomalies) != 0 || adm.State != AdmissionJoined || len(d.Intervals()) != 1) {
			t.Fatalf("%s: %+v %s", by, d.Anomalies, adm.State)
		}
		if by == retiredNotIssued && (!slices.Equal(d.Anomalies, []string{AnomalyJoinUnattributed}) || adm.State != AdmissionMinted) {
			t.Fatalf("%s: %+v %s", by, d.Anomalies, adm.State)
		}
	}
	// a live credential retired as not issued (before the gate is tidied) explains nothing either
	f := newConnFixture(t)
	g := f.e.gate(1)
	g.Credentials[0].RetiredBy = retiredNotIssued
	f.e.put(EpochKey(loc, 1), &g)
	f.e.mustApply(f.join("s1", 1, f.e.clk.Now()))
	if d, _ := f.e.conns(f.alias); !slices.Equal(d.Anomalies, []string{AnomalyJoinUnattributed}) {
		t.Fatal(d.Anomalies)
	}
}

// A join with a live credential whose admission document is gone is an anomaly.
func TestApplyConnectionMissingAdmission(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, AdmissionKey(loc, 1, AttemptID("u1", rid(1))))
	}); err != nil {
		t.Fatal(err)
	}
	e.mustApply(f.join("s1", 1, e.clk.Now()))
	d, _ := e.conns(f.alias)
	if !slices.Equal(d.Anomalies, []string{AnomalyJoinUnrevealed}) || e.has(AdmissionKey(loc, 1, AttemptID("u1", rid(1)))) {
		t.Fatal(d.Anomalies)
	}
}

// Markers are derived from the document: one per slot with a connected
// session (the earliest), whatever the order and number of sessions.
func TestMarkersDerivedPerSlot(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	now := e.clk.Now()
	for i := range 6 {
		e.mustApply(f.join(fmt.Sprintf("open%02d", i), 1, now.Add(time.Duration(5-i)*time.Second)))
	}
	g := e.gate(1)
	if len(g.Connections) != 1 || g.Connections[0].SessionID != "open05" || !g.Connections[0].JoinedAt.Equal(now) ||
		g.HasUnresolvedConnections() || !g.connectionOpen(f.alias, 1) || g.connectionOpen(f.alias, 2) {
		t.Fatalf("%+v", g.Connections)
	}
	// all joins first, then all leaves: nothing stays open
	for i := range 6 {
		e.mustApply(f.leave(fmt.Sprintf("open%02d", i), 1, now.Add(time.Duration(5-i)*time.Second), time.Minute))
	}
	if g := e.gate(1); len(g.Connections) != 0 {
		t.Fatalf("%+v", g.Connections)
	}
	if (&GateRecord{}).HasUnresolvedConnections() {
		t.Fatal("empty gate")
	}
	// markers of several aliases stay sorted by alias and slot
	gr := &GateRecord{Connections: []ConnectionEntry{{Alias: "b", Slot: 1}, {Alias: "a", Slot: 2}}}
	if !gr.setMarkers("a", []ConnectionEntry{{Alias: "a", Slot: 1}, {Alias: "a", Slot: 3}}) ||
		!slices.EqualFunc(gr.Connections, []ConnectionEntry{{Alias: "a", Slot: 1}, {Alias: "a", Slot: 3}, {Alias: "b", Slot: 1}}, sameMarker) {
		t.Fatalf("%+v", gr.Connections)
	}
	if gr.setMarkers("a", []ConnectionEntry{{Alias: "a", Slot: 1}, {Alias: "a", Slot: 3}}) {
		t.Fatal("unchanged markers rewritten")
	}
	if !gr.setMarkers("c", []ConnectionEntry{{Alias: "c", Slot: 1}}) || gr.Connections[3].Alias != "c" {
		t.Fatalf("%+v", gr.Connections)
	}
}

func TestApplyConnectionOverflow(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	now := e.clk.Now()
	d := ConnectionsRecord{Epoch: 1, Alias: f.alias}
	for i := range MaxSessionsPerAlias {
		at := now.Add(time.Duration(i) * time.Second)
		end := at.Add(time.Second)
		d.Sessions = append(d.Sessions, SessionFact{SessionID: fmt.Sprintf("full%03d", i), Slot: 1, SlotMax: 1, JoinAt: &at, JoinAtMax: &at,
			JoinReceivedAt: &at, LeaveAt: &end, LeaveAtMin: &end, LeaveReceivedAt: &end, Joins: 1, Leaves: 1})
	}
	e.put(ConnectionsKey(loc, 1, f.alias), &d)
	// an overflowed session's join makes its slot unresolved; its leave cannot clear that
	e.mustApply(f.join("zz-over", 1, now))
	e.mustApply(f.leave("zz-over", 1, now, time.Minute))
	e.mustApply(f.leave("zz-other", 1, now.Add(time.Second), time.Minute)) // a later join instant raises the slot's mark
	in := f.leave("zz-third", 1, now, time.Minute)
	in.JoinedAt = time.Time{}
	e.mustApply(in) // an overflowed leave with no join instant only counts
	g := e.gate(1)
	if len(g.Connections) != 1 || !g.Connections[0].Unresolved || g.Connections[0].Slot != 1 || !g.Connections[0].JoinedAt.Equal(now.Add(time.Second)) ||
		!g.HasUnresolvedConnections() || g.connectionOpen(f.alias, 2) {
		t.Fatalf("%+v", g.Connections)
	}
	got, _ := e.conns(f.alias)
	if got.OverflowEvents != 4 || len(got.Sessions) != MaxSessionsPerAlias || !slices.Equal(got.Gaps(), []string{GapOverflow}) ||
		GapClassOf(GapOverflow) != GapSettleable {
		t.Fatalf("%d %d %v", got.OverflowEvents, len(got.Sessions), got.Gaps())
	}
	if b, _ := json.Marshal(got); len(b) > 200<<10 {
		t.Fatal("connections document too large", len(b))
	}
	// an Absent instant at or after the overflowed joins clears the marker
	got.Absent = []SlotTime{{Slot: 1, At: now}}
	if ms := got.Markers(); len(ms) != 1 {
		t.Fatalf("%+v", ms)
	}
	got.Absent = []SlotTime{{Slot: 1, At: now.Add(time.Second)}}
	if ms := got.Markers(); len(ms) != 0 {
		t.Fatalf("%+v", ms)
	}
	// a slot with a connected session keeps that marker rather than an unresolved one
	j := now
	got.Sessions = append(got.Sessions, SessionFact{SessionID: "zzz", Slot: 2, JoinAt: &j, JoinAtMax: &j})
	got.OverflowJoins = append(got.OverflowJoins, SlotTime{Slot: 2, At: now})
	if ms := got.Markers(); len(ms) != 1 || ms[0].Slot != 2 || ms[0].Unresolved || ms[0].SessionID != "zzz" {
		t.Fatalf("%+v", ms)
	}
}

func TestSlotTimeAndGapClasses(t *testing.T) {
	var list []SlotTime
	t0 := time.Unix(1800000000, 0)
	if !laterSlotTime(&list, 2, t0) || !laterSlotTime(&list, 1, t0) || laterSlotTime(&list, 2, t0.Add(-time.Second)) ||
		!laterSlotTime(&list, 2, t0.Add(time.Second)) || list[0].Slot != 1 || !list[1].At.Equal(t0.Add(time.Second)) {
		t.Fatalf("%+v", list)
	}
	for code, want := range map[string]GapClass{GapOverflow: GapSettleable, GapJoinUnknown: GapSettleable, GapDurationUnknown: GapSettleable,
		GapLostLeave: GapSettleable, GapConflict: GapManual, AnomalyJoinAfterClose: GapManual, AnomalyJoinUnrevealed: GapManual,
		AnomalyJoinUnattributed: GapManual, "something_new": GapManual} {
		if GapClassOf(code) != want {
			t.Fatal(code)
		}
	}
}

// m1: a conflict is the range of all reports, whatever their order.
func TestConflictIsOrderIndependent(t *testing.T) {
	for _, offs := range [][]time.Duration{{0, 800 * time.Millisecond, 1600 * time.Millisecond}, {1600 * time.Millisecond, 800 * time.Millisecond, 0},
		{800 * time.Millisecond, 0, 1600 * time.Millisecond}} {
		f := newConnFixture(t)
		base := f.e.clk.Now()
		for _, off := range offs {
			f.e.mustApply(f.join("s1", 1, base.Add(off)))
		}
		d, _ := f.e.conns(f.alias)
		if !slices.Equal(d.Gaps(), []string{GapConflict}) || !d.Sessions[0].JoinAtMax.Equal(base.Add(1600*time.Millisecond)) {
			t.Fatalf("%v: %v", offs, d.Gaps())
		}
	}
	// leave reports likewise
	f := newConnFixture(t)
	base := f.e.clk.Now()
	for _, d := range []time.Duration{time.Minute + 1600*time.Millisecond, time.Minute + 800*time.Millisecond, time.Minute} {
		f.e.mustApply(f.leave("s1", 1, base, d))
	}
	if d, _ := f.e.conns(f.alias); !slices.Equal(d.Gaps(), []string{GapConflict}) {
		t.Fatal(d.Gaps())
	}
}

// Retirement consults the recorded connections: a credential whose person is
// connected is never retired; once the leave is recorded, the expiry passed
// and the readback shows nobody, it is.
func TestRetirementConsultsRecordedConnections(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	tok := e.mustAdmit("u2", 1)
	g := e.gate(1)
	room := g.RoomName
	// u1 joins in the provider and the join is recorded; u2 joins and its join is recorded
	s1, err := e.fake.Join(room, f.res.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	at := e.clk.Now()
	e.mustApply(f.join(s1, 1, at))
	s2, err := e.fake.Join(room, tok.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	alias2 := e.admission("u2", 1).Alias
	f2 := &connFixture{e: e, room: room, alias: alias2}
	e.mustApply(f2.join(s2, 1, at))
	// both leave the provider, only u2's leave is recorded
	_ = e.fake.Leave(s1)
	_ = e.fake.Leave(s2)
	e.mustApply(f2.leave(s2, 1, at, time.Minute))
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	n, err := e.svc.RetireCredentials(e.ctx, loc, 1)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, ok := e.logged("u2", 1); !ok {
		t.Fatal("u2 not retired")
	}
	if _, ok := e.logged("u1", 1); ok {
		t.Fatal("u1 retired while its connection is recorded open")
	}
	// u1's leave arrives: now it is retired
	e.mustApply(f.leave(s1, 1, at, time.Minute))
	e.clk.Add(DefaultReadbackInterval)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, ok := e.logged("u1", 1); !ok {
		t.Fatal("u1 not retired")
	}
}

func TestApplyConnectionReadFaults(t *testing.T) {
	for _, target := range []string{roomLocatorsPath, "/epochs/1$", "/connections/"} {
		f := newConnFixture(t)
		e := f.e
		e.db.fault = failNth("read", target, 1)
		if _, err := e.applyConn(f.join("s1", 1, e.clk.Now())); err == nil {
			t.Fatal(target)
		}
	}
}

var roomLocatorsPath = "/" + locatorsCollection + "/"

func TestProviderFeedSettings(t *testing.T) {
	e := newEnv(t)
	if _, ok := e.svc.ProviderFeed(); ok {
		t.Fatal("feed configured without WithProviderFeed")
	}
	e2 := newEnv(t, WithProviderFeed(ProviderFeed{}))
	fs, ok := e2.svc.ProviderFeed()
	if !ok || fs.Mode != p.ModeTest || fs.Now == nil || !fs.Now().Equal(e2.clk.Now()) {
		t.Fatalf("%+v %v", fs, ok)
	}
	if ExtKey().String() != extKey().String() {
		t.Fatal(ExtKey())
	}
}
