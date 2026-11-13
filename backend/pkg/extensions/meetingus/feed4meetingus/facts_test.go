package feed4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// Enter -> provider join -> Connections -> leave -> retirement, all through
// the fake provider's signed webhooks.
func TestEndToEndWithDailyfake(t *testing.T) {
	e := newEnv(t)
	res := e.admitted("u1", 1)
	room := e.roomName()
	sid, err := e.fake.Join(room, res.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	joinedAt := e.clk.Now()
	for _, r := range e.deliverAll() {
		if r.Outcome != OutcomeStored || r.State != StateProcessed {
			t.Fatalf("%+v", r)
		}
	}
	if a := e.admission("u1", 1); a.State != room4meetingus.AdmissionJoined || !a.JoinedAt.Equal(joinedAt) {
		t.Fatalf("%+v", a)
	}
	conns, complete, err := e.feed.Connections(e.ctx, loc, 1)
	if err != nil || complete || len(conns["c-u1"]) != 1 || conns["c-u1"][0].End != nil || !conns["c-u1"][0].Start.Equal(joinedAt) {
		t.Fatal(conns, complete, err) // incomplete while the session is open (m3)
	}
	// connected: even after the credential's expiry + F it is not retired
	e.clk.Add(room4meetingus.DefaultTokenLifetime + room4meetingus.DefaultPresenceFreshness)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	// the person left the provider but the leave is not yet delivered: still not retired
	if err := e.fake.Leave(sid); err != nil {
		t.Fatal(err)
	}
	leftAt := e.clk.Now()
	e.clk.Add(room4meetingus.DefaultReadbackInterval)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); err != nil || n != 0 {
		t.Fatal("retired while a connection is recorded open", n, err)
	}
	// the leave arrives: left + expiry + readback absent -> retired
	e.deliverAll()
	conns, complete, _ = e.feed.Connections(e.ctx, loc, 1)
	if !complete || conns["c-u1"][0].End == nil || !conns["c-u1"][0].End.Equal(leftAt) {
		t.Fatal(conns, complete)
	}
	e.clk.Add(room4meetingus.DefaultReadbackInterval)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if g := e.gate(); len(g.Credentials) != 0 || len(g.Connections) != 0 {
		t.Fatalf("%+v", g)
	}
}

// facts is the comparable state of an epoch's connection facts: every
// connections document (aliases replaced by contact ids, since the alias key
// is per environment), the gate's markers and the admissions' join state.
func (e *env) facts() string {
	e.t.Helper()
	g := e.gate()
	var parts []string
	for _, pe := range g.Participants {
		d, ok := e.connections(pe.Alias)
		d.Alias = ""
		b, _ := json.Marshal(d)
		parts = append(parts, fmt.Sprintf("%s %v %s", pe.ContactID, ok, b))
	}
	for _, cn := range g.Connections {
		parts = append(parts, fmt.Sprintf("marker %s %d %s %v", cn.SessionID, cn.Slot, cn.JoinedAt, cn.Unresolved))
	}
	for _, uid := range []string{"u1"} {
		for n := 1; n <= 2; n++ {
			a := e.admission(uid, n)
			parts = append(parts, fmt.Sprintf("admission %s %d %s %v", uid, n, a.State, a.JoinedAt))
		}
	}
	conns, complete, err := e.feed.Connections(e.ctx, loc, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	b, _ := json.Marshal(conns)
	parts = append(parts, fmt.Sprintf("connections %v %s", complete, b))
	return strings.Join(parts, "\n")
}

type delivery struct {
	id, user string // user: "1" or "2" (the device slot of u1)
	spec     func(room, user string, base time.Time) evSpec
}

// scenario events for one device (one session) and two devices (two
// sessions, one per slot), plus a second session of device 1.
func deviceEvents(devices int) []delivery {
	j := func(id, session string, off time.Duration) func(string, string, time.Time) evSpec {
		return func(room, user string, base time.Time) evSpec { return join(id, room, user, session, base.Add(off)) }
	}
	l := func(id, session string, off, d time.Duration) func(string, string, time.Time) evSpec {
		return func(room, user string, base time.Time) evSpec {
			return leave(id, room, user, session, base.Add(off), d)
		}
	}
	ev := []delivery{{"j1", "1", j("j1", "s1", time.Second)}, {"l1", "1", l("l1", "s1", time.Second, time.Minute)}}
	if devices == 2 {
		ev = append(ev, delivery{"j2", "2", j("j2", "s2", 2*time.Second)}, delivery{"l2", "2", l("l2", "s2", 2*time.Second, 3*time.Minute)})
	}
	return ev
}

// replay builds a fresh environment, admits u1 on two devices and delivers
// the given events in order (each signed at a fixed instant so receipt
// times are equal across orders).
func replay(t *testing.T, order []delivery) string {
	t.Helper()
	e := newEnv(t)
	e.admitted("u1", 1)
	e.admitted("u1", 2)
	room := e.roomName()
	users := map[string]string{"1": e.userID("u1", 1), "2": e.userID("u1", 2)}
	base := e.clk.Now()
	for _, d := range order {
		r := e.deliver(e.signed(d.spec(room, users[d.user], base).body()))
		if r.Outcome != OutcomeStored && r.Outcome != OutcomeDuplicate {
			t.Fatalf("%+v", r)
		}
	}
	return e.facts()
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

// All orders of join/leave for one and for two devices give identical facts.
func TestOutOfOrderPermutations(t *testing.T) {
	for _, devices := range []int{1, 2} {
		var want string
		for i, perm := range permutations(deviceEvents(devices)) {
			got := replay(t, perm)
			if i == 0 {
				want = got
				if !strings.Contains(got, "connections true") || strings.Contains(got, "marker") {
					t.Fatalf("baseline:\n%s", got)
				}
				continue
			}
			if got != want {
				t.Fatalf("%d devices, order %v:\n%s\nwant:\n%s", devices, ids(perm), got, want)
			}
		}
	}
}

func ids(ds []delivery) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.id
	}
	return out
}

