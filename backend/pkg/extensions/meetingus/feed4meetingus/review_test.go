package feed4meetingus

// Regression tests for the adversarial review of PR 78 (probes P1-P6 ported,
// rulings M1-M3 and m1-m7 of 2026-11-13).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// recordingRetry records the retries the feed schedules.
type recordingRetry struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (r *recordingRetry) RetryEvent(_ context.Context, id string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, id+"@"+at.UTC().Format(time.RFC3339))
	return r.err
}

func (r *recordingRetry) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// P1 / m1: reports of one join instant at 0, 0.8 and 1.6 s (distinct
// provider ids) are a conflict in every delivery order.
func TestReviewConflictOrderIndependent(t *testing.T) {
	for _, offs := range [][]time.Duration{{0, 800 * time.Millisecond, 1600 * time.Millisecond},
		{1600 * time.Millisecond, 800 * time.Millisecond, 0}, {800 * time.Millisecond, 1600 * time.Millisecond, 0}} {
		e := newEnv(t)
		e.admitted("u1", 1)
		room, user := e.roomName(), e.userID("u1", 1)
		base := e.clk.Now()
		for i, off := range offs {
			e.deliver(e.signed(join(fmt.Sprintf("j%d", i), room, user, "s1", base.Add(off)).body()))
			e.deliver(e.signed(leave(fmt.Sprintf("l%d", i), room, user, "s1", base.Add(off), time.Minute).body()))
		}
		fs, err := e.feed.ConnectionFacts(e.ctx, loc, 1)
		if err != nil || fs.Complete || !slices.Contains(fs.Gaps, Gap{Code: room4meetingus.GapConflict, Class: room4meetingus.GapManual, ContactID: "c-u1"}) {
			t.Fatalf("%v: %+v %v", offs, fs.Gaps, err)
		}
	}
}

// P2 / M1: five sessions of one slot, all joins then all leaves, or
// interleaved: no unresolved marker, re-entry admitted, complete once all left.
func TestReviewUnresolvedMarkerLockout(t *testing.T) {
	run := func(interleave bool) string {
		e := newEnv(t)
		e.admitted("u1", 1)
		room, user := e.roomName(), e.userID("u1", 1)
		base := e.clk.Now()
		var joins, leaves [][]byte
		for i := range 5 {
			s := fmt.Sprintf("tab%d", i)
			joins = append(joins, join("j"+s, room, user, s, base.Add(time.Duration(i)*time.Second)).body())
			leaves = append(leaves, leave("l"+s, room, user, s, base.Add(time.Duration(i)*time.Second), 2*time.Minute).body())
		}
		var order [][]byte
		if interleave {
			for i := range joins {
				order = append(order, joins[i], leaves[i])
			}
		} else {
			order = append(append(order, joins...), leaves...)
		}
		for _, b := range order {
			e.deliver(e.signed(b))
		}
		g := e.gate()
		e.clk.Add(5 * time.Minute)
		res := e.enter("u1", 9)
		e.clk.Add(2 * time.Hour)
		_, complete, _ := e.feed.Connections(e.ctx, loc, 1)
		return fmt.Sprintf("unresolved=%v markers=%d entry=%s complete=%v", g.HasUnresolvedConnections(), len(g.Connections), res.Outcome, complete)
	}
	a, b := run(false), run(true)
	if a != b || a != "unresolved=false markers=0 entry=admitted complete=true" {
		t.Fatalf("%s / %s", a, b)
	}
}

