package room4meetingus

// Regression tests for the PR 77 security review (B1, M1-M3, minors), ported
// from its probes (probe_review_test.go, P1-P8).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func (e *env) ctxDB() context.Context { return facade.WithSneatDB(context.Background(), ctxDB{e.db}) }

// writtenUnder counts committed documents whose path starts with prefix.
func (e *env) writtenUnder(prefix string) int {
	n := 0
	for _, line := range strings.Split(e.db.writtenJSON(), "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

// P1 / P1': a non-member dropping the connection while the authority answers.
func TestB1NonMemberIntentCompletesAfterDisconnect(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(e.ctxDB())
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		cancel() // the client disconnects while the authority is being asked
		return c.EntryDecision{Reason: c.ReasonNotFound}, nil
	})
	res, err := e.svc.Enter(ctx, EnterRequest{UserID: "intruder", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
	if err != nil || res.Reason != c.ReasonNotFound {
		t.Fatal(res, err)
	}
	att := e.attempt("intruder", 1)
	if att.State != AttemptRefusedPolicy || !att.ReviewExcluded || att.MeetingID != meetingID {
		t.Fatalf("%+v", att)
	}
	// the intent is under the neutral path, nothing under any space
	if e.writtenUnder("spaces/") != 0 || e.writtenUnder("ext/meetingus/entryAttempts/intruder~") != 2 {
		t.Fatal(e.db.writtenJSON())
	}
	e.assertNothingAllocated()
}

// P1b / P1b': a member cancelling after tx1, 50 times.
func TestB1MemberEntryCompletesAfterDisconnect(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u2", 999)
	base := e.ctxDB()
	admitted := 0
	for i := 0; i < 50; i++ {
		ctx, cancel := context.WithCancel(base)
		e.svc.hooks.afterTx1 = cancel
		e.tr.ensureHook = func() {
			if err := e.tr.ensureCtx.Load().(context.Context).Err(); err != nil {
				t.Error("provider called on a cancelled context")
			}
		}
		res, err := e.svc.Enter(ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(i), Role: c.RoleParticipant})
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome == OutcomeAdmitted {
			admitted++
		} else if res.Reason != c.ReasonCheckingDevices { // nobody joined: unexpired credentials are undecided
			t.Fatalf("%d: %+v", i, res)
		}
		if a := e.attempt("u1", i); !a.terminal() {
			t.Fatalf("%d left %s", i, a.State)
		}
	}
	g := e.gate(1)
	if admitted != 2 || len(g.OpenAdmissions) != 0 || g.activeCredentials("u1") != 2 {
		t.Fatal(admitted, g.OpenAdmissions, g.Credentials)
	}
	// the work context is detached but bounded
	if dl, ok := e.tr.ensureCtx.Load().(context.Context).Deadline(); !ok || dl.IsZero() {
		t.Fatal("work context not bounded", dl, ok)
	}
	// u1 can still enter with a fresh request once a slot frees
	e.clk.Add(reuseAfter)
	if r := e.enter("u1", 1000); r.Outcome != OutcomeAdmitted {
		t.Fatalf("%+v", r)
	}
}

func TestB1CancelledBeforeTheIntent(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(e.ctxDB())
	cancel()
	// r2 M2: the intent is written detached, so even an already-cancelled
	// request completes, and no intent recovery is started
	res, err := e.svc.Enter(ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
	if err != nil || res.Outcome != OutcomeAdmitted || len(e.rec.calls) != 0 || e.attempt("u1", 1).State != AttemptAdmitted {
		t.Fatal(res, err, e.rec.calls)
	}
}

// P2: retired credentials leave the gate.
func TestB1CredentialLedgerIsCompacted(t *testing.T) {
	e := newEnv(t)
	n := 0
	const cycles = 15
	for cycle := 0; cycle < cycles; cycle++ {
		e.mustAdmit("u1", n)
		n++
		e.mustAdmit("u1", n)
		n++
		e.clk.Add(reuseAfter)
	}
	g := e.gate(1)
	b, _ := json.Marshal(g)
	// each entry's readback confirms the credentials two cycles back; the
	// last cycle's are active and the one before is superseded, not retired
	if len(g.Credentials) != 4 || g.RetiredCount != 2*cycles-4 || len(b) > 4096 {
		t.Fatalf("credentials=%d retired=%d gate=%dB", len(g.Credentials), g.RetiredCount, len(b))
	}
	for i := 0; i < 2*cycles-4; i++ {
		if l, ok := e.logged("u1", i); !ok || l.RetiredBy != retiredReadback {
			t.Fatal(i, l)
		}
	}
}

func TestB1ExpiredOpenAdmissionsArePruned(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u2", 1)
	e.editGate(func(g *GateRecord) {
		g.OpenAdmissions = append(g.OpenAdmissions, OpenAdmissionEntry{AdmissionID: "ghost~" + rid(9), UserID: "ghost", Deadline: e.clk.Now()},
			OpenAdmissionEntry{AdmissionID: "live~" + rid(9), UserID: "live", Deadline: e.clk.Now().Add(time.Second)})
	})
	e.mustAdmit("u1", 2)
	g := e.gate(1)
	if len(g.OpenAdmissions) != 1 || g.OpenAdmissions[0].UserID != "live" || g.ExpiredOpenCount != 1 {
		t.Fatal(g.OpenAdmissions, g.ExpiredOpenCount)
	}
}

func fill(g *GateRecord, n int) {
	for i := 0; i < n; i++ {
		g.Participants = append(g.Participants, ParticipantEntry{UserID: fmt.Sprintf("p%d", i), Alias: fmt.Sprintf("a%d", i)})
	}
}

func TestB1GateCapRefusesRoomBusy(t *testing.T) {
	// at tx1: one more open admission would pass the cap
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.editGate(func(g *GateRecord) { fill(g, MaxGateEntries-g.entries()) })
	if r := e.enter("u2", 2); r.Reason != c.ReasonRoomBusy || r.Class != c.ClassService || r.Attempt != AttemptRefusedService ||
		e.has(AdmissionKey(loc, 1, AttemptID("u2", rid(2)))) {
		t.Fatalf("%+v", r)
	}
	// at tx2: a new participant plus a credential, minus the open admission
	e2 := newEnv(t)
	e2.mustAdmit("u1", 1)
	e2.svc.hooks.afterProvider = func() { e2.editGate(func(g *GateRecord) { fill(g, MaxGateEntries-g.entries()) }) }
	if r := e2.enter("u2", 2); r.Reason != c.ReasonRoomBusy || e2.admission("u2", 2).State != AdmissionFailed || e2.tr.tokens.Load() != 1 {
		t.Fatalf("%+v", r)
	}
	// a known participant's second device still fits when the gate is one below the cap
	e3 := newEnv(t)
	e3.mustAdmit("u1", 1)
	e3.svc.hooks.afterProvider = func() { e3.editGate(func(g *GateRecord) { fill(g, MaxGateEntries-g.entries()) }) }
	e3.mustAdmit("u1", 2)
}

// TestB1GateSizeAtCap: at MaxGateEntries entries of the largest kind, with
// every field at its maximum length, the gate stays far below 1 MiB.
func TestB1GateSizeAtCap(t *testing.T) {
	long := func(ch string, n int) string { return strings.Repeat(ch, n) }
	uid, adm := long("u", 128), long("u", 128)+"~"+long("r", 64)
	at := tStart
	g := GateRecord{Epoch: 1, MeetingKey: long("k", 400), Product: long("p", 32), SpaceID: long("s", 128), MeetingID: long("m", 128),
		OccurrenceRevision: long("v", 128), Account: long("a", 64), Mode: "live", RoomName: long("n", 45), State: GateOpen,
		Provider: ProviderRecord{State: ProviderReady, ClaimID: long("c", 24), URL: "https://" + long("h", 200) + "/" + long("n", 45)}}
	sizes := map[string]int{}
	kinds := map[string]func(*GateRecord){
		"participants": func(g *GateRecord) {
			for i := 0; i < MaxGateEntries; i++ {
				g.Participants = append(g.Participants, ParticipantEntry{UserID: uid, Alias: long("a", 32), ContactID: long("c", 128),
					Kind: "mentor", FirstAdmissionID: adm})
			}
		},
		"credentials": func(g *GateRecord) {
			for i := 0; i < MaxGateEntries; i++ {
				g.Credentials = append(g.Credentials, CredentialEntry{AdmissionID: adm, UserID: uid, Alias: long("a", 32), Slot: 99,
					PlannedAt: at, PlannedExpiry: at, ActualExpiry: &at})
			}
		},
		"open": func(g *GateRecord) {
			for i := 0; i < MaxGateEntries; i++ {
				g.OpenAdmissions = append(g.OpenAdmissions, OpenAdmissionEntry{AdmissionID: adm, UserID: uid, Deadline: at})
			}
		},
		"connections": func(g *GateRecord) {
			for i := 0; i < MaxGateEntries; i++ {
				g.Connections = append(g.Connections, ConnectionEntry{SessionID: long("s", 64), Alias: long("a", 32), Slot: 99, JoinedAt: at, LeftAt: &at})
			}
		},
	}
	for kind, f := range kinds {
		x := g
		f(&x)
		b, _ := json.Marshal(x)
		sizes[kind] = len(b)
		if len(b) > 640<<10 {
			t.Errorf("%s: %d B at the cap", kind, len(b))
		}
	}
	t.Logf("gate JSON at %d entries: %v (limit 1 MiB)", MaxGateEntries, sizes)
}

// P4: a duplicate of an in-flight request whose authority fails after the
// original was admitted never overwrites `admitted`.
type blockingAuthority struct {
	inner   c.EntryAuthority
	started chan struct{}
	release chan struct{}
	key     any
	once    sync.Once
}

func (b *blockingAuthority) AuthorizeEntry(ctx context.Context, tx c.ReadTx, q c.EntryQuery) (c.EntryDecision, error) {
	if ctx.Value(b.key) != nil {
		b.once.Do(func() { close(b.started) })
		<-b.release
		return c.EntryDecision{}, errors.New("authority down")
	}
	return b.inner.AuthorizeEntry(ctx, tx, q)
}

type dupKey struct{}

func TestM1AdmittedIsNeverOverwritten(t *testing.T) {
	e := newEnv(t)
	started, release := make(chan struct{}), make(chan struct{})
	auth := &blockingAuthority{inner: e.auth, started: started, release: release, key: dupKey{}}
	e.svc.cf.products[product] = ProductBinding{Product: product, Authority: auth, Schedule: e.sched, Meetings: meetingFactory{ext: product}}
	var dup EnterResult
	var dupErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // the duplicate reads the received attempt, then waits inside its tx1 authority call
		defer wg.Done()
		dctx := context.WithValue(e.ctx, dupKey{}, true)
		dup, dupErr = e.svc.Enter(dctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
	}()
	<-started
	orig := e.mustAdmit("u1", 1) // the original completes meanwhile
	close(release)               // now the duplicate's authority fails
	wg.Wait()
	if dupErr != nil || dup.Outcome != OutcomeAlreadyIssued || dup.Credential.Reveal() != "" {
		t.Fatalf("duplicate: %+v %v", dup, dupErr)
	}
	if a := e.attempt("u1", 1); a.State != AttemptAdmitted || orig.Outcome != OutcomeAdmitted {
		t.Fatalf("%+v", a)
	}
	if r := e.enter("u1", 1); r.Outcome != OutcomeAlreadyIssued || r.Credential.Reveal() != "" {
		t.Fatalf("replay: %+v", r)
	}
}

// flakyAuthority fails every third call.
type flakyAuthority struct {
	inner c.EntryAuthority
	n     atomic.Int32
}

func (f *flakyAuthority) AuthorizeEntry(ctx context.Context, tx c.ReadTx, q c.EntryQuery) (c.EntryDecision, error) {
	if f.n.Add(1)%3 == 0 {
		return c.EntryDecision{}, errors.New("flaky")
	}
	return f.inner.AuthorizeEntry(ctx, tx, q)
}

// TestM1ConcurrentReplaysProperty: concurrent replays of one request with a
// flaky authority never mint twice, never move a terminal attempt, and agree
// with the stored attempt afterwards.
func TestM1ConcurrentReplaysProperty(t *testing.T) {
	for round := 0; round < 12; round++ {
		e := newEnv(t)
		e.svc.cf.products[product] = ProductBinding{Product: product, Authority: &flakyAuthority{inner: e.auth}, Schedule: e.sched,
			Meetings: meetingFactory{ext: product}}
		const n = 8
		var wg sync.WaitGroup
		results := make([]EnterResult, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) { defer wg.Done(); results[i] = e.enter("u1", 1) }(i)
		}
		wg.Wait()
		admitted := 0
		for _, r := range results {
			if r.Outcome == OutcomeAdmitted {
				admitted++
			}
		}
		a := e.attempt("u1", 1)
		terminalWrites := 0
		for _, line := range strings.Split(e.db.writtenJSON(), "\n") {
			if doc, js, ok := strings.Cut(line, " "); ok && doc == AttemptKey(AttemptID("u1", rid(1))).String() {
				var w AttemptRecord
				_ = json.Unmarshal([]byte(js), &w)
				if w.terminal() {
					terminalWrites++
				}
			}
		}
		if e.tr.tokens.Load() > 1 || admitted > 1 || !a.terminal() || terminalWrites != 1 || (admitted == 1) != (a.State == AttemptAdmitted) {
			t.Fatalf("round %d: tokens=%d admitted=%d attempt=%s terminal writes=%d", round, e.tr.tokens.Load(), admitted, a.State, terminalWrites)
		}
		replay := e.enter("u1", 1)
		if a.State == AttemptAdmitted && replay.Outcome != OutcomeAlreadyIssued || a.State != AttemptAdmitted && replay.Reason != a.Reason {
			t.Fatalf("round %d: replay %+v vs %+v", round, replay, a)
		}
	}
}

func TestM1SettledAttemptPaths(t *testing.T) {
	e := newEnv(t)
	// an attempt bound to an epoch whose admission is missing reports in_progress
	e.mustAdmit("u1", 1)
	e.put(AttemptKey(AttemptID("u1", rid(2))), &AttemptRecord{UserID: "u1", Product: string(product), SpaceID: string(space),
		MeetingID: meetingID, Role: c.RoleParticipant, State: AttemptReceived, Epoch: 1, AdmissionID: AttemptID("u1", rid(2))})
	if r := e.enter("u1", 2); r.Outcome != OutcomeInProgress || e.tr.tokens.Load() != 1 {
		t.Fatalf("%+v", r)
	}
	// a request id reused for another room is invalid
	other := Location{Product: product, SpaceID: space, MeetingID: "other"}
	if _, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: other, RequestID: rid(1), Role: c.RoleParticipant}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	// and Status for it is not_found
	if s, _ := e.svc.Status(e.ctx, StatusRequest{UserID: "u1", Location: other, RequestID: rid(1)}); s.Reason != c.ReasonNotFound || s.Attempt != "" {
		t.Fatalf("%+v", s)
	}
	// a terminal attempt is never written again (the guard behind settled)
	err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		att := &AttemptRecord{State: AttemptAdmitted}
		return putAttempt(ctx, tx, att, record.NewRecordWithData(AttemptKey("x~"+rid(1)), att), AttemptRefusedService, c.ReasonStorageUnavailable, tStart)
	})
	if !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
	// conclude reports an attempt bound meanwhile, and logs a failed read
	e2 := newEnv(t)
	e2.svc.hooks.afterTx1 = func() {}
	ent := &entry{s: e2.svc, b: e2.svc.cf.products[product], req: EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant},
		loc: loc, id: AttemptID("u1", rid(1))}
	if r := ent.conclude(e2.ctx, c.ReasonStorageUnavailable); r.Reason != c.ReasonStorageUnavailable || !strings.Contains(logs.all(), "refusal not recorded") {
		t.Fatalf("missing attempt: %+v", r)
	}
	e2.mustAdmit("u1", 1)
	if r := ent.conclude(e2.ctx, c.ReasonStorageUnavailable); r.Outcome != OutcomeAlreadyIssued {
		t.Fatalf("%+v", r)
	}
}

