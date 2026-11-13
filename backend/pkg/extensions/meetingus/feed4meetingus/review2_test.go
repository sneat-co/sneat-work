package feed4meetingus

// Regression tests for the r2 adversarial review of PR 78 (probes R1-R6
// ported, rulings R2-M1..R2-M3 and R2-m1 of 2026-11-13).

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// R1 / R2-M2: rejoin after a reload or crash. While the provider shows a
// device the refusal is the policy too_many_devices; while the room is still
// finding out it is the retryable checking_devices with a RetryAfter; never
// presence_unavailable. The first admission comes when the earliest slot's
// credential is retired by its delivered leave (expiry + F), or decidable on
// one readback without a leave (expiry + skew + F), or when the provider
// stops showing the crashed devices (provider ghost).
func TestReview2RejoinTimeline(t *testing.T) {
	for _, tc := range []struct {
		name           string
		leaveDelivered bool
		ghost          time.Duration
		admitted       time.Duration // after the crash
	}{{"reload (leaves delivered): leave-confirmed retirement at expiry+F", true, 0, 55 * time.Second}, {"crash, leaves lost", false, 0, 60 * time.Second},
		{"crash, provider ghost 40s", false, 40 * time.Second, 60 * time.Second},
		{"crash, provider ghost 90s", false, 90 * time.Second, 90 * time.Second}} {
		e := newEnv(t)
		e.clk.Add(5 * time.Minute)
		ra := e.admitted("u1", 1)
		sa, err := e.fake.Join(e.roomName(), ra.Credential.Reveal())
		if err != nil {
			t.Fatal(err)
		}
		e.deliverAll()
		e.clk.Add(10 * time.Second)
		rb := e.admitted("u1", 2)
		sb, err := e.fake.Join(e.roomName(), rb.Credential.Reveal())
		if err != nil {
			t.Fatal(err)
		}
		e.deliverAll()
		e.clk.Add(10 * time.Second)
		crash := e.clk.Now()
		left := false
		leaveBoth := func() {
			if left {
				return
			}
			left = true
			_ = e.fake.Leave(sa)
			_ = e.fake.Leave(sb)
			for _, w := range e.fake.TakeWebhooks() {
				if tc.leaveDelivered {
					e.deliver(w)
				}
			}
		}
		if tc.ghost == 0 {
			leaveBoth()
		}
		admittedAt := time.Duration(-1)
		for n := 3; n < 40 && admittedAt < 0; n++ {
			if tc.ghost > 0 && e.clk.Now().Sub(crash) >= tc.ghost {
				leaveBoth()
			}
			r := e.enter("u1", n)
			at := e.clk.Now().Sub(crash)
			shown := tc.ghost > 0 && at < tc.ghost
			switch {
			case r.Outcome == room4meetingus.OutcomeAdmitted:
				admittedAt = at
			case shown && r.Reason != c.ReasonTooManyDevices:
				t.Fatalf("%s +%v: shown devices: %+v", tc.name, at, r)
			case !shown && (r.Reason != c.ReasonCheckingDevices || r.Class != c.ClassRetry || r.RetryAfter <= 0):
				t.Fatalf("%s +%v: still finding out: %+v", tc.name, at, r)
			}
			e.clk.Add(5 * time.Second)
		}
		if admittedAt != tc.admitted {
			t.Fatalf("%s: first admission +%v, want +%v\n%+v", tc.name, admittedAt, tc.admitted, e.gate().Credentials)
		}
	}
}