// P3 / M1 / m3: two devices whose leaves are lost: re-entry is admitted
// after a fresh readback; meanwhile the open sessions keep the facts
// incomplete (self-healing).
func TestReviewLostLeaveLockout(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	room := e.roomName()
	e.deliver(e.signed(join("ja", room, e.userID("u1", 1), "sa", e.clk.Now()).body()))
	e.clk.Add(2 * time.Minute)
	e.admitted("u1", 2)
	e.deliver(e.signed(join("jb", room, e.userID("u1", 2), "sb", e.clk.Now()).body()))
	e.clk.Add(3 * time.Minute)
	fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
	if fs.Complete || !slices.Contains(fs.Gaps, Gap{Code: GapOpenSession, Class: room4meetingus.GapSelfHealing, ContactID: "c-u1"}) {
		t.Fatalf("%+v", fs)
	}
	res := e.enter("u1", 3)
	var att room4meetingus.AttemptRecord
	e.get(room4meetingus.AttemptKey(room4meetingus.AttemptID("u1", "request-000000000003")), &att)
	if res.Outcome != room4meetingus.OutcomeAdmitted || att.State != room4meetingus.AttemptAdmitted {
		t.Fatalf("%+v %+v", res, att)
	}
	// one readback settles nothing: still open sessions; a second one
	// ConfirmInterval later shows them ended: lost leaves (settleable)
	fs, _ = e.feed.ConnectionFacts(e.ctx, loc, 1)
	if slices.ContainsFunc(fs.Gaps, func(g Gap) bool { return g.Code == room4meetingus.GapLostLeave }) {
		t.Fatalf("%+v", fs.Gaps)
	}
	e.clk.Add(room4meetingus.DefaultConfirmInterval)
	if _, err := e.svc.RetireCredentials(e.ctx, loc, 1); err != nil {
		t.Fatal(err)
	}
	fs, _ = e.feed.ConnectionFacts(e.ctx, loc, 1)
	if !slices.Contains(fs.Gaps, Gap{Code: room4meetingus.GapLostLeave, Class: room4meetingus.GapSettleable, ContactID: "c-u1"}) {
		t.Fatalf("%+v", fs.Gaps)
	}
	// a readback that fails is a service refusal (counts toward review)
	e2 := newEnv(t)
	e2.admitted("u1", 1)
	e2.admitted("u1", 2)
	e2.deliver(e2.signed(join("ja", e2.roomName(), e2.userID("u1", 1), "sa", e2.clk.Now()).body()))
	e2.deliver(e2.signed(join("jb", e2.roomName(), e2.userID("u1", 2), "sb", e2.clk.Now()).body()))
	e2.clk.Add(2 * time.Minute)
	e2.fake.Inject("GET", "/v1/rooms/"+e2.roomName()+"/presence", dailyfake.Fault{Status: 503})
	if r := e2.enter("u1", 3); r.Reason != c.ReasonPresenceUnavailable || r.Class != c.ClassService {
		t.Fatalf("%+v", r)
	}
}

// P4 / m2: a re-spaced copy of a signed id-less body is the same event.
func TestReviewWhitespaceCanonicalDedup(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	room := e.roomName()
	body := []byte(fmt.Sprintf(`{"version":"1.0.0","type":"transcript.started","event_ts":%d,"payload":{"room":%q}}`, e.clk.Now().Unix(), room))
	w := e.signed(body)
	r1 := e.deliver(w)
	spaced := []byte(strings.Replace(string(body), `,"payload"`, ` , "payload"`, 1))
	r2, err := e.feed.Ingest(e.ctx, spaced, w.Header)
	if err != nil || r1.Outcome != OutcomeStored || r2.Outcome != OutcomeDuplicate || r1.EventID != r2.EventID {
		t.Fatalf("%+v %+v %v", r1, r2, err)
	}
	if canonicalBody([]byte("not json")) == nil || string(canonicalBody([]byte("not json"))) != "not json" {
		t.Fatal("non-JSON body changed")
	}
}