// P3: refused entries never amplify into provider presence calls.
func TestM2RetirementReadbacksAreRateLimited(t *testing.T) {
	e := newEnv(t)
	a := e.mustAdmit("u1", 1)
	b := e.mustAdmit("u1", 2)
	g := e.gate(1)
	for _, cr := range []EnterResult{a, b} {
		if _, err := e.fake.Join(g.RoomName, cr.Credential.Reveal()); err != nil {
			t.Fatal(err)
		}
	}
	e.clk.Add(reuseAfter)
	e.confirmSlots("u1")
	before := e.tr.presences.Load()
	for i := 10; i < 110; i++ {
		// too_many_devices ends a device check and the next opens one (D1)
		if r := e.enter("u1", i); r.Reason != c.ReasonTooManyDevices && r.Reason != c.ReasonCheckingDevices {
			t.Fatalf("%+v", r)
		}
	}
	if got := e.tr.presences.Load() - before; got != 1 {
		t.Fatal("presence calls for 100 refused enters:", got)
	}
	// most of them were refused from stored state, before any admission or provider call
	if e.has(AdmissionKey(loc, 1, AttemptID("u1", rid(50)))) {
		t.Fatal("admission for a request refusable from stored state")
	}
	// after the interval one more readback is allowed
	e.clk.Add(DefaultReadbackInterval)
	e.enter("u1", 200)
	if got := e.tr.presences.Load() - before; got != 2 {
		t.Fatal(got)
	}
	// RetireCredentials is throttled per room: no provider call inside the interval
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 0 || err != nil || e.tr.presences.Load()-before != 2 {
		t.Fatal(n, err)
	}
}

