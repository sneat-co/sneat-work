package room4meetingus

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func (e *env) state(uid string) StateResult {
	e.t.Helper()
	res, err := e.svc.State(e.ctx, StateRequest{UserID: uid, Location: loc})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func TestStateLabels(t *testing.T) {
	e := newEnv(t)
	// before opening: the instant, no label, nothing allocated, no provider call
	e.clk.Set(tStart.Add(-6 * time.Minute))
	if s := e.state("u1"); s.Open || s.Label != LabelNone || s.Reason != c.ReasonOpensLater || s.OpensAt != tStart.Add(-5*time.Minute) ||
		s.StartsAt != tStart || s.ClosesAt != tStart.Add(30*time.Minute) {
		t.Fatalf("%+v", s)
	}
	e.assertNothingAllocated()
	// open, no room yet: Start, no readback
	e.clk.Set(tStart.Add(-5 * time.Minute))
	if s := e.state("u1"); !s.Open || s.Label != LabelStart || s.Present != 0 || !s.PresenceKnown || e.tr.presences.Load() != 0 {
		t.Fatalf("%+v", s)
	}
	e.assertNothingAllocated()
	// room exists, nobody connected: Start after one readback
	res := e.mustAdmit("u1", 1)
	if s := e.state("u2"); s.Label != LabelStart || e.tr.presences.Load() != 1 {
		t.Fatalf("%+v", s)
	}
	// someone joins: the cached answer holds until the TTL passes
	g := e.gate(1)
	if _, err := e.fake.Join(g.RoomName, res.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	e.clk.Add(DefaultPresenceTTL - time.Second)
	if s := e.state("u2"); s.Label != LabelStart || e.tr.presences.Load() != 1 {
		t.Fatalf("%+v", s)
	}
	e.clk.Add(time.Second)
	if s := e.state("u2"); s.Label != LabelJoin || s.Present != 1 || e.tr.presences.Load() != 2 {
		t.Fatalf("%+v", s)
	}
	// a failed readback says Join (both labels invoke the same admission)
	e.clk.Add(DefaultPresenceTTL)
	e.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
	if s := e.state("u2"); s.Label != LabelJoin || s.PresenceKnown {
		t.Fatalf("%+v", s)
	}
	// after the end: ended, no label
	e.clk.Set(tStart.Add(20 * time.Minute))
	if s := e.state("u2"); s.Open || s.Reason != c.ReasonEnded || s.Label != LabelNone {
		t.Fatalf("%+v", s)
	}
}

func TestStateIsUniformForNonMembers(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.auth.Set(c.EntryDecision{Reason: c.ReasonNotFound}, nil)
	before := e.tr.presences.Load()
	s := e.state("stranger")
	if s != notFound() || e.tr.presences.Load() != before {
		t.Fatalf("%+v", s)
	}
	// a decision for another space is not_found too
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.SpaceID = "space2"
		return d, nil
	})
	if s := e.state("u1"); s != notFound() {
		t.Fatalf("%+v", s)
	}
	// and so is an unbound product
	if s, err := e.svc.State(e.ctx, StateRequest{UserID: "u1", Location: Location{Product: "other", SpaceID: space, MeetingID: meetingID}}); err != nil || s != notFound() {
		t.Fatal(s, err)
	}
	if _, err := e.svc.State(e.ctx, StateRequest{Location: loc}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := e.svc.State(e.ctx, StateRequest{UserID: "u1"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	// a policy refusal other than not_found keeps the times, a service one does not
	e.auth.Set(c.EntryDecision{Reason: c.ReasonNotBooked}, nil)
	if s := e.state("u1"); s.Reason != c.ReasonNotBooked || s.Label != LabelNone {
		t.Fatalf("%+v", s)
	}
	e.auth.Set(c.EntryDecision{}, errors.New("down"))
	if s := e.state("u1"); s.Reason != c.ReasonAuthorityUnavailable || s.Class != c.ClassService || !s.OpensAt.IsZero() {
		t.Fatalf("%+v", s)
	}
}

func TestStateStorageFailures(t *testing.T) {
	e := newEnv(t)
	e.db.fault = failNth("read", "rooms/commitius~sess1$", 1)
	if s := e.state("u1"); s.Reason != c.ReasonStorageUnavailable || s.Label != LabelNone {
		t.Fatalf("%+v", s)
	}
	e.db.fault = nil
	// a room without its gate
	e.put(RoomKey(loc), &RoomRecord{CurrentEpoch: 1})
	if s := e.state("u1"); s.Reason != c.ReasonStorageUnavailable {
		t.Fatalf("%+v", s)
	}
	// no database in the context
	if s, err := e.svc.State(noDB(), StateRequest{UserID: "u1", Location: loc}); err != nil || s.Reason != c.ReasonStorageUnavailable {
		t.Fatal(s, err)
	}
}

func TestStatePresenceSingleFlight(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.tr.presenceHook = func() {
		once.Do(func() { close(started) })
		<-release
	}
	const n = 8
	var wg sync.WaitGroup
	results := make([]StateResult, n)
	wg.Add(1)
	go func() { defer wg.Done(); results[0] = e.state("u1") }()
	<-started
	for i := 1; i < n; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); results[i] = e.state("u1") }(i)
	}
	time.Sleep(20 * time.Millisecond) // let the others reach the in-flight wait
	close(release)
	wg.Wait()
	if e.tr.presences.Load() != 1 {
		t.Fatal("readbacks:", e.tr.presences.Load())
	}
	for _, r := range results {
		if r != results[0] || r.Label != LabelStart {
			t.Fatalf("%+v", r)
		}
	}
	// a caller whose context ends while a readback is in flight gets "unknown"
	e.clk.Add(DefaultPresenceTTL)
	started2, release2 := make(chan struct{}), make(chan struct{})
	var once2 sync.Once
	e.tr.presenceHook = func() {
		once2.Do(func() { close(started2) })
		<-release2
	}
	done := make(chan struct{})
	go func() { defer close(done); e.state("u1") }()
	<-started2
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, known := e.svc.presence.get(ctx, e.gate(1).RoomName, e.clk.Now, DefaultPresenceTTL, e.tr); n != 0 || known {
		t.Fatal(n, known)
	}
	close(release2)
	<-done
}

