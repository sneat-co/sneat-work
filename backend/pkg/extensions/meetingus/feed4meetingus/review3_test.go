package feed4meetingus

// Regression tests for the r3 adversarial review of PR 78 (probes Q1-Q3
// ported, rulings R3-M1 and R3-m1..R3-m2 of 2026-11-13).

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func distinct(calls []string) int {
	seen := map[string]bool{}
	for _, cl := range calls {
		seen[cl] = true
	}
	return len(seen)
}

// Q2 / R3-M1: one unmatched event and a sweeper every minute for 2 h: one
// retry is scheduled per due time, never more.
func TestReview3SweeperSchedulesOncePerDueTime(t *testing.T) {
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	e.admitted("u1", 1)
	r := e.deliver(e.signed(join("x", "grpt-"+strings.Repeat("Q", 40), e.userID("u1", 1), "s", e.clk.Now()).body()))
	for range 120 {
		e.clk.Add(time.Minute)
		ids, _, err := e.feed.ListUnprocessed(e.ctx, "", 500)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if _, err := e.feed.Process(e.ctx, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	calls := retry.all()
	if ev := e.inbox(r.EventID); len(calls) != distinct(calls) || len(calls) != ev.Attempts || ev.Attempts != 7 {
		t.Fatalf("%d schedules, %d distinct, %d attempts: %v", len(calls), distinct(calls), ev.Attempts, calls)
	}
}

// Q2 / R3-M1: duplicate early runs schedule nothing; when every queued task
// fires at the due time, one processes and schedules the next attempt, the
// others find it already scheduled.
func TestReview3DuplicateTasksCollapse(t *testing.T) {
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	e.admitted("u1", 1)
	r := e.deliver(e.signed(join("x", "grpt-"+strings.Repeat("Q", 40), e.userID("u1", 1), "s", e.clk.Now()).body()))
	before := e.inbox(r.EventID).UpdatedAt
	for range 5 {
		if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateUnmatched {
			t.Fatal(st, err)
		}
	}
	if n := len(retry.all()); n != 1 || !e.inbox(r.EventID).UpdatedAt.Equal(before) {
		t.Fatal("early runs scheduled or wrote:", retry.all())
	}
	e.clk.Add(time.Minute)
	for range 6 {
		if _, err := e.feed.Process(e.ctx, r.EventID); err != nil {
			t.Fatal(err)
		}
	}
	ev := e.inbox(r.EventID)
	if calls := retry.all(); len(calls) != 2 || ev.Attempts != 2 || !ev.ScheduledFor.Equal(*ev.NextAttemptAt) {
		t.Fatalf("%v %+v", calls, ev)
	}
}

// R3-M1: a not-due run whose retry is not recorded (or recorded but already
// past) schedules the due time and records it; an attempt that finds a
// retry recorded earlier than its own next time keeps that one.
func TestReview3ScheduleRecord(t *testing.T) {
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	due := now.Add(time.Hour)
	for _, tc := range []struct {
		name  string
		rec   *time.Time
		sched bool
	}{
		{"none recorded", nil, true},
		{"fired already", new(now), true},
		{"ahead, at due", new(due), false},
		{"ahead, before due", new(now.Add(time.Minute)), false},
		{"ahead, after due", new(due.Add(time.Minute)), true},
	} {
		ev := &InboxRecord{ScheduledFor: tc.rec}
		if got := ev.schedule(due, now); (got != nil) != tc.sched || (tc.sched && !ev.ScheduledFor.Equal(due)) {
			t.Fatal(tc.name, got, ev.ScheduledFor)
		}
	}
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	e.admitted("u1", 1)
	r := e.deliver(e.signed(join("x", "grpt-"+strings.Repeat("Q", 40), e.userID("u1", 1), "s", e.clk.Now()).body()))
	ev := e.inbox(r.EventID)
	ev.ScheduledFor = nil // e.g. written before R3-M1
	e.put(InboxKey(r.EventID), &ev)
	if _, err := e.feed.Process(e.ctx, r.EventID); err != nil {
		t.Fatal(err)
	}
	if calls := retry.all(); len(calls) != 2 || calls[0] != calls[1] || !e.inbox(r.EventID).ScheduledFor.Equal(*ev.NextAttemptAt) {
		t.Fatal(calls)
	}
	// the write of a not-due run fails: nothing scheduled from it, a later run does it
	ev = e.inbox(r.EventID)
	ev.ScheduledFor = nil
	e.put(InboxKey(r.EventID), &ev)
	e.db.setFault(func(op, key string) error {
		if op == "write" && strings.Contains(key, "providerInbox") {
			return errFault
		}
		return nil
	})
	if _, err := e.feed.Process(e.ctx, r.EventID); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	e.db.setFault(nil)
	if _, err := e.feed.Process(e.ctx, r.EventID); err != nil || e.inbox(r.EventID).ScheduledFor == nil {
		t.Fatal(err)
	}
}

// R3-M1: while storage fails, every failing run in one grid window asks for
// the same (event, due time), so a sweeper every minute through a 2 h outage
// asks for few distinct tasks, each due at the end of a window.
func TestReview3OutageRetriesOnAGrid(t *testing.T) {
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	e.admitted("u1", 1)
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "roomLocators") {
			return errFault
		}
		return nil
	})
	r := e.deliver(e.signed(join("real", e.roomName(), e.userID("u1", 1), "sr", e.clk.Now()).body()))
	for range 120 {
		e.clk.Add(time.Minute)
		if _, err := e.feed.Process(e.ctx, r.EventID); !errors.Is(err, ErrStorage) {
			t.Fatal(err)
		}
	}
	e.db.setFault(nil)
	calls := retry.all()
	if d := distinct(calls); len(calls) != 121 || d > 16 {
		t.Fatalf("%d calls, %d distinct", len(calls), d)
	}
	received := e.inbox(r.EventID).ReceivedAt
	for _, tc := range []struct{ age, step time.Duration }{
		{0, firstRetry}, {90 * time.Second, firstRetry}, {2 * time.Minute, 2 * time.Minute},
		{20 * time.Minute, 16 * time.Minute}, {5 * time.Hour, 32 * time.Minute},
	} {
		now := received.Add(tc.age)
		if got := failureRetryAt(now, received); !got.Equal(now.Truncate(tc.step).Add(tc.step)) {
			t.Fatal(tc.age, got)
		}
	}
	if got := failureRetryAt(received, time.Time{}); !got.Equal(received.Truncate(firstRetry).Add(firstRetry)) {
		t.Fatal(got)
	}
}