func TestM2RetirementReadbackIsSingleFlight(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.clk.Add(reuseAfter)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.tr.presenceHook = func() { once.Do(func() { close(started) }); <-release }
	done := make(chan int)
	go func() { n, _ := e.svc.RetireCredentials(e.ctx, loc, 1); done <- n }()
	<-started
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	close(release)
	if n := <-done; n != 0 || e.tr.presences.Load() != 1 { // one readback never retires
		t.Fatal(n, e.tr.presences.Load())
	}
	e.clk.Add(DefaultConfirmInterval)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 1 || err != nil || e.tr.presences.Load() != 2 {
		t.Fatal(n, err)
	}
	// the limiter evicts idle keys once it holds many
	l := newReadbackLimiter()
	for i := 0; i <= maxIdleBuckets; i++ {
		rel, _ := l.acquire(tStart, time.Second, fmt.Sprint(i))
		rel()
	}
	if _, ok := l.acquire(tStart.Add(time.Second), time.Second, "new"); !ok || len(l.last) != 1 {
		t.Fatal(len(l.last))
	}
}

// P5: a non-member writes nothing under the space it names; a long role is refused before anything is stored.
func TestM2NoDocumentsUnderAnUnconfirmedSpace(t *testing.T) {
	e := newEnv(t)
	e.auth.Set(c.EntryDecision{Reason: c.ReasonNotFound}, nil)
	for i := 0; i < 200; i++ {
		l := Location{Product: product, SpaceID: "victimSpace", MeetingID: fmt.Sprintf("m%d", i%3)}
		if _, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "intruder", Location: l, RequestID: rid(i), Role: c.Role(strings.Repeat("x", 6000))}); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(err)
		}
	}
	if e.db.writtenJSON() != "" {
		t.Fatal("stored for an invalid role")
	}
	for i := 0; i < 20; i++ {
		l := Location{Product: product, SpaceID: "victimSpace", MeetingID: fmt.Sprintf("m%d", i%3)}
		if r, _ := e.svc.Enter(e.ctx, EnterRequest{UserID: "intruder", Location: l, RequestID: rid(i), Role: c.RoleParticipant}); r.Reason != c.ReasonNotFound {
			t.Fatal(r)
		}
	}
	if e.writtenUnder("spaces/") != 0 || e.writtenUnder("ext/meetingus/entryAttempts/") != 40 || strings.Contains(e.db.writtenJSON(), "xxxx") {
		t.Fatal(e.writtenUnder("spaces/"), e.writtenUnder("ext/meetingus/entryAttempts/"))
	}
}