func (e *env) status(uid string, n int) StatusResult {
	e.t.Helper()
	res, err := e.svc.Status(e.ctx, StatusRequest{UserID: uid, Location: loc, RequestID: rid(n)})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func TestStatus(t *testing.T) {
	e := newEnv(t)
	if s := e.status("u1", 1); s.Reason != c.ReasonNotFound || s.Attempt != "" {
		t.Fatalf("%+v", s)
	}
	// refused before any epoch: the attempt, with the opening instant
	e.clk.Set(tStart.Add(-6 * time.Minute))
	e.enter("u1", 1)
	if s := e.status("u1", 1); s.Attempt != AttemptRefusedPolicy || s.Reason != c.ReasonOpensLater || s.OpensAt != tStart.Add(-5*time.Minute) || s.Admission != "" {
		t.Fatalf("%+v", s)
	}
	// admitted
	e.clk.Set(tStart.Add(-5 * time.Minute))
	e.mustAdmit("u1", 2)
	if s := e.status("u1", 2); s.Attempt != AttemptAdmitted || s.Admission != AdmissionMinted || s.Reason != "" || s.Class != "" {
		t.Fatalf("%+v", s)
	}
	// another user's request id is indistinguishable from a missing one
	if s := e.status("u2", 2); s.Reason != c.ReasonNotFound || s.Attempt != "" {
		t.Fatalf("%+v", s)
	}
	// in flight: received + pending
	var mid StatusResult
	e.svc.hooks.afterTx1 = func() { e.svc.hooks.afterTx1 = nil; mid = e.status("u1", 3) }
	e.mustAdmit("u1", 3)
	if mid.Attempt != AttemptReceived || mid.Admission != AdmissionPending || mid.Reason != "" {
		t.Fatalf("%+v", mid)
	}
	// the admission's reason is reported when the attempt has none
	a := e.attempt("u1", 3)
	e.editAdmission("u1", 3, func(ad *AdmissionRecord) { ad.State, ad.Reason = AdmissionRevoked, c.ReasonRevokedMisconduct })
	a.State, a.Reason, a.Class = AttemptReceived, "", ""
	e.put(AttemptKey(loc, AttemptID("u1", rid(3))), &a)
	if s := e.status("u1", 3); s.Admission != AdmissionRevoked || s.Reason != c.ReasonRevokedMisconduct || s.Class != c.ClassPolicy {
		t.Fatalf("%+v", s)
	}
	// an attempt whose admission is missing
	e.deleteDoc(AdmissionKey(loc, 1, AttemptID("u1", rid(3))))
	if s := e.status("u1", 3); s.Attempt != AttemptReceived || s.Admission != "" {
		t.Fatalf("%+v", s)
	}
	// storage failures
	for _, f := range []func(string, string) error{failNth("read", "entryAttempts", 1), failNth("read", "/admissions/", 1)} {
		e.db.fault = f
		if s := e.status("u1", 2); s.Reason != c.ReasonStorageUnavailable || s.Class != c.ClassService {
			t.Fatalf("%+v", s)
		}
	}
	e.db.fault = nil
	for _, r := range []StatusRequest{{Location: loc, RequestID: rid(1)}, {UserID: "u1", RequestID: rid(1)}, {UserID: "u1", Location: loc, RequestID: "x"}} {
		if _, err := e.svc.Status(e.ctx, r); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(r, err)
		}
	}
}

func TestAuthorityReadsThroughTheTransaction(t *testing.T) {
	e := newEnv(t)
	member := record.NewKeyWithParentAndID(record.NewKeyWithID("spaces", string(space)), "members", "u1")
	e.auth.ReadThrough(member)
	e.sched.ReadThrough(member)
	e.mustAdmit("u1", 1)
	e.state("u1")
	n := 0
	e.db.mu.Lock()
	for _, k := range e.db.reads {
		if k == member.String() {
			n++
		}
	}
	e.db.mu.Unlock()
	if n < 6 { // authority + schedule in each of tx1, tx2, tx3
		t.Fatal("product reads not inside the read-write transactions:", n)
	}
	// a product read failing is a service refusal of that port
	e.db.fault = failNth("read", "members/u1", 1)
	if r := e.enter("u2", 2); r.Reason != c.ReasonAuthorityUnavailable {
		t.Fatalf("%+v", r)
	}
}