// R3-M1: the key of one EventRetry call is (event id, due time).
func TestReview3RetryKey(t *testing.T) {
	at := time.Date(2027, 1, 1, 10, 0, 0, 5, time.UTC)
	if k := room4meetingus.RetryKey("ab12", at); k != "ab12-1798797600000000005" ||
		k != room4meetingus.RetryKey("ab12", at.In(time.FixedZone("x", 3600))) || k == room4meetingus.RetryKey("ab12", at.Add(1)) {
		t.Fatal(k)
	}
}

// Q1 / R3-m1: two devices retired by two omissions that the provider later
// shows again are flagged retired_live (manual) and make the room unsafe to
// record, in both duplicate-user modes.
func TestReview3DoubleOmissionReappears(t *testing.T) {
	for _, dup := range []dailyfake.DuplicateBehaviour{dailyfake.DuplicateRefused, dailyfake.DuplicateDisplaces} {
		e := newEnv(t, dailyfake.WithDuplicateUserBehaviour(dup))
		e.clk.Add(5 * time.Minute)
		ra := e.admitted("u1", 1)
		sa, err := e.fake.Join(e.roomName(), ra.Credential.Reveal())
		if err != nil {
			t.Fatal(err)
		}
		rb := e.admitted("u1", 2)
		sb, err := e.fake.Join(e.roomName(), rb.Credential.Reveal())
		if err != nil {
			t.Fatal(err)
		}
		e.deliverAll()
		e.clk.Add(2 * time.Minute)
		empty := dailyfake.Fault{Status: 200, Body: `{"total_count":0,"data":[]}`}
		path := "/v1/rooms/" + e.roomName() + "/presence"
		e.fake.Inject("GET", path, empty)
		if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 0 || err != nil {
			t.Fatal(n, err)
		}
		e.clk.Add(room4meetingus.DefaultConfirmInterval)
		e.fake.Inject("GET", path, empty)
		if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 2 || err != nil {
			t.Fatal(n, err)
		}
		if g := e.gate(); len(g.Connections) != 0 || g.RecordingUnsafe() {
			t.Fatal(g.Connections, g.LiveSuperseded)
		}
		if r := e.enter("u1", 3); r.Outcome == room4meetingus.OutcomeAdmitted {
			_, _ = e.fake.Join(e.roomName(), r.Credential.Reveal())
		}
		e.deliverAll()
		e.clk.Add(room4meetingus.DefaultReadbackInterval)
		_, _ = e.svc.RetireCredentials(e.ctx, loc, 1) // an honest readback shows the old devices again
		e.clk.Add(30 * time.Second)
		_ = e.fake.Leave(sa)
		e.deliverAll()
		fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
		retiredLive := Gap{Code: room4meetingus.AnomalyRetiredLive, Class: room4meetingus.GapManual, ContactID: "c-u1"}
		if g := e.gate(); !g.RecordingUnsafe() || !slices.Contains(fs.Gaps, retiredLive) {
			t.Fatalf("dup=%d: %v %+v", dup, g.LiveSuperseded, fs.Gaps)
		}
		// R3-m2: still unsafe while a readback shows device B; once B has
		// left, two clean readbacks ConfirmInterval apart resolve it (the
		// gap stays)
		e.clk.Add(room4meetingus.DefaultReadbackInterval)
		_, _ = e.svc.RetireCredentials(e.ctx, loc, 1)
		if g := e.gate(); !g.RecordingUnsafe() {
			t.Fatal("B is still shown")
		}
		_ = e.fake.Leave(sb)
		e.deliverAll()
		for range 2 {
			e.clk.Add(room4meetingus.DefaultConfirmInterval)
			_, _ = e.svc.RetireCredentials(e.ctx, loc, 1)
		}
		fs, _ = e.feed.ConnectionFacts(e.ctx, loc, 1)
		if g := e.gate(); g.RecordingUnsafe() || !slices.Contains(fs.Gaps, retiredLive) {
			t.Fatalf("dup=%d: resolved %v %+v", dup, g.LiveSuperseded, fs.Gaps)
		}
	}
}