func TestM2DefaultRateLimiter(t *testing.T) {
	e := newEnv(t, WithRateLimiter(NewMemoryRateLimiter(func() time.Time { return tStart }, DefaultRateLimits)))
	for i := 0; i < 10; i++ {
		e.enter("u1", i)
	}
	before := e.db.writtenJSON()
	_, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(10), Role: c.RoleParticipant})
	var rl *RateLimitedError
	if !errors.Is(err, ErrRateLimited) || !errors.As(err, &rl) || rl.RetryAfter != 6*time.Second || err.Error() != ErrRateLimited.Error() ||
		e.db.writtenJSON() != before {
		t.Fatal(err)
	}
	// another user is not limited by u1's bucket
	e.enter("u2", 1)
	for i := 0; i < 30; i++ {
		if _, err := e.svc.State(e.ctx, StateRequest{UserID: "u3", Location: loc}); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := e.svc.State(e.ctx, StateRequest{UserID: "u3", Location: loc}); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		if _, err := e.svc.Status(e.ctx, StatusRequest{UserID: "u4", Location: loc, RequestID: rid(1)}); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := e.svc.Status(e.ctx, StatusRequest{UserID: "u4", Location: loc, RequestID: rid(1)}); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	// New without WithRateLimiter installs the default limiter
	s, err := New(validOpts()...)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.cf.limiter.(*memoryLimiter); !ok {
		t.Fatalf("%T", s.cf.limiter)
	}
}

// r2 M1 (probe R2-sybil): signed-in non-members never consume the room's
// shared budget; it is charged only for requesters the authority allowed.
func TestR2SybilsCannotSpendTheRoomBudget(t *testing.T) {
	for _, role := range []c.Role{c.RoleParticipant, c.RoleWatching} {
		e := newEnv(t, WithRateLimiter(NewMemoryRateLimiter(func() time.Time { return tStart }, DefaultRateLimits)))
		e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
			if strings.HasPrefix(q.UserID, "sybil") {
				return c.EntryDecision{Reason: c.ReasonNotFound}, nil
			}
			return allow(q.UserID, q.At), nil
		})
		for s := 0; s < 40; s++ {
			for i := 0; i < 10; i++ {
				_, _ = e.svc.Enter(e.ctx, EnterRequest{UserID: fmt.Sprintf("sybil%d", s), Location: loc, RequestID: rid(s*100 + i), Role: role})
				_, _ = e.svc.State(e.ctx, StateRequest{UserID: fmt.Sprintf("sybil%d", s), Location: loc})
			}
		}
		if r, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(9999), Role: c.RoleParticipant}); err != nil ||
			r.Outcome != OutcomeAdmitted {
			t.Fatal(role, r, err)
		}
		if st, err := e.svc.State(e.ctx, StateRequest{UserID: "u2", Location: loc}); err != nil || !st.Open || !st.PresenceKnown {
			t.Fatal(role, st, err)
		}
	}
}

// The room budget is spent by allowed requesters: then an entry is a
// retryable rate_limited refusal (nothing allocated, never counted toward
// session review, distinct from room_busy) and State skips the presence
// readback (label Join).
func TestR2RoomBudgetForAllowedRequesters(t *testing.T) {
	lim := map[Op]RateLimit{OpEnter: {PerUser: 10, PerRoom: 1, Window: time.Minute}, OpState: {PerUser: 10, PerRoom: 1, Window: time.Minute},
		OpStatus: {PerUser: 10, Window: time.Minute}}
	e := newEnv(t, WithRateLimiter(NewMemoryRateLimiter(func() time.Time { return tStart }, lim)))
	e.mustAdmit("u1", 1)
	r := e.enter("u2", 2)
	att := e.attempt("u2", 2)
	if r.Reason != c.ReasonRateLimited || r.Class != c.ClassRetry || r.Attempt != AttemptRefusedRetry || r.RetryAfter != time.Minute ||
		e.has(AdmissionKey(loc, 1, AttemptID("u2", rid(2)))) || !att.ReviewExcluded || att.State != AttemptRefusedRetry ||
		att.Class != c.ClassRetry {
		t.Fatalf("%+v %+v", r, att)
	}
	// a replay of the settled request reports the same refusal, no new charge
	if r := e.enter("u2", 2); r.Reason != c.ReasonRateLimited || r.Attempt != AttemptRefusedRetry || r.RetryAfter != 0 {
		t.Fatalf("%+v", r)
	}
	before := e.tr.presences.Load()
	if st, _ := e.svc.State(e.ctx, StateRequest{UserID: "u1", Location: loc}); !st.PresenceKnown {
		t.Fatal("first readback refused")
	}
	if st, _ := e.svc.State(e.ctx, StateRequest{UserID: "u2", Location: loc}); st.PresenceKnown || st.Label != LabelJoin ||
		e.tr.presences.Load()-before != 1 {
		t.Fatalf("%+v", st)
	}
}

func TestM2MemoryRateLimiter(t *testing.T) {
	clk := &clock{t: tStart}
	l := NewMemoryRateLimiter(clk.Now, map[Op]RateLimit{OpEnter: {PerUser: 2, PerRoom: 3, Window: time.Minute}, "broken": {}}).(*memoryLimiter)
	ctx := context.Background()
	other := Location{Product: product, SpaceID: space, MeetingID: "m2"}
	for i := 0; i < 2; i++ {
		if ok, _ := l.AllowUser(ctx, OpEnter, "a"); !ok {
			t.Fatal(i)
		}
	}
	if ok, wait := l.AllowUser(ctx, OpEnter, "a"); ok || wait != 30*time.Second {
		t.Fatal("per user", wait)
	}
	for i := 0; i < 3; i++ {
		if ok, _ := l.AllowRoom(ctx, OpEnter, loc); !ok {
			t.Fatal(i)
		}
	}
	if ok, wait := l.AllowRoom(ctx, OpEnter, loc); ok || wait != 20*time.Second {
		t.Fatal("per room", wait)
	}
	if ok, _ := l.AllowRoom(ctx, OpEnter, other); !ok {
		t.Fatal("rooms are independent")
	}
	clk.Add(30 * time.Second) // a refills one token
	if ok, _ := l.AllowUser(ctx, OpEnter, "a"); !ok {
		t.Fatal("refill")
	}
	for _, op := range []Op{OpState, "broken"} {
		if ok, _ := l.AllowUser(ctx, op, "a"); ok {
			t.Fatal("an op without a limit must be refused", op)
		}
		if ok, _ := l.AllowRoom(ctx, op, loc); ok {
			t.Fatal("an op without a room limit must be refused", op)
		}
	}
	// idle buckets are evicted when there are many
	for i := 0; i <= maxIdleBuckets; i++ {
		l.AllowUser(ctx, OpEnter, fmt.Sprint(i))
	}
	clk.Add(time.Minute)
	l.AllowUser(ctx, OpEnter, "z")
	if len(l.buckets) > 3 {
		t.Fatal("not evicted:", len(l.buckets))
	}
}