// Property: any delivery order with any duplication gives identical facts.
func TestPropertyAnyOrderAndDuplication(t *testing.T) {
	events := deviceEvents(2)
	// a third session of device 1 whose join is never delivered on its own
	events = append(events, delivery{"l3", "1", func(room, user string, base time.Time) evSpec {
		return leave("l3", room, user, "s3", base.Add(5*time.Minute), 30*time.Second)
	}})
	want := replay(t, events)
	rng := rand.New(rand.NewSource(20261113))
	for range 40 {
		var order []delivery
		for _, d := range events {
			for range 1 + rng.Intn(3) { // each delivered 1..3 times
				order = append(order, d)
			}
		}
		rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		if got := replay(t, order); got != want {
			t.Fatalf("order %v:\n%s\nwant:\n%s", ids(order), got, want)
		}
	}
}

// 1,000 flapping join/leave pairs of one device keep the documents bounded.
func TestGrowthBoundFlapping(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	e.admitted("u1", 2) // the second device slot is taken too, so re-entry needs the readback
	room := e.roomName()
	user := e.userID("u1", 1)
	base := e.clk.Now()
	for i := range 1000 {
		at := base.Add(time.Duration(i) * time.Second)
		s := fmt.Sprintf("flap-%04d", i)
		e.deliver(e.signed(join("fj"+s, room, user, s, at).body()))
		e.deliver(e.signed(leave("fl"+s, room, user, s, at, 500*time.Millisecond).body()))
	}
	alias := e.admission("u1", 1).Alias
	d, _ := e.connections(alias)
	b, _ := json.Marshal(d)
	gb, _ := json.Marshal(e.gate())
	g := e.gate()
	if len(d.Sessions) != room4meetingus.MaxSessionsPerAlias || d.OverflowEvents != 2*(1000-room4meetingus.MaxSessionsPerAlias) ||
		len(b) > 160<<10 || len(gb) > 16<<10 || len(g.Connections) != 1 || !g.HasUnresolvedConnections() {
		t.Fatalf("sessions=%d overflow=%d doc=%dB gate=%dB markers=%d", len(d.Sessions), d.OverflowEvents, len(b), len(gb), len(g.Connections))
	}
	fs, err := e.feed.ConnectionFacts(e.ctx, loc, 1)
	if err != nil || fs.Complete || !slices.ContainsFunc(fs.Gaps, func(g Gap) bool {
		return g.Code == room4meetingus.GapOverflow && g.Class == room4meetingus.GapSettleable
	}) {
		t.Fatalf("%+v %v", fs.Gaps, err)
	}
	// the overflowed slot is unresolved (its leaves cannot be matched) but
	// never locks the member out: one readback that leaves it out allocates
	// it (ruling R2-M1 (a)); the marker stays until a second readback
	// ConfirmInterval later confirms it gone
	e.clk.Add(room4meetingus.DefaultTokenLifetime + room4meetingus.DefaultPresenceFreshness + 1000*time.Second)
	if r := e.enter("u1", 3); r.Outcome != room4meetingus.OutcomeAdmitted {
		t.Fatalf("%+v", r)
	}
	if g := e.gate(); !g.HasUnresolvedConnections() {
		t.Fatal("one readback cleared the unresolved marker")
	}
	e.clk.Add(room4meetingus.DefaultConfirmInterval)
	if _, err := e.svc.RetireCredentials(e.ctx, loc, 1); err != nil {
		t.Fatal(err)
	}
	if g := e.gate(); g.HasUnresolvedConnections() {
		t.Fatalf("%+v", g.Connections)
	}
}

var errFault = errors.New("injected fault")

