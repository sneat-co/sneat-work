package feed4meetingus

// Firestore cost of the group room's operations on today's storage layout,
// measured through dbcount (reads per collection for every transaction
// attempt, writes per collection on commit). The product's authority and
// schedule are in-memory fakes here, so their own reads (membership,
// session) are NOT included; only meetingus documents are counted.
//
// The numbers are pinned so a storage change shows up as a diff of this
// file. Update a want string only together with the change that moves it.

import (
	"fmt"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/facade"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dbcount"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// costEnv is newEnv with every service call going through a dbcount.DB.
type costEnv struct {
	*env
	db  *dbcount.DB
	req int
}

func newCostEnv(t *testing.T, span time.Duration) *costEnv {
	t.Helper()
	e := newEnvSpan(t, span)
	db := dbcount.New(e.db)
	e.ctx = facade.WithSneatDB(e.ctx, db)
	return &costEnv{env: e, db: db, req: 100}
}

func (e *costEnv) state(uid string) {
	e.t.Helper()
	if _, err := e.svc.State(e.ctx, room4meetingus.StateRequest{UserID: uid, Location: loc}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *costEnv) status(uid string, n int) {
	e.t.Helper()
	if _, err := e.svc.Status(e.ctx, room4meetingus.StatusRequest{UserID: uid, Location: loc,
		RequestID: fmt.Sprintf("request-%012d", n)}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *costEnv) tick() room4meetingus.TickResult {
	e.t.Helper()
	r, err := e.svc.Tick(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// admit enters uid with fresh request ids, as the client does, waiting the
// server's retryAfter on a retry-class refusal; it returns the admission and
// how many room_enter calls it took.
func (e *costEnv) admit(uid string) (room4meetingus.EnterResult, int) {
	e.t.Helper()
	for calls := 1; calls <= 20; calls++ {
		e.req++
		res := e.enter(uid, e.req)
		switch {
		case res.Outcome == room4meetingus.OutcomeAdmitted:
			return res, calls
		case res.Class == "retry":
			e.clk.Add(max(res.RetryAfter, time.Second))
		default:
			e.t.Fatalf("%s refused: %+v", uid, res)
		}
	}
	e.t.Fatalf("%s never admitted", uid)
	return room4meetingus.EnterResult{}, 0
}

func (e *costEnv) connect(res room4meetingus.EnterResult) string {
	e.t.Helper()
	s, err := e.fake.Join(e.roomName(), res.Credential.Reveal())
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *costEnv) disconnect(session string) {
	e.t.Helper()
	if err := e.fake.Leave(session); err != nil {
		e.t.Fatal(err)
	}
}

func checkCost(t *testing.T, name string, got dbcount.Counts, want string) {
	t.Helper()
	t.Logf("%-34s %s", name, got)
	if got.String() != want {
		t.Errorf("%s:\n got  %s\n want %s", name, got, want)
	}
}

// TestRoomOperationCosts pins the cost of each room operation.
func TestRoomOperationCosts(t *testing.T) {
	e := newCostEnv(t, 30*time.Minute)
	e.clk.Add(5 * time.Minute) // the scheduled start
	var r1, r2, r3 room4meetingus.EnterResult
	checkCost(t, "enter: first person (opens room)", e.db.Measure(func() { r1, _ = e.admit("u1") }), "reads 22 {entryAttempts:4 meetings:1 roomLocators:1 rooms:4 rooms/epochs:7 rooms/epochs/admissions:2 rooms/revocations:3} writes 15 {entryAttempts:3 meetings:1 roomLocators:1 roomSweeps:1 rooms:1 rooms/epochs:5 rooms/epochs/admissions:3} tx 6/6")
	checkCost(t, "enter: next person, first try", e.db.Measure(func() { r2, _ = e.admit("u2") }), "reads 22 {entryAttempts:4 meetings:1 rooms:4 rooms/epochs:7 rooms/epochs/admissions:3 rooms/revocations:3} writes 9 {entryAttempts:3 rooms/epochs:3 rooms/epochs/admissions:3} tx 4/4")
	checkCost(t, "enter: same request resent", e.db.Measure(func() { e.enter("u2", e.req) }), "reads 1 {entryAttempts:1} writes 0 {} tx 1/1")
	checkCost(t, "room_enter_status poll", e.db.Measure(func() { e.status("u2", e.req) }), "reads 2 {entryAttempts:1 rooms/epochs/admissions:1} writes 0 {} tx 0/0")
	checkCost(t, "room_state", e.db.Measure(func() { e.state("u2") }), "reads 5 {rooms:2 rooms/epochs:2 rooms/revocations:1} writes 0 {} tx 0/0")
	e.connect(r1)
	s2 := e.connect(r2)
	checkCost(t, "webhook participant.joined (x2)", e.db.Measure(func() { e.deliverAll() }), "reads 12 {providerInbox:4 roomLocators:2 rooms/epochs:2 rooms/epochs/admissions:2 rooms/epochs/connections:2} writes 10 {providerInbox:4 rooms/epochs:2 rooms/epochs/admissions:2 rooms/epochs/connections:2} tx 4/4")
	checkCost(t, "enter: second device", e.db.Measure(func() { r3, _ = e.admit("u1") }), "reads 22 {entryAttempts:4 meetings:1 rooms:4 rooms/epochs:7 rooms/epochs/admissions:3 rooms/revocations:3} writes 9 {entryAttempts:3 rooms/epochs:3 rooms/epochs/admissions:3} tx 4/4")
	e.connect(r3)
	e.deliverAll()
	e.clk.Add(time.Minute)
	checkCost(t, "tick: one open room", e.db.Measure(func() { e.tick() }), "reads 11 {(empty query):1 roomSweeps:4 rooms/epochs:2 rooms/revocations:4} writes 1 {roomSweeps:1} tx 2/2")
	e.disconnect(s2)
	checkCost(t, "webhook participant.left", e.db.Measure(func() { e.deliverAll() }), "reads 6 {providerInbox:2 roomLocators:1 rooms/epochs:1 rooms/epochs/admissions:1 rooms/epochs/connections:1} writes 4 {providerInbox:2 rooms/epochs:1 rooms/epochs/connections:1} tx 2/2")
	var calls int
	checkCost(t, "enter: reconnect after leaving", e.db.Measure(func() { _, calls = e.admit("u2") }), "reads 22 {entryAttempts:4 meetings:1 rooms:4 rooms/epochs:7 rooms/epochs/admissions:3 rooms/revocations:3} writes 9 {entryAttempts:3 rooms/epochs:3 rooms/epochs/admissions:3} tx 4/4")
	t.Logf("reconnect took %d room_enter calls", calls)
	e.clk.Add(40 * time.Minute) // past the end and the 10-minute extension
	ticks := 0
	checkCost(t, "tick: close the room (all ticks)", e.db.Measure(func() {
		for closed := false; !closed && ticks < 10; ticks++ {
			closed = e.tick().Closed > 0
			e.clk.Add(time.Minute)
		}
	}), "reads 9 {(empty query):2 roomSweeps:3 rooms/epochs:2 rooms/revocations:2} writes 8 {roomSweeps:2 rooms/epochs:2 rooms/epochs/credentialLog:4} tx 2/2")
	t.Logf("close took %d ticks", ticks)
	checkCost(t, "tick: nothing queued", e.db.Measure(func() { e.tick() }), "reads 3 {(empty query):3} writes 0 {} tx 0/0")
}

// TestRoomRetryCosts pins what one contention retry of every transaction
// adds to an entry: reads are billed twice, writes once.
func TestRoomRetryCosts(t *testing.T) {
	e := newCostEnv(t, 30*time.Minute)
	e.clk.Add(5 * time.Minute)
	e.admit("u1")
	e.db.RetryFirstAttempt = true
	checkCost(t, "enter: next person, every tx retried", e.db.Measure(func() { e.admit("u2") }), "reads 43 {entryAttempts:8 meetings:2 rooms:8 rooms/epochs:13 rooms/epochs/admissions:6 rooms/revocations:6} writes 9 {entryAttempts:3 rooms/epochs:3 rooms/epochs/admissions:3} tx 4/8")
}

// TestTypicalSessionCost: 6 people, a 30-minute call, each reconnects once,
// no recording; Tick runs every minute from the start until the room is
// closed. Each person's page calls room_state once when the room is shown.
func TestTypicalSessionCost(t *testing.T) {
	e := newCostEnv(t, 30*time.Minute)
	users := []string{"u1", "u2", "u3", "u4", "u5", "u6"}
	sessions := map[string]string{}
	enterCalls := 0
	minute := func() {
		e.clk.Add(time.Minute)
		e.tick()
		e.deliverAll()
	}
	total := e.db.Measure(func() {
		e.clk.Add(5 * time.Minute) // the scheduled start
		for _, u := range users {
			e.state(u)
			res, n := e.admit(u)
			enterCalls += n
			sessions[u] = e.connect(res)
		}
		e.deliverAll()
		for range 10 {
			minute()
		}
		for _, u := range users { // a dropped connection, then a rejoin
			e.disconnect(sessions[u])
			e.deliverAll()
			res, n := e.admit(u)
			enterCalls += n
			sessions[u] = e.connect(res)
			e.deliverAll()
		}
		for range 19 { // to the scheduled end
			minute()
		}
		checkCost(t, "tick: 6 people mid-call", e.db.Measure(func() { e.clk.Add(time.Minute); e.tick() }), "reads 26 {(empty query):1 roomSweeps:4 rooms/epochs:3 rooms/epochs/connections:6 rooms/revocations:12} writes 8 {roomSweeps:1 rooms/epochs:1 rooms/epochs/connections:6} tx 3/3")
		for _, u := range users {
			e.disconnect(sessions[u])
		}
		e.deliverAll()
		for range 12 { // the extension and the close
			minute()
		}
	})
	t.Logf("room_enter calls: %d", enterCalls)
	checkCost(t, "typical session (6 people, 30 min)", total, "reads 1287 {(empty query):63 entryAttempts:48 meetings:12 providerInbox:48 roomLocators:25 roomSweeps:128 rooms:60 rooms/epochs:214 rooms/epochs/admissions:59 rooms/epochs/connections:204 rooms/revocations:426} writes 482 {entryAttempts:36 meetings:1 providerInbox:48 roomLocators:1 roomSweeps:36 rooms:1 rooms/epochs:95 rooms/epochs/admissions:48 rooms/epochs/connections:204 rooms/epochs/credentialLog:12} tx 194/194")
}