// P6 / M3: the token never outlives the decision's validity.
func TestM3TokenIsCappedByValidUntil(t *testing.T) {
	short := func(e *env, d time.Duration) {
		e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
			dec := allow(q.UserID, q.At)
			dec.ValidUntil = tStart.Add(-5*time.Minute + d)
			return dec, nil
		})
	}
	// below the 60 s horizon at tx1: authority_unavailable
	e := newEnv(t)
	short(e, 2*time.Second)
	if r := e.enter("u1", 1); r.Reason != c.ReasonAuthorityUnavailable {
		t.Fatalf("%+v", r)
	}
	e.assertNothingAllocated()
	// validUntil T+65 s with a 20 s pause before tx2: the token expires AT validUntil
	e = newEnv(t)
	short(e, 65*time.Second)
	e.svc.hooks.afterTx1 = func() { e.clk.Add(20 * time.Second) }
	r := e.mustAdmit("u1", 1)
	if want := tStart.Add(-5*time.Minute + 65*time.Second); !r.CredentialExpiresAt.Equal(want) {
		t.Fatal(r.CredentialExpiresAt, want)
	}
	// a 40 s pause leaves 25 s: decision_expired, nothing minted
	e = newEnv(t)
	short(e, 65*time.Second)
	e.svc.hooks.afterTx1 = func() { e.clk.Add(40 * time.Second) }
	if r := e.enter("u1", 1); r.Reason != c.ReasonDecisionExpired || e.tr.tokens.Load() != 0 {
		t.Fatalf("%+v", r)
	}
	// a longer lifetime is capped too
	e = newEnv(t, WithTokenLifetime(120*time.Second))
	short(e, 90*time.Second)
	if r := e.mustAdmit("u1", 1); !r.CredentialExpiresAt.Equal(e.clk.Now().Add(90 * time.Second)) {
		t.Fatal(r.CredentialExpiresAt)
	}
}

// P7: the token never outlives the room's close.
func TestM3TokenIsCappedByTheClose(t *testing.T) {
	noExt := schedMod(func(s *c.Schedule) { s.ExtensionMinutes = 0 })
	e := newEnv(t)
	noExt(e)
	e.clk.Set(tStart.Add(20*time.Minute - 40*time.Second))
	if r := e.mustAdmit("u1", 1); !r.CredentialExpiresAt.Equal(tStart.Add(20*time.Minute)) || r.CredentialExpiresAt.After(r.ClosesAt) {
		t.Fatal(r.CredentialExpiresAt)
	}
	e = newEnv(t)
	noExt(e)
	e.clk.Set(tStart.Add(20*time.Minute - 20*time.Second))
	if r := e.enter("u1", 1); r.Reason != c.ReasonEnded || e.tr.tokens.Load() != 0 {
		t.Fatalf("%+v", r)
	}
	// with the extension the close is later, and the token is within it
	e = newEnv(t)
	e.clk.Set(tStart.Add(20*time.Minute - 31*time.Second))
	if r := e.mustAdmit("u1", 1); r.CredentialExpiresAt.After(r.ClosesAt) {
		t.Fatal(r.CredentialExpiresAt, r.ClosesAt)
	}
}

func issuedToken(e *env, room string, exp time.Time) string {
	return dailyfake.FakeToken(room, "x-1", e.clk.Now().Unix(), exp.Unix(), 77)
}

// Minor 1: the ledger keeps the expiry the provider actually issued.
func TestMinorLedgerStoresIssuedExpiry(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u2", 1)
	room := e.gate(1).RoomName
	issued := e.clk.Now().Add(50 * time.Second)
	e.fake.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Body: `{"token":"` + issuedToken(e, room, issued) + `"}`})
	r := e.mustAdmit("u1", 2)
	adm := e.admission("u1", 2)
	g := e.gate(1)
	i := g.credentialOf(AttemptID("u1", rid(2)))
	if !r.CredentialExpiresAt.Equal(issued) || adm.ActualExpiry == nil || !adm.ActualExpiry.Equal(issued) ||
		g.Credentials[i].ActualExpiry == nil || !g.Credentials[i].ActualExpiry.Equal(issued) {
		t.Fatal(r.CredentialExpiresAt, adm.ActualExpiry, g.Credentials[i])
	}
	// a provider issuing past the cap: not revealed, counted, retired only after the ISSUED expiry + F
	e = newEnv(t)
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.ValidUntil = tStart.Add(-5*time.Minute + 61*time.Second)
		return d, nil
	})
	e.mustAdmit("u2", 1)
	room = e.gate(1).RoomName
	late := e.clk.Now().Add(90 * time.Second)
	e.fake.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Body: `{"token":"` + issuedToken(e, room, late) + `"}`})
	if r := e.enter("u1", 2); r.Reason != c.ReasonDecisionExpired || r.Credential.Reveal() != "" {
		t.Fatalf("%+v", r)
	}
	g = e.gate(1)
	if cr := g.Credentials[g.credentialOf(AttemptID("u1", rid(2)))]; cr.ActualExpiry == nil || !cr.ActualExpiry.Equal(late) || cr.expiry() != late {
		t.Fatal(cr)
	}
	e.clk.Set(tStart.Add(-5*time.Minute + reuseAfter)) // past planned expiry: only u2's, after its confirmation
	if n := e.retireConfirmed(); n != 1 {
		t.Fatal(n)
	}
	e.clk.Set(late.Add(reuseAfter - DefaultTokenLifetime))
	if n := e.retireConfirmed(); n != 1 {
		t.Fatal(n)
	}
	// a transport that reports no issued expiry: never revealed
	e = newEnv(t)
	e.tr.tokenOverride = func(p.TokenRequest) (p.Credential, error) { return p.NewCredential("opaque"), nil }
	if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || r.Credential.Reveal() != "" ||
		e.gate(1).Credentials[0].RetiredAt != nil {
		t.Fatalf("%+v", r)
	}
	// an undecodable token is an unknown outcome: counted, not revealed
	e = newEnv(t)
	e.fake.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Body: `{"token":"opaque"}`})
	if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || len(e.gate(1).Credentials) != 1 {
		t.Fatalf("%+v", r)
	}
}