// R3-m2: a superseded device shown live keeps the room unsafe to record
// until, after it left, two clean readbacks ConfirmInterval apart show only
// allowed devices; superseded_live stays a gap of the facts.
func TestReview3SupersededLiveResolves(t *testing.T) {
	e := newEnv(t)
	e.clk.Add(5 * time.Minute)
	ra := e.admitted("u1", 1)
	sa, err := e.fake.Join(e.roomName(), ra.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	rb := e.admitted("u1", 2)
	if _, err := e.fake.Join(e.roomName(), rb.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	e.deliverAll()
	e.clk.Add(2*time.Minute + 10*time.Second)
	e.fake.Inject("GET", "/v1/rooms/"+e.roomName()+"/presence", dailyfake.Fault{Status: 200, Body: `{"total_count":0,"data":[]}`})
	if r := e.enter("u1", 3); r.Outcome != room4meetingus.OutcomeAdmitted {
		t.Fatalf("%+v", r)
	}
	e.clk.Add(room4meetingus.DefaultReadbackInterval)
	_, _ = e.svc.RetireCredentials(e.ctx, loc, 1) // shows A, superseded
	if !e.gate().RecordingUnsafe() {
		t.Fatal("A shown")
	}
	// one clean readback is not enough
	_ = e.fake.Leave(sa)
	e.deliverAll()
	e.clk.Add(room4meetingus.DefaultConfirmInterval)
	_, _ = e.svc.RetireCredentials(e.ctx, loc, 1)
	if !e.gate().RecordingUnsafe() {
		t.Fatal("one clean readback")
	}
	e.clk.Add(room4meetingus.DefaultConfirmInterval)
	_, _ = e.svc.RetireCredentials(e.ctx, loc, 1)
	fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
	if g := e.gate(); g.RecordingUnsafe() || !slices.Contains(fs.Gaps, Gap{Code: room4meetingus.AnomalySupersededLive,
		Class: room4meetingus.GapManual, ContactID: "c-u1"}) {
		t.Fatalf("%v %+v", g.LiveSuperseded, fs.Gaps)
	}
}

// Q3 / R3-m2: 70 crash/rejoin cycles where every device really leaves and
// only the leave webhook is lost: superseded credentials retire, their
// supersessions are dropped, and nothing is flagged superseded_live.
func TestReview3ManyCyclesNoFalseSupersededLive(t *testing.T) {
	e := newEnvSpan(t, 2*time.Hour)
	e.clk.Add(5 * time.Minute)
	n := 1
	for cycle := range 70 {
		start := e.clk.Now()
		var res room4meetingus.EnterResult
		for {
			res = e.enter("u1", n)
			n++
			if res.Outcome == room4meetingus.OutcomeAdmitted {
				break
			}
			if res.Reason != c.ReasonCheckingDevices && res.Reason != c.ReasonTooManyDevices {
				t.Fatalf("cycle %d: %+v", cycle, res)
			}
			e.clk.Add(5 * time.Second)
			if e.clk.Now().Sub(start) > 10*time.Minute {
				t.Fatalf("cycle %d never admitted: %+v", cycle, res)
			}
		}
		sid, err := e.fake.Join(e.roomName(), res.Credential.Reveal())
		if err != nil {
			t.Fatal(cycle, err)
		}
		e.deliverAll()
		e.clk.Add(10 * time.Second)
		_ = e.fake.Leave(sid)
		e.fake.TakeWebhooks() // the leave is lost
	}
	g := e.gate()
	d, _ := e.connections(e.admission("u1", 1).Alias)
	fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
	for _, gp := range fs.Gaps {
		if gp.Class == room4meetingus.GapManual {
			t.Fatalf("manual gap %+v", gp)
		}
	}
	if g.RecordingUnsafe() || len(d.Supersessions) > 4 || len(g.Credentials) > 4 {
		t.Fatalf("unsafe=%v supersessions=%d credentials=%d", g.RecordingUnsafe(), len(d.Supersessions), len(g.Credentials))
	}
}