// P5: twelve people joining in the same second: every event ends processed
// (a sweeper pass finishes what a conflicting transaction deferred). Run with -count=30.
func TestReviewGateContention(t *testing.T) {
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	var users []string
	for i := range 12 {
		uid := fmt.Sprintf("u%d", i)
		e.admitted(uid, i+1)
		users = append(users, e.userID(uid, i+1))
	}
	room := e.roomName()
	at := e.clk.Now()
	var wg sync.WaitGroup
	for i, u := range users {
		w := e.signed(join(fmt.Sprintf("j%d", i), room, u, fmt.Sprintf("s%d", i), at).body())
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.feed.Ingest(e.ctx, w.Body, w.Header); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	ids, _, err := e.feed.ListUnprocessed(e.ctx, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids { // nothing is left pending without a scheduled retry
		if !slices.ContainsFunc(retry.all(), func(c string) bool { return strings.HasPrefix(c, id+"@") }) {
			t.Fatal("pending without a retry:", id)
		}
		if _, err := e.feed.Process(e.ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	conns, _, _ := e.feed.Connections(e.ctx, loc, 1)
	if len(conns) != 12 {
		t.Fatal(len(conns))
	}
}

// P6 / M2: unmatched events back off and expire; the queue is ordered by
// receipt and paged with a cursor, so they never starve a real event.
func TestReviewUnmatchedBackoffAndExpiry(t *testing.T) {
	e := newEnv(t)
	retry := &recordingRetry{}
	e.feed.cf.Retry = retry
	e.admitted("u1", 1)
	const k = 30
	for i := range k {
		other := "grpt-" + strings.Repeat(string(rune('A'+i%26)), 39) + fmt.Sprint(i%10)
		e.deliver(e.signed(join(fmt.Sprintf("x%d", i), other, e.userID("u1", 1), "s", e.clk.Now()).body()))
	}
	if n := len(retry.all()); n != k {
		t.Fatal("unmatched retries scheduled:", n)
	}
	// one real event whose in-line processing failed: acknowledged, retry scheduled
	e.clk.Add(time.Second)
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "roomLocators") {
			return errFault
		}
		return nil
	})
	real := e.deliver(e.signed(join("real", e.roomName(), e.userID("u1", 1), "sr", e.clk.Now()).body()))
	e.db.setFault(nil)
	if real.Outcome != OutcomeStored || real.State != StateReceived ||
		retry.all()[k] != real.EventID+"@"+failureRetryAt(e.clk.Now(), e.clk.Now()).UTC().Format(time.RFC3339) {
		t.Fatalf("%+v %v", real, retry.all()[k:])
	}
	// pages of 10 in receipt order reach the real event; unmatched events are not due, so not rewritten
	sweep := func() (seen []string) {
		cursor := ""
		for {
			ids, next, err := e.feed.ListUnprocessed(e.ctx, cursor, 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				if _, err := e.feed.Process(e.ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			seen = append(seen, ids...)
			if next == "" {
				return seen
			}
			cursor = next
		}
	}
	seen := sweep()
	if len(seen) != k+1 || seen[k] != real.EventID || e.inbox(real.EventID).State != StateProcessed {
		t.Fatalf("%d %v", len(seen), e.inbox(real.EventID).State)
	}
	first, _, _ := e.feed.ListUnprocessed(e.ctx, "", 1)
	if e.inbox(first[0]).Attempts != 1 {
		t.Fatal("an unmatched event retried before its backoff")
	}
	// backoff: 1 min, 2 min, 4 min ... capped at 1 h
	for _, d := range []time.Duration{time.Minute, 2 * time.Minute} {
		e.clk.Add(d)
		sweep()
	}
	if rec := e.inbox(first[0]); rec.Attempts != 3 || !rec.NextAttemptAt.Equal(e.clk.Now().Add(4*time.Minute)) {
		t.Fatalf("%+v", rec)
	}
	// the retention horizon caps the backoff and then expires the event: kept, flagged, no longer pending
	e.clk.Add(e.inbox(first[0]).ReceivedAt.Add(DefaultUnmatchedRetention - 5*time.Minute).Sub(e.clk.Now()))
	sweep() // the 4th attempt's 8 min backoff would pass the horizon
	if rec := e.inbox(first[0]); rec.State != StateUnmatched || !rec.NextAttemptAt.Equal(rec.ReceivedAt.Add(DefaultUnmatchedRetention)) {
		t.Fatalf("%+v", rec)
	}
	e.clk.Add(time.Hour)
	sweep()
	rec := e.inbox(first[0])
	if rec.State != StateExpiredUnmatched || rec.Pending || rec.Queue != "" || rec.BlocksRoom == "" {
		t.Fatalf("%+v", rec)
	}
	if ids, _, _ := e.feed.ListUnprocessed(e.ctx, "", 100); len(ids) != 0 {
		t.Fatal(ids)
	}
	if st, err := e.feed.Process(e.ctx, first[0]); err != nil || st != StateExpiredUnmatched {
		t.Fatal(st, err)
	}
	for _, n := range []int{1, 7, 8, 100} {
		if d := retryDelay(n); d > maxRetryDelay || (n == 1 && d != firstRetry) || (n >= 7 && d != maxRetryDelay) {
			t.Fatal(n, d)
		}
	}
}

// M3: an expired unmatched event of the room (an unknown identity) is a
// manual, room-wide gap: every participant is incomplete.
func TestReviewExpiredUnmatchedIsManualRoomGap(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	room := e.roomName()
	r := e.deliver(e.signed(join("who", room, strings.Repeat("Z", 32)+"-1", "s1", e.clk.Now()).body()))
	fs, _ := e.feed.ConnectionFacts(e.ctx, loc, 1)
	if !slices.Equal(fs.Gaps, []Gap{{Code: GapUnmatched, Class: room4meetingus.GapSelfHealing, EventID: r.EventID}}) || fs.Participants["c-u1"] {
		t.Fatalf("%+v", fs)
	}
	e.clk.Add(DefaultUnmatchedRetention)
	if st, _ := e.feed.Process(e.ctx, r.EventID); st != StateExpiredUnmatched {
		t.Fatal(st)
	}
	fs, _ = e.feed.ConnectionFacts(e.ctx, loc, 1)
	if !slices.Equal(fs.Gaps, []Gap{{Code: GapExpiredUnmatched, Class: room4meetingus.GapManual, EventID: r.EventID}}) || fs.Participants["c-u1"] {
		t.Fatalf("%+v", fs)
	}
	// a participant's own pending event is that participant's gap only
	e2 := newEnv(t)
	e2.admitted("u1", 1)
	e2.admitted("u2", 1)
	e2.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "roomLocators") {
			return errFault
		}
		return nil
	})
	p := e2.deliver(e2.signed(join("p", e2.roomName(), e2.userID("u1", 1), "s1", e2.clk.Now()).body()))
	e2.db.setFault(nil)
	fs, _ = e2.feed.ConnectionFacts(e2.ctx, loc, 1)
	if !slices.Equal(fs.Gaps, []Gap{{Code: GapPending, Class: room4meetingus.GapSelfHealing, ContactID: "c-u1", EventID: p.EventID}}) ||
		fs.Participants["c-u1"] || !fs.Participants["c-u2"] {
		t.Fatalf("%+v", fs)
	}
}