// Minor 2: tx3 re-checks a lowered device limit.
func TestMinorTx3RechecksLoweredMaxDevices(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.svc.hooks.afterMint = func() {
		e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
			d := allow(q.UserID, q.At)
			d.MaxDevices = 1
			return d, nil
		})
	}
	if r := e.enter("u1", 2); r.Reason != c.ReasonTooManyDevices || r.Credential.Reveal() != "" || e.admission("u1", 2).State != AdmissionRefused {
		t.Fatalf("%+v", r)
	}
}

// Minor 3: waiters poll the gate with read-only reads.
func TestMinorWaitersPollReadOnly(t *testing.T) {
	polls := 0
	e := newEnv(t, WithClaimTTL(5*time.Second), WithPollInterval(time.Second), WithSleep(func(context.Context, time.Duration) error { polls++; return nil }))
	e.svc.hooks.afterTx1 = func() {
		e.editGate(func(g *GateRecord) {
			g.Provider = ProviderRecord{State: ProviderCreating, ClaimID: "other", ClaimUntil: e.clk.Now().Add(time.Hour)}
		})
	}
	if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || polls != 7 {
		t.Fatalf("%+v polls=%d", r, polls)
	}
	if e.db.rwTx != 3 { // intent, tx1, abandon: no read-write transaction per poll
		t.Fatal("read-write transactions:", e.db.rwTx)
	}
}

// Minor 4: the alias is derived per epoch.
func TestMinorAliasIncludesTheEpoch(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	g := e.gate(1)
	want, _ := p.NewAlias(p.NewSecret(aliasKey), g.RoomName, "1:u1")
	other, _ := p.NewAlias(p.NewSecret(aliasKey), g.RoomName, "2:u1")
	if g.Participants[0].Alias != want.String() || want == other {
		t.Fatal(g.Participants[0].Alias)
	}
}

// Minor 5: the canonical Meeting is created with the session roster.
func TestMinorCanonicalMeetingHasTheRoster(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	var m dbo4meetingus.Meeting
	if !e.get(dbo4meetingus.NewMeetingKey(space, product, meetingID), &m) {
		t.Fatal("no meeting")
	}
	if strings.Join(m.ContactIDs, ",") != "*,space1_c-u1,space1_c-u2" || m.Validate() != nil {
		t.Fatal(m.ContactIDs, m.Validate())
	}
	// an empty roster leaves it identity-only; a factory of another type is left alone
	canonicalMeeting(record.NewRecordWithData(record.NewKeyWithID("m", "1"), &dbo4meetingus.Meeting{}), "s", nil)
	canonicalMeeting(record.NewRecordWithData(record.NewKeyWithID("m", "1"), &map[string]any{}), "s", []string{"c"})
	pre := &dbo4meetingus.Meeting{}
	pre.ContactIDs = []string{"*"}
	canonicalMeeting(record.NewRecordWithData(record.NewKeyWithID("m", "1"), pre), "s", []string{"c"})
	if strings.Join(pre.ContactIDs, ",") != "*,s_c" {
		t.Fatal(pre.ContactIDs)
	}
	// a malformed roster is a malformed schedule
	schedMod(func(s *c.Schedule) { s.RosterContactIDs = []string{"a/b"} })(e)
	if r := e.enter("u2", 2); r.Reason != c.ReasonScheduleUnavailable {
		t.Fatalf("%+v", r)
	}
	schedMod(func(s *c.Schedule) { s.RosterContactIDs = make([]string, maxRosterSize+1) })(e)
	if r := e.enter("u2", 3); r.Reason != c.ReasonScheduleUnavailable {
		t.Fatalf("%+v", r)
	}
}

// Minor 8: presence cache edge cases.
type panicTransport struct{ p.Transport }

func (panicTransport) Presence(context.Context, string) ([]p.PresentParticipant, error) {
	panic("transport")
}

func TestMinorPresenceCacheEdges(t *testing.T) {
	pc := newPresenceCache()
	clk := &clock{t: tStart}
	// a leader whose context ends does not cache its failure
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tr := &countingTransport{Transport: cancelledTransport{}}
	if n, known := pc.get(ctx, "r1", clk.Now, time.Minute, tr); n != 0 || known {
		t.Fatal(n, known)
	}
	if _, ok := pc.entries["r1"]; ok {
		t.Fatal("cancellation cached")
	}
	// a panicking transport releases the waiters and caches nothing
	started := make(chan struct{})
	var once sync.Once
	slow := &countingTransport{Transport: panicTransport{}}
	slow.presenceHook = func() { once.Do(func() { close(started) }); time.Sleep(20 * time.Millisecond) }
	go func() {
		defer func() { _ = recover() }()
		pc.get(context.Background(), "r2", clk.Now, time.Minute, slow)
	}()
	<-started
	if n, known := pc.get(context.Background(), "r2", clk.Now, time.Minute, slow); n != 0 || known {
		t.Fatal(n, known)
	}
	time.Sleep(10 * time.Millisecond)
	pc.mu.Lock()
	_, cached := pc.entries["r2"]
	pc.mu.Unlock()
	if cached {
		t.Fatal("panic cached")
	}
	// settled entries older than the TTL are evicted when a new readback starts
	ok := &countingTransport{Transport: cancelledTransport{ok: true}}
	pc.get(context.Background(), "r3", clk.Now, time.Minute, ok)
	clk.Add(time.Minute)
	pc.get(context.Background(), "r4", clk.Now, time.Minute, ok)
	if _, ok := pc.entries["r3"]; ok || len(pc.entries) != 1 {
		t.Fatal(len(pc.entries))
	}
}

// cancelledTransport answers presence with the context's error (or nobody).
type cancelledTransport struct {
	p.Transport
	ok bool
}

func (t cancelledTransport) Presence(ctx context.Context, _ string) ([]p.PresentParticipant, error) {
	if t.ok {
		return nil, nil
	}
	return nil, ctx.Err()
}

// Minor 9: nothing room-side is written before the room opens.
func TestMinorNothingUnderTheRoomBeforeOpening(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart.Add(-6 * time.Minute))
	e.enter("u1", 1)
	if e.writtenUnder("spaces/") != 0 || e.writtenUnder("ext/meetingus/entryAttempts/") != 2 {
		t.Fatal(e.db.writtenJSON())
	}
	e.assertNothingAllocated()
}