// R2 / R2-M1: one presence response that leaves out both connected devices
// lets the member allocate a slot, but retires nothing and removes nothing
// from the safety set; the next honest readback shows the superseded device:
// superseded_live, a manual gap, and the room unsafe to record.
func TestReview2StalePresenceKeepsSafetySet(t *testing.T) {
	e := newEnv(t)
	e.clk.Add(5 * time.Minute)
	ra := e.admitted("u1", 1)
	if _, err := e.fake.Join(e.roomName(), ra.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	rb := e.admitted("u1", 2)
	if _, err := e.fake.Join(e.roomName(), rb.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	e.deliverAll()
	e.clk.Add(2 * time.Minute)
	if r := e.enter("u1", 3); r.Reason != c.ReasonTooManyDevices {
		t.Fatalf("honest readback: %+v", r)
	}
	e.clk.Add(10 * time.Second)
	e.fake.Inject("GET", "/v1/rooms/"+e.roomName()+"/presence", dailyfake.Fault{Status: 200, Body: `{"total_count":0,"data":[]}`})
	if r := e.enter("u1", 4); r.Outcome != room4meetingus.OutcomeAdmitted {
		t.Fatalf("%+v", r)
	}
	g := e.gate()
	unretired := 0
	for _, cr := range g.Credentials {
		if cr.RetiredAt == nil {
			unretired++
		}
	}
	if len(g.Connections) != 2 || unretired != 3 || g.RetiredCount != 0 {
		t.Fatalf("markers=%d unretired=%d retired=%d", len(g.Connections), unretired, g.RetiredCount)
	}
	e.clk.Add(room4meetingus.DefaultReadbackInterval)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
	if g := e.gate(); !g.RecordingUnsafe() || !slices.Contains(fs.Gaps, Gap{Code: room4meetingus.AnomalySupersededLive,
		Class: room4meetingus.GapManual, ContactID: "c-u1"}) {
		t.Fatalf("%+v %+v", g.LiveSuperseded, fs.Gaps)
	}
}

// R3 / R2-M3, R3-M1: a retry that fires early leaves the chain on the due
// time, already scheduled, so it schedules nothing more.
func TestReview2EarlyRetryReschedules(t *testing.T) {
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	e.admitted("u1", 1)
	r := e.deliver(e.signed(join("x", "grpt-"+strings.Repeat("Q", 40), e.userID("u1", 1), "s", e.clk.Now()).body()))
	due := e.inbox(r.EventID).NextAttemptAt
	e.clk.Add(50 * time.Second) // 10 s early: outside TokenSkew (a run within it is due, carry-over m1)
	if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateUnmatched {
		t.Fatal(st, err)
	}
	if calls := retry.all(); len(calls) != 1 || calls[0] != r.EventID+"@"+due.UTC().Format(time.RFC3339) {
		t.Fatal(calls)
	}
}

// R4 / R2-M3, R3-M1: a retry that fails on storage reschedules at the end of
// a grid window that about doubles with the event's age; one that cannot
// even read the event uses the first delay's window.
func TestReview2FailedRetryReschedules(t *testing.T) {
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	e.admitted("u1", 1)
	failLocator := func(op, key string) error {
		if op == "read" && strings.Contains(key, "roomLocators") {
			return errFault
		}
		return nil
	}
	e.db.setFault(failLocator)
	r := e.deliver(e.signed(join("real", e.roomName(), e.userID("u1", 1), "sr", e.clk.Now()).body()))
	received := e.clk.Now()
	e.clk.Add(3 * time.Minute)
	if _, err := e.feed.Process(e.ctx, r.EventID); err == nil {
		t.Fatal("storage fault")
	}
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "providerInbox") {
			return errFault
		}
		return nil
	})
	if _, err := e.feed.Process(e.ctx, r.EventID); err == nil {
		t.Fatal("inbox read fault")
	}
	e.db.setFault(nil)
	calls := retry.all()
	at := func(d time.Duration) string { return r.EventID + "@" + d.String() }
	got := []string{}
	for _, cl := range calls {
		id, ts, _ := strings.Cut(cl, "@")
		tm, _ := time.Parse(time.RFC3339, ts)
		got = append(got, id+"@"+tm.Sub(received).String())
	}
	if want := []string{at(time.Minute), at(5 * time.Minute), at(4 * time.Minute)}; !slices.Equal(got, want) {
		t.Fatalf("%v want %v", got, want)
	}
	if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateProcessed {
		t.Fatal(st, err)
	}
}

// R2-M3: past the retention horizon a pending event is REPORTED by what it
// has become, before any Process: unmatched as expired_unmatched, received
// (processing kept failing) as stalled; both manual.
func TestReview2ExpiryIsComputedOnRead(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	u := e.deliver(e.signed(join("who", e.roomName(), strings.Repeat("Z", 32)+"-1", "s1", e.clk.Now()).body()))
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "roomLocators") {
			return errFault
		}
		return nil
	})
	p := e.deliver(e.signed(join("p", e.roomName(), e.userID("u1", 1), "s2", e.clk.Now()).body()))
	e.db.setFault(nil)
	e.clk.Add(DefaultUnmatchedRetention)
	fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
	want := []Gap{{Code: GapExpiredUnmatched, Class: room4meetingus.GapManual, EventID: u.EventID},
		{Code: GapStalled, Class: room4meetingus.GapManual, ContactID: "c-u1", EventID: p.EventID}}
	if !slices.Equal(fs.Gaps, want) || e.inbox(u.EventID).State != StateUnmatched || e.inbox(p.EventID).State != StateReceived {
		t.Fatalf("%+v", fs.Gaps)
	}
}