func TestStorageFaults(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	room := e.roomName()
	user := e.userID("u1", 1)
	now := e.clk.Now()
	w := e.signed(join("j1", room, user, "s1", now).body())
	// the store fails: 503 for the provider, nothing stored
	e.db.setFault(func(op, key string) error {
		if op == "write" && strings.Contains(key, inboxCollection) {
			return errFault
		}
		return nil
	})
	if _, err := e.feed.Ingest(e.ctx, w.Body, w.Header); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	// the dedup read fails: 503 as well
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, inboxCollection) {
			return errFault
		}
		return nil
	})
	if _, err := e.feed.Ingest(e.ctx, w.Body, w.Header); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	// stored, but processing fails: acknowledged, left received and pending
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "roomLocators") {
			return errFault
		}
		return nil
	})
	r := e.deliver(w)
	if r.Outcome != OutcomeStored || r.State != StateReceived || !e.inbox(r.EventID).Pending {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(logs.all(), "processing deferred") {
		t.Fatal(logs.all())
	}
	if _, err := e.feed.Process(e.ctx, r.EventID); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	// a duplicate delivery of a still pending event retries the processing
	e.db.setFault(nil)
	if r2 := e.deliver(w); r2.Outcome != OutcomeDuplicate || r2.State != StateProcessed {
		t.Fatalf("%+v", r2)
	}
	// read faults of the inbox record, the queries and the fact reads
	for _, target := range []string{inboxCollection, "query"} {
		e.db.setFault(func(op, key string) error {
			if op == "read" && strings.Contains(key, target) {
				return errFault
			}
			return nil
		})
		if target == inboxCollection {
			if _, err := e.feed.Process(e.ctx, r.EventID); !errors.Is(err, ErrStorage) {
				t.Fatal(err)
			}
		}
		if target == "query" {
			if _, _, err := e.feed.ListUnprocessed(e.ctx, "", 5); !errors.Is(err, ErrStorage) {
				t.Fatal(err)
			}
		}
	}
	for _, target := range []string{"/epochs/1", "/connections/", "query"} {
		e.db.setFault(func(op, key string) error {
			if op == "read" && strings.Contains(key, target) {
				return errFault
			}
			return nil
		})
		if _, _, err := e.feed.Connections(e.ctx, loc, 1); err == nil {
			t.Fatal(target)
		}
		if _, _, _, err := e.feed.FirstJoin(e.ctx, loc, 1, "mentor"); err == nil {
			t.Fatal(target)
		}
	}
	e.db.setFault(nil)
	// the database cannot be resolved
	noDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, errFault })
	if _, _, err := e.feed.ListUnprocessed(noDB, "", 5); err == nil {
		t.Fatal("no db")
	}
	if _, _, err := e.feed.Connections(noDB, loc, 1); err == nil {
		t.Fatal("no db")
	}
}

// Concurrent deliveries (duplicates and distinct events of two devices)
// converge on the same facts as a sequential delivery. Run with -count=30.
func TestConcurrentDeliveries(t *testing.T) {
	events := deviceEvents(2)
	want := replay(t, events)
	e := newEnv(t)
	e.admitted("u1", 1)
	e.admitted("u1", 2)
	room := e.roomName()
	users := map[string]string{"1": e.userID("u1", 1), "2": e.userID("u1", 2)}
	base := e.clk.Now()
	var hooks []dailyfake.Webhook
	for _, d := range events {
		w := e.signed(d.spec(room, users[d.user], base).body())
		hooks = append(hooks, w, w, w)
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(hooks))
	for _, w := range hooks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.feed.Ingest(e.ctx, w.Body, w.Header); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	// a sweeper pass finishes anything a conflicting transaction deferred
	ids, _, err := e.feed.ListUnprocessed(e.ctx, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := e.feed.Process(e.ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.facts(); got != want {
		t.Fatalf("concurrent:\n%s\nwant:\n%s", got, want)
	}
}

// ---- no wall clock ---------------------------------------------------------

func wallClockUses(t *testing.T, name, src string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	banned := map[string]bool{"Now": true, "Since": true, "Until": true, "After": true, "Tick": true, "AfterFunc": true}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && banned[sel.Sel.Name] {
				found = append(found, "time."+sel.Sel.Name)
			}
		}
		return true
	})
	return found
}

func TestWallClockChecker(t *testing.T) {
	if len(wallClockUses(t, "x.go", "package x\nimport \"time\"\nvar a = time.Now\n")) != 1 ||
		len(wallClockUses(t, "x.go", "package x\nimport \"time\"\nvar a = time.Second\n")) != 0 {
		t.Fatal("checker")
	}
}

func TestSourceNeverReadsWallClock(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	files = append(files, "../api4meetingus/room_provider_events.go", "../room4meetingus/connections.go",
		"../daily4meetingus/webhook.go", "../provider4meetingus/events.go")
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if uses := wallClockUses(t, f, string(b)); len(uses) > 0 {
			t.Fatalf("%s uses %v; use the injected clock", f, uses)
		}
		checked++
	}
	if checked < 7 {
		t.Fatal("checked", checked)
	}
}

type failingReader struct{ dal.RecordsReader }

func (failingReader) Next() (record.Record, error) { return nil, errFault }
func (failingReader) Close() error                 { return nil }

type failingSession struct{ dal.ReadSession }

func (failingSession) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return failingReader{}, nil
}

func TestQueryInboxReaderError(t *testing.T) {
	if _, err := queryInbox(context.Background(), failingSession{}, nil, 5); !errors.Is(err, errFault) {
		t.Fatal(err)
	}
}