// More blocking events than one read lists: a room-wide backlog gap.
func TestReviewBacklogGap(t *testing.T) {
	s := snapshot{gate: room4meetingus.GateRecord{Participants: []room4meetingus.ParticipantEntry{{Alias: "a", ContactID: "c-a"}}}}
	for i := range maxBlockingRead + 1 {
		s.blocking = append(s.blocking, inboxRow{ID: fmt.Sprint(i), Rec: InboxRecord{State: StateReceived}})
	}
	s.blocking = append(s.blocking[:1], inboxRow{ID: "odd", Rec: InboxRecord{State: StateProcessed}})
	s.blocking = append(s.blocking, make([]inboxRow, maxBlockingRead)...)
	fs := s.facts(time.Unix(0, 0), time.Minute, DefaultUnmatchedRetention)
	if fs.Complete || fs.Participants["c-a"] || !slices.ContainsFunc(fs.Gaps, func(g Gap) bool { return g.Code == GapBacklog }) ||
		!slices.ContainsFunc(fs.Gaps, func(g Gap) bool { return g.Code == GapMalformed && g.EventID == "odd" }) {
		t.Fatalf("%+v", fs.Gaps)
	}
	for code, want := range map[string]room4meetingus.GapClass{GapPending: room4meetingus.GapSelfHealing, GapUnmatched: room4meetingus.GapSelfHealing,
		GapOpenSession: room4meetingus.GapSelfHealing, GapBacklog: room4meetingus.GapSelfHealing, GapExpiredUnmatched: room4meetingus.GapManual,
		GapMalformed: room4meetingus.GapManual, room4meetingus.GapLostLeave: room4meetingus.GapSettleable,
		room4meetingus.AnomalyJoinUnattributed: room4meetingus.GapManual} {
		if GapClassOf(code) != want {
			t.Fatal(code)
		}
	}
}

// M2: a Retry port that fails is logged, and the default port logs an ERROR.
func TestReviewRetryPortFailures(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	e.feed.cf.Retry = &recordingRetry{err: errors.New("queue down")}
	e.deliver(e.signed(join("x", "grpt-"+strings.Repeat("Q", 40), e.userID("u1", 1), "s", e.clk.Now()).body()))
	if !strings.Contains(logs.all(), "retry not scheduled") {
		t.Fatal(logs.all())
	}
	if err := (logRetry{}).RetryEvent(e.ctx, "id", e.clk.Now()); err != nil || !strings.Contains(logs.all(), "no retry bound") {
		t.Fatal(err)
	}
	cfg := e.feed.cf
	cfg.UnmatchedRetention = time.Minute
	if _, err := New(cfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
	cfg.UnmatchedRetention, cfg.Retry = 0, nil
	if f, err := New(cfg); err != nil || f.cf.UnmatchedRetention != DefaultUnmatchedRetention {
		t.Fatal(err)
	}
}