// R5: randomised orders with conflicting duplicates, plain duplicates,
// missing leaves and leave-only sessions over two slots: facts, markers and
// admission states never depend on delivery order.
func TestReview2RandomOrders(t *testing.T) {
	rng := rand.New(rand.NewSource(20261113))
	for scenario := 0; scenario < 30; scenario++ {
		var evs []func(room, u1, u2 string, base time.Time) evSpec
		for s := 0; s < 1+rng.Intn(6); s++ {
			slot, kind := 1+rng.Intn(2), rng.Intn(4)
			off := time.Duration(1+rng.Intn(50)) * time.Second
			d := time.Duration(1+rng.Intn(300)) * time.Second
			jit := time.Duration(rng.Intn(2500)) * time.Millisecond
			sid, id := fmt.Sprintf("s%d", s), fmt.Sprintf("%d-%d", scenario, s)
			user := func(u1, u2 string) string {
				if slot == 1 {
					return u1
				}
				return u2
			}
			if kind != 2 {
				evs = append(evs, func(room, u1, u2 string, b time.Time) evSpec {
					return join("j"+id, room, user(u1, u2), sid, b.Add(off))
				})
			}
			if kind != 1 {
				evs = append(evs, func(room, u1, u2 string, b time.Time) evSpec {
					return leave("l"+id, room, user(u1, u2), sid, b.Add(off), d)
				})
			}
			if kind == 3 {
				evs = append(evs, func(room, u1, u2 string, b time.Time) evSpec {
					return join("jr"+id, room, user(u1, u2), sid, b.Add(off+jit))
				})
			}
		}
		run := func(order []int) string {
			e := newEnv(t)
			e.admitted("u1", 1)
			e.admitted("u1", 2)
			room, u1, u2 := e.roomName(), e.userID("u1", 1), e.userID("u1", 2)
			base := e.clk.Now()
			for _, i := range order {
				e.deliver(e.signed(evs[i](room, u1, u2, base).body()))
			}
			e.clk.Add(3 * time.Hour)
			fs, err := e.feed.ConnectionFacts(e.ctx, loc, 1)
			if err != nil {
				t.Fatal(err)
			}
			g := e.gate()
			for i := range g.Connections {
				g.Connections[i].Alias = "" // differs per env
			}
			b, _ := json.Marshal(struct {
				F Facts
				M []room4meetingus.ConnectionEntry
				L []string
				A [2]string
			}{fs, g.Connections, g.LiveSuperseded, [2]string{string(e.admission("u1", 1).State), string(e.admission("u1", 2).State)}})
			return string(b)
		}
		var base []int
		for i := range evs {
			base = append(base, i)
		}
		want := run(base)
		for range 4 {
			var order []int
			for _, i := range base {
				for range 1 + rng.Intn(3) {
					order = append(order, i)
				}
			}
			rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
			if got := run(order); got != want {
				t.Fatalf("scenario %d order %v:\n got %s\nwant %s", scenario, order, got, want)
			}
		}
	}
}

// R6: overflow beyond 256 sessions on one slot, shuffled: the same
// completeness and gaps, one marker.
func TestReview2OverflowOrders(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	run := func(order []int) string {
		e := newEnv(t)
		e.admitted("u1", 1)
		room, u := e.roomName(), e.userID("u1", 1)
		base := e.clk.Now()
		for _, i := range order {
			s := fmt.Sprintf("o%03d", i/2)
			at := base.Add(time.Duration(i/2) * time.Second)
			if i%2 == 0 {
				e.deliver(e.signed(join("j"+s, room, u, s, at).body()))
			} else {
				e.deliver(e.signed(leave("l"+s, room, u, s, at, 500*time.Millisecond).body()))
			}
		}
		e.clk.Add(3 * time.Hour)
		fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
		g := e.gate()
		return fmt.Sprintf("complete=%v gaps=%v markers=%d unresolved=%v", fs.Complete, fs.Gaps, len(g.Connections), g.HasUnresolvedConnections())
	}
	seq := make([]int, 2*270)
	for i := range seq {
		seq[i] = i
	}
	want := run(seq)
	if !strings.Contains(want, "complete=false") || !strings.Contains(want, "markers=1") {
		t.Fatal(want)
	}
	o := slices.Clone(seq)
	rng.Shuffle(len(o), func(i, j int) { o[i], o[j] = o[j], o[i] })
	if got := run(o); got != want {
		t.Fatalf("%s / %s", got, want)
	}
}