func TestNewOptionsBounds(t *testing.T) {
	for name, o := range map[string]Option{
		"work too short":     WithWorkTimeout(time.Second),
		"work too long":      WithWorkTimeout(time.Hour),
		"readback too short": WithReadbackInterval(time.Millisecond),
		"readback too long":  WithReadbackInterval(time.Hour),
	} {
		if _, err := New(append(validOpts(), o)...); !errors.Is(err, ErrInvalidConfig) {
			t.Error(name, err)
		}
	}
	s, err := New(append(validOpts(), WithWorkTimeout(10*time.Second), WithReadbackInterval(time.Second))...)
	if err != nil || s.cf.work != 10*time.Second || s.cf.readback != time.Second {
		t.Fatal(err)
	}
	if s, _ := New(validOpts()...); s.cf.work != DefaultAdmissionTTL+DefaultClaimTTL {
		t.Fatal(s.cf.work)
	}
}

func TestEarliest(t *testing.T) {
	a, b := tStart, tStart.Add(time.Second)
	if at, i := earliest(time.Time{}, b, a); at != a || i != 2 {
		t.Fatal(at, i)
	}
	if at, i := earliest(); !at.IsZero() || i != -1 {
		t.Fatal(at, i)
	}
	cr := CredentialEntry{PlannedExpiry: b, ActualExpiry: &a}
	if cr.expiry() != b {
		t.Fatal("earlier issued expiry must not shorten retirement")
	}
}

// The attempt state machine holds when storage is edited between the steps.
func TestM1StateMachineOnInconsistentStorage(t *testing.T) {
	markAdmitted := func(e *env) func() {
		return func() {
			a := e.attempt("u1", 1)
			a.State = AttemptAdmitted
			e.put(AttemptKey(AttemptID("u1", rid(1))), &a)
		}
	}
	// terminal before tx2: reported, never advanced or rewritten
	e := newEnv(t)
	e.svc.hooks.afterTx1 = markAdmitted(e)
	if r := e.enter("u1", 1); r.Outcome != OutcomeAlreadyIssued || e.tr.tokens.Load() != 0 {
		t.Fatalf("%+v", r)
	}
	// terminal before abandon
	e = newEnv(t)
	e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 429})
	e.svc.hooks.afterTx1 = markAdmitted(e)
	if r := e.enter("u1", 1); r.Outcome != OutcomeAlreadyIssued {
		t.Fatalf("%+v", r)
	}
	// an admission exists for an attempt not bound to it: reported, no second admission
	e = newEnv(t)
	e.mustAdmit("u2", 1)
	e.put(AdmissionKey(loc, 1, AttemptID("u1", rid(1))), &AdmissionRecord{ID: AttemptID("u1", rid(1)), UserID: "u1", State: AdmissionPending})
	if r := e.enter("u1", 1); r.Outcome != OutcomeInProgress || e.tr.tokens.Load() != 1 {
		t.Fatalf("%+v", r)
	}
	// an open-admission entry lost before tx2 does not block the admission
	e = newEnv(t)
	e.svc.hooks.afterTx1 = func() { e.editGate(func(g *GateRecord) { g.OpenAdmissions = nil }) }
	e.mustAdmit("u1", 1)
}

// A claim lost between the read-only poll and the claim transaction is not taken.
func TestMinorClaimLostAfterThePoll(t *testing.T) {
	e := newEnv(t, WithClaimTTL(5*time.Second), WithPollInterval(time.Second), WithSleep(func(context.Context, time.Duration) error { return nil }))
	reads := 0
	e.db.fault = func(op, key string) error {
		if op == "read" && strings.HasSuffix(key, "epochs/1") {
			if reads++; reads == 2 { // the claim transaction's read: someone else claimed meanwhile
				e.editGate(func(g *GateRecord) {
					g.Provider = ProviderRecord{State: ProviderCreating, ClaimID: "other", ClaimUntil: e.clk.Now().Add(time.Hour)}
				})
			}
		}
		return nil
	}
	if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || e.tr.ensures.Load() != 0 {
		t.Fatalf("%+v", r)
	}
}

// P8: concurrent entries of one user never exceed the device limit or share a slot.
func TestConcurrentSameUserSlots(t *testing.T) {
	for round := 0; round < 5; round++ {
		e := newEnv(t)
		e.mustAdmit("u9", 999)
		var wg sync.WaitGroup
		res := make([]EnterResult, 10)
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(i int) { defer wg.Done(); res[i] = e.enter("u1", i) }(i)
		}
		wg.Wait()
		admitted, slots := 0, map[int]int{}
		for _, r := range res {
			if r.Outcome == OutcomeAdmitted {
				admitted++
			} else if r.Outcome != OutcomeRefused {
				t.Fatalf("round %d: %+v", round, r)
			}
		}
		g := e.gate(1)
		for _, cr := range g.Credentials {
			if cr.UserID == "u1" {
				slots[cr.Slot]++
			}
		}
		if admitted < 1 || admitted > 2 || g.activeCredentials("u1") > 2 || slots[1] > 1 || slots[2] > 1 || len(slots) > 2 {
			t.Fatalf("round %d: admitted=%d slots=%v", round, admitted, slots)
		}
	}
}

// r2 M2 (probe R2-new): a client disconnecting inside the intent transaction
// no longer fails the intent (it is written on the detached context), so no
// recovery is started; the entry completes as for any non-member.
func TestR2CancelDuringIntentWrite(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(e.ctxDB())
	e.db.mu.Lock()
	e.db.fault = func(op, key string) error {
		if op == "read" && strings.Contains(key, "entryAttempts") {
			cancel()
		}
		return nil
	}
	e.db.mu.Unlock()
	e.auth.Set(c.EntryDecision{Reason: c.ReasonNotFound}, nil)
	res, err := e.svc.Enter(ctx, EnterRequest{UserID: "intruder", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
	if err != nil || res.Reason != c.ReasonNotFound || len(e.rec.calls) != 0 || !e.attempt("intruder", 1).ReviewExcluded {
		t.Fatal(res, err, e.rec.calls)
	}
	// a real storage failure of the intent reports the requester as unverified
	e = newEnv(t)
	e.db.fault = failNth("write", "entryAttempts", 1)
	if _, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant}); !errors.Is(err, ErrServiceUnavailable) ||
		len(e.rec.calls) != 1 || e.rec.calls[0].RequesterVerified || len(e.auth.Queries()) != 0 {
		t.Fatal(err, e.rec.calls)
	}
}

// r2 m1 (probe R2-timeout): when the work timeout passes mid-flight, the
// final settle still runs on a fresh context: the intent never stays received.
func TestR2WorkTimeoutStillSettles(t *testing.T) {
	for _, at := range []string{"after tx2", "after mint", "after tx1"} {
		e := newEnv(t)
		var cancelWork context.CancelFunc
		e.svc.hooks.detached = func(c context.CancelFunc) { cancelWork = c }
		expire := func() { cancelWork() } // the work timeout fires
		switch at {
		case "after tx2":
			e.svc.hooks.afterTx2 = expire
		case "after mint":
			e.svc.hooks.afterMint = expire
		default:
			e.svc.hooks.afterTx1 = expire
		}
		res, err := e.svc.Enter(e.ctxDB(), EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
		a, adm := e.attempt("u1", 1), e.admission("u1", 1)
		if err != nil || res.Outcome != OutcomeRefused || res.Credential.Reveal() != "" || a.State != AttemptRefusedService ||
			adm.State == AdmissionPending || adm.State == AdmissionMinting {
			t.Fatalf("%s: %+v attempt=%s admission=%s", at, res, a.State, adm.State)
		}
		if at == "after mint" && (e.tr.tokens.Load() != 1 || len(e.gate(1).Credentials) != 1) {
			t.Fatal("the possibly-minted credential must stay counted")
		}
	}
	// a refusal concluded after the work timeout is recorded too
	e := newEnv(t)
	var cancelWork context.CancelFunc
	e.svc.hooks.detached = func(c context.CancelFunc) { cancelWork = c }
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		cancelWork()
		return c.EntryDecision{}, errors.New("down")
	})
	if r, _ := e.svc.Enter(e.ctxDB(), EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant}); r.Reason != c.ReasonAuthorityUnavailable ||
		e.attempt("u1", 1).State != AttemptRefusedService {
		t.Fatalf("%+v", r)
	}
}

// r2 m2 (probe R2-cap): one person holds at most maxDevices+2 open admissions.
func TestR2OnePersonCannotFillOpenAdmissions(t *testing.T) {
	e := newEnv(t)
	gateReady := make(chan struct{})
	e.tr.ensureHook = func() { <-gateReady }
	const n = 60
	var passed atomic.Int32
	allTx1 := make(chan struct{})
	e.svc.hooks.afterTx1 = func() {
		if passed.Add(1) == n+1 {
			close(allTx1)
		}
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); e.enter("u0", 0) }() // the creator, held in EnsureRoom
	for !e.roomExists() {
		time.Sleep(time.Millisecond)
	}
	res := make([]EnterResult, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); res[i] = e.enter("attacker", i+1) }(i)
	}
	<-allTx1
	g := e.gate(1)
	open := g.openOf("attacker")
	close(gateReady)
	wg.Wait()
	if open != 2+openAdmissionsSlack { // exactly the cap: 60 tried, nobody is past the provider yet
		t.Fatal("open admissions of one person:", open)
	}
	admitted, devices := 0, 0
	for _, r := range res {
		switch {
		case r.Outcome == OutcomeAdmitted:
			admitted++
		case r.Reason == c.ReasonTooManyDevices && r.Class == c.ClassPolicy:
			devices++
		}
	}
	if admitted < 1 || admitted > 2 || devices < n-2-openAdmissionsSlack {
		t.Fatal(admitted, devices)
	}
}

func TestR2SettleTimeoutOption(t *testing.T) {
	for _, d := range []time.Duration{time.Millisecond, time.Hour} {
		if _, err := New(append(validOpts(), WithSettleTimeout(d))...); !errors.Is(err, ErrInvalidConfig) {
			t.Error(d, err)
		}
	}
	if s, err := New(append(validOpts(), WithSettleTimeout(5*time.Second))...); err != nil || s.cf.settle != 5*time.Second {
		t.Fatal(err)
	}
	if s, _ := New(validOpts()...); s.cf.settle != DefaultSettleTimeout {
		t.Fatal(s.cf.settle)
	}
}

// r2 P3: 100 refused entries over 100 s make at most one readback per interval.
func TestR2PresenceReadbacksOverTime(t *testing.T) {
	e := newEnv(t)
	a := e.mustAdmit("u1", 1)
	b := e.mustAdmit("u1", 2)
	g := e.gate(1)
	for _, r := range []EnterResult{a, b} {
		if _, err := e.fake.Join(g.RoomName, r.Credential.Reveal()); err != nil {
			t.Fatal(err)
		}
	}
	e.clk.Add(reuseAfter)
	e.confirmSlots("u1")
	before := e.tr.presences.Load()
	for i := 10; i < 110; i++ {
		e.clk.Add(time.Second)
		if r := e.enter("u1", i); r.Reason != c.ReasonTooManyDevices && r.Reason != c.ReasonCheckingDevices {
			t.Fatalf("%+v", r)
		}
	}
	if got := e.tr.presences.Load() - before; got > 100/int32(DefaultReadbackInterval/time.Second) {
		t.Fatal("presence calls:", got)
	}
}

// r2 P4, the reviewer's order: the duplicate arrives after the original's
// tx2; it reports progress without asking the authority, and admitted stays.
func TestR2DuplicateAfterTx2(t *testing.T) {
	e := newEnv(t)
	asked := make(chan struct{}, 1)
	auth := &blockingAuthority{inner: e.auth, started: make(chan struct{}), release: make(chan struct{}), key: dupKey{}}
	close(auth.release)
	e.svc.cf.products[product] = ProductBinding{Product: product, Authority: auth, Schedule: e.sched, Meetings: meetingFactory{ext: product}}
	var dup EnterResult
	e.svc.hooks.afterTx2 = func() {
		e.svc.hooks.afterTx2 = nil
		dup, _ = e.svc.Enter(context.WithValue(e.ctx, dupKey{}, true), EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
		select {
		case <-auth.started:
			asked <- struct{}{}
		default:
		}
	}
	orig := e.mustAdmit("u1", 1)
	if len(asked) != 0 || dup.Outcome != OutcomeInProgress || dup.Admission != AdmissionMinting || orig.Outcome != OutcomeAdmitted ||
		e.attempt("u1", 1).State != AttemptAdmitted || e.enter("u1", 1).Outcome != OutcomeAlreadyIssued {
		t.Fatalf("dup=%+v orig=%+v", dup, orig)
	}
}

// confirmSlots lets the room confirm uid's shown device slots: one entry
// (request 900) answered checking_devices, then the wait it names.
func (e *env) confirmSlots(uid string) {
	e.t.Helper()
	r := e.enter(uid, 900)
	if r.Reason != c.ReasonCheckingDevices || r.RetryAfter <= 0 || r.RetryAfter > PresenceDepartureLag {
		e.t.Fatalf("%+v", r)
	}
	e.clk.Add(r.RetryAfter)
}
