package roomagenda4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func TestNew(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("nil room accepted")
		}
	}()
	New(nil, nil)
}

func TestLogKeyIsUnderTheClientDeniedExtension(t *testing.T) {
	k := LogKey(loc, 3).String()
	if !strings.HasPrefix(k, "spaces/space1/ext/meetingus/") || !strings.HasSuffix(k, "/rooms/commitius~sess1/epochs/3/agendaAdjustments/log") {
		t.Fatal(k)
	}
}

func TestStamp(t *testing.T) {
	base := tStart.Add(5 * time.Second)
	if !stamp(base).Equal(base) || !stamp(base.Add(time.Nanosecond)).Equal(base.Add(time.Millisecond)) ||
		!stamp(base.Add(999*time.Microsecond)).Equal(base.Add(time.Millisecond)) {
		t.Fatal("stamp must round up to the millisecond")
	}
}

func TestValidPlan(t *testing.T) {
	good := basePlan(20 * time.Minute)
	gate := &room4meetingus.GateRecord{StartsAt: good.StartsAt, EndsAt: good.EndsAt}
	if !validPlan(good, loc, nil, Grace) || !validPlan(good, loc, gate, Grace) {
		t.Fatal("base plan invalid")
	}
	for name, mod := range map[string]func(p *c.AgendaPlan){
		"meeting":        func(p *c.AgendaPlan) { p.MeetingID = "other" },
		"no start":       func(p *c.AgendaPlan) { p.StartsAt = time.Time{} },
		"empty window":   func(p *c.AgendaPlan) { p.EndsAt = p.StartsAt },
		"long window":    func(p *c.AgendaPlan) { p.EndsAt = p.StartsAt.Add(maxWindow + time.Second) },
		"neg extension":  func(p *c.AgendaPlan) { p.Extension = -time.Second },
		"long extension": func(p *c.AgendaPlan) { p.Extension = maxExtension + time.Second },
		"short opening":  func(p *c.AgendaPlan) { p.Opening = Grace - time.Second },
		"no turn":        func(p *c.AgendaPlan) { p.TurnDuration = 0 },
		"neg duration":   func(p *c.AgendaPlan) { p.MinTurn = -1 },
		"huge duration":  func(p *c.AgendaPlan) { p.MaxPause = maxSlotDuration + 1 },
		"roster id":      func(p *c.AgendaPlan) { p.Roster = []string{"a b"} },
		"roster repeat":  func(p *c.AgendaPlan) { p.Roster = []string{"c-u1", "c-u1"} },
		"roster size":    func(p *c.AgendaPlan) { p.Roster = make([]string, maxRoster+1) },
		"order id":       func(p *c.AgendaPlan) { p.SpeakingOrder = []string{""} },
		"master outside": func(p *c.AgendaPlan) { p.MasterEligible = []string{"c-mentor1"} },
		"master id":      func(p *c.AgendaPlan) { p.MasterEligible = []string{"a b"} },
		"voter id":       func(p *c.AgendaPlan) { p.Voters = []string{"a b"} },
	} {
		p := good
		mod(&p)
		if validPlan(p, loc, nil, Grace) {
			t.Error(name)
		}
	}
	for name, g := range map[string]*room4meetingus.GateRecord{
		"start": {StartsAt: good.StartsAt.Add(time.Second), EndsAt: good.EndsAt},
		"end":   {StartsAt: good.StartsAt, EndsAt: good.EndsAt.Add(time.Second)},
	} {
		if validPlan(good, loc, g, Grace) {
			t.Error("gate", name)
		}
	}
	p := good
	p.SpeakingOrder = []string{"c-u3", "c-u3", "c-stranger"} // repeats and non-roster ids are ignored, not invalid
	if !validPlan(p, loc, nil, Grace) {
		t.Fatal("speaking order")
	}
}

// TestPlanRules: saved order, observers listed as voters, master eligibility,
// no closing.
func TestPlanRules(t *testing.T) {
	e := newEnv(t)
	p := basePlan(20 * time.Minute)
	p.SpeakingOrder = []string{"c-u3", "c-u1"}
	p.Voters = []string{"c-u1", "c-u2", "c-u3", "c-mentor1"}
	p.MasterEligible = []string{"c-u2"}
	p.Closing = 0
	e.plan.Set(p, nil)
	e.at(-4 * time.Minute)
	for i, u := range []string{"u1", "u2", "u3", "mentor1"} {
		e.join(u, i+1)
	}
	e.deliverAll()
	v := e.view("u1")
	ids := []string{}
	for _, s := range v.Timeline.Slots {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "opening,turn-c-u3,turn-c-u1,turn-c-u2" || v.Allowed.MasterSet {
		t.Fatal(ids, v.Allowed)
	}
	if mv := e.view("u2"); !mv.Allowed.MasterSet {
		t.Fatal("eligible member")
	}
	e.at(70 * time.Second)
	e.applied("mentor1", KindEarlyEndPropose) // a listed observer votes
}

func TestAuthorization(t *testing.T) {
	e := started(t)
	e.applied("u2", KindEarlyEndPropose)
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		switch q.UserID {
		case "stranger", "u2": // u2 is removed from the group mid-session
			return c.EntryDecision{Reason: c.ReasonNotFound}, nil
		case "broken":
			return c.EntryDecision{}, errors.New("authority down")
		}
		kind := c.KindMember
		if strings.HasPrefix(q.UserID, "mentor") {
			kind = c.KindMentor
		}
		return allow(q.UserID, q.At, kind), nil
	})
	rw0, _ := e.writes()
	for _, uid := range []string{"stranger", "u2"} {
		v, err := e.ag.Agenda(e.ctx, Request{UserID: uid, Location: loc})
		if err != nil || v.Reason != c.ReasonNotFound || v.Class != c.ClassPolicy || v.Timeline != nil || v.ETag != "" {
			t.Fatal(uid, v, err)
		}
		res, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: uid, Location: loc, RequestID: "unauthorised-req-1", Kind: KindPause})
		if err != nil || res.Outcome != OutcomeRefused || res.Reason != string(c.ReasonNotFound) || res.View.Timeline != nil {
			t.Fatal(uid, res, err)
		}
	}
	if rw, w := e.writes(); rw != rw0+2 || strings.Contains(w, "unauthorised") {
		t.Fatal("refused requests wrote")
	}
	// the removed member's earlier request stays; a member still sees it
	if v := e.view("u1"); len(v.Timeline.EarlyEnds) != 1 || v.Timeline.EarlyEnds[0].RequestedBy != "c-u2" {
		t.Fatal(v.Timeline.EarlyEnds)
	}
	// an observer reads the agenda
	if v := e.view("mentor1"); v.Viewer.ParticipantID != "c-mentor1" {
		t.Fatal(v)
	}
	if _, err := e.ag.Agenda(e.ctx, Request{UserID: "broken", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	for _, l := range []room4meetingus.Location{{Product: "unknown", SpaceID: space, MeetingID: meetingID}, {Product: noAgenda, SpaceID: space, MeetingID: meetingID}} {
		v, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: l})
		res, aerr := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: l, RequestID: "no-agenda-request", Kind: KindPause})
		if err != nil || v.Reason != c.ReasonNotFound || aerr != nil || res.Reason != string(c.ReasonNotFound) {
			t.Fatal(l, v, err, res, aerr)
		}
	}
}

type denyAgenda struct{}

func (denyAgenda) AllowUser(_ context.Context, op room4meetingus.Op, _ string) (bool, time.Duration) {
	return op != room4meetingus.OpAgenda && op != room4meetingus.OpAgendaAdjust, 3 * time.Second
}
func (denyAgenda) AllowRoom(context.Context, room4meetingus.Op, room4meetingus.Location) (bool, time.Duration) {
	return true, 0
}

func TestRateLimited(t *testing.T) {
	e := newEnv(t, room4meetingus.WithRateLimiter(denyAgenda{}))
	var rl *room4meetingus.RateLimitedError
	if _, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); !errors.As(err, &rl) || rl.RetryAfter != 3*time.Second {
		t.Fatal(err)
	}
	if _, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "limited-request-1", Kind: KindPause}); !errors.As(err, &rl) {
		t.Fatal(err)
	}
	if e.plan.Calls() != 0 {
		t.Fatal("a limited request read")
	}
}

// TestReadWritesNothing: reads (many viewers, concurrent, across the
// meeting) never run a read-write transaction and never write.
func TestReadWritesNothing(t *testing.T) {
	e := started(t)
	e.applied("u1", KindExtend60)
	rw0, w0 := e.writes()
	for d := 61 * time.Second; d < 25*time.Minute; d += 37 * time.Second {
		e.at(d)
		var wg sync.WaitGroup
		for _, u := range []string{"u1", "u2", "u3", "mentor1", "stranger"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := e.ag.Agenda(e.ctx, Request{UserID: u, Location: loc}); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	}
	if rw, w := e.writes(); rw != rw0 || w != w0 {
		t.Fatalf("the read path wrote: %d read-write transactions", rw-rw0)
	}
}

func TestReadFailures(t *testing.T) {
	e := started(t)
	fail := func(match string) {
		e.ag.cache.invalidate(loc)
		e.db.setFault(func(op, key string) error {
			if op == "read" && strings.Contains(key, match) {
				return errors.New("read failed")
			}
			return nil
		})
		defer e.db.setFault(nil)
		if _, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
			t.Fatal(match, err)
		}
	}
	fail("rooms/commitius~sess1/epochs") // gate + log
	fail("query/x")                      // connection facts
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.HasSuffix(key, "rooms/commitius~sess1") {
			return errors.New("read failed")
		}
		return nil
	})
	e.ag.cache.invalidate(loc)
	if _, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e.db.setFault(nil)
	if v := e.view("u1"); v.Timeline == nil {
		t.Fatal("a failed load must not be cached")
	}
	// a room whose current epoch has no gate is inconsistent storage
	e.put(room4meetingus.RoomKey(loc), &room4meetingus.RoomRecord{CurrentEpoch: 7})
	e.ag.cache.invalidate(loc)
	if _, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e.plan.Set(c.AgendaPlan{}, errors.New("plan down"))
	if _, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	if _, err := e.ag.Agenda(facadeless(), Request{UserID: "u1", Location: loc}); err == nil {
		t.Fatal("no database")
	}
}

// ---- cache ------------------------------------------------------------------

// gatedPlan blocks every AgendaPlan call until release is closed.
type gatedPlan struct {
	c.AgendaPlanSource
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	panics  bool
}

func (g *gatedPlan) AgendaPlan(ctx context.Context, tx c.ReadTx, s c.Subject) (c.AgendaPlan, error) {
	g.once.Do(func() { close(g.entered) })
	<-g.release
	if g.panics {
		panic("plan source exploded")
	}
	return g.AgendaPlanSource.AgendaPlan(ctx, tx, s)
}

func TestCacheTTLAndSingleFlight(t *testing.T) {
	e := started(t)
	e.ag.cache.invalidate(loc)
	calls := e.plan.Calls()
	a := e.view("u1")
	e.clk.Add(CacheTTL - time.Millisecond)
	b := e.view("u2")
	if a.Timeline.ServerNow != b.Timeline.ServerNow || e.plan.Calls() != calls+1 || a.ETag != e.view("u1").ETag {
		t.Fatal("within the TTL one snapshot serves everyone")
	}
	e.clk.Add(time.Millisecond)
	if c2 := e.view("u1"); c2.Timeline.ServerNow == a.Timeline.ServerNow || e.plan.Calls() != calls+2 {
		t.Fatal("the TTL elapsed")
	}
	// an applied adjustment invalidates at once
	v := e.applied("u1", KindPause)
	if w := e.view("u2"); !w.Timeline.Paused || w.Timeline.TimelineVersion != v.Timeline.TimelineVersion {
		t.Fatal("stale after an adjustment")
	}

	// single flight: concurrent readers share one load
	e.clk.Add(CacheTTL)
	g := &gatedPlan{AgendaPlanSource: e.plan, entered: make(chan struct{}), release: make(chan struct{})}
	e.ag = swapPlan(t, e, g)
	calls = e.plan.Calls()
	var wg sync.WaitGroup
	views := make([]View, 6)
	for i := range views {
		wg.Add(1)
		go func() {
			defer wg.Done()
			views[i], _ = e.ag.Agenda(e.ctx, Request{UserID: []string{"u1", "u2", "u3"}[i%3], Location: loc})
		}()
	}
	<-g.entered
	time.Sleep(20 * time.Millisecond) // let the others queue behind the leader
	close(g.release)
	wg.Wait()
	if e.plan.Calls() != calls+1 {
		t.Fatalf("%d loads", e.plan.Calls()-calls)
	}
	for _, v := range views {
		if v.Timeline == nil || v.Timeline.ServerNow != views[0].Timeline.ServerNow {
			t.Fatal(v)
		}
	}
}

func TestCacheWaitersAndPanics(t *testing.T) {
	e := started(t)
	e.clk.Add(CacheTTL)
	g := &gatedPlan{AgendaPlanSource: e.plan, entered: make(chan struct{}), release: make(chan struct{}), panics: true}
	e.ag = swapPlan(t, e, g)
	leader := make(chan any)
	go func() {
		defer func() { leader <- recover() }()
		_, _ = e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc})
	}()
	<-g.entered
	// a waiter whose request is cancelled gives up; the load goes on
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	if _, err := e.ag.Agenda(ctx, Request{UserID: "u2", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	waiter := make(chan error)
	go func() {
		defer func() {
			if recover() != nil { // it arrived after the leader settled and led a load of its own
				waiter <- errLoadPanicked
			}
		}()
		_, err := e.ag.Agenda(e.ctx, Request{UserID: "u3", Location: loc})
		waiter <- err
	}()
	time.Sleep(20 * time.Millisecond)
	close(g.release)
	if p := <-leader; p == nil {
		t.Fatal("the leader's panic must propagate")
	}
	if err := <-waiter; err != nil && !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err) // released with errLoadPanicked, or (if it arrived late) a fresh load that panicked too
	}
}

func TestCacheEvictsStaleRooms(t *testing.T) {
	e := started(t)
	other := room4meetingus.Location{Product: product, SpaceID: space, MeetingID: "sess2"}
	if v, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: other}); err != nil || v.Reason != c.ReasonScheduleUnavailable {
		t.Fatal(v, err) // the plan names sess1
	}
	e.clk.Add(CacheTTL)
	e.ag.cache.invalidate(loc)
	e.view("u1")
	e.ag.cache.mu.Lock()
	_, kept := e.ag.cache.entries[other]
	e.ag.cache.mu.Unlock()
	if kept {
		t.Fatal("a stale room was not evicted")
	}
}

// swapPlan rebuilds the agenda service over a room service whose product
// binding uses src (the room service is otherwise unchanged).
func swapPlan(t *testing.T, e *env, src c.AgendaPlanSource) *Service {
	t.Helper()
	b, _ := e.svc.Product(product)
	b.Agenda = src
	svc, err := room4meetingus.New(room4meetingus.WithClock(e.clk.Now), room4meetingus.WithTransport(account, "test", e.tr),
		room4meetingus.WithAliasKey(aliasSecret()), room4meetingus.WithIntentRecovery(recovery{}), room4meetingus.WithProduct(b),
		room4meetingus.WithRateLimiter(allowAll{}))
	if err != nil {
		t.Fatal(err)
	}
	return New(svc, e.feed)
}

// ---- version and etag ------------------------------------------------------

func strippedJSON(t *testing.T, v View) string {
	t.Helper()
	tl := *v.Timeline
	tl.ServerNow, tl.EffectiveNow = "", ""
	tl.SlotElapsedMs, tl.SlotRemainingMs, tl.MeetingElapsedMs, tl.MeetingRemainingMs = 0, 0, 0, 0
	b, err := json.Marshal(struct {
		T agenda.Timeline
		A Allowed
		V Viewer
		P bool
	}{tl, *v.Allowed, *v.Viewer, *v.PlanPinned})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestETagAndVersionAreChangeDetectors walks a meeting in 5 s steps with
// joins, late and on-time evidence, leaves and adjustments: for every
// viewer, equal etags mean equal views (clock readings aside), the etag
// changes whenever the view does, timelineVersion changes whenever the
// timeline does, and it never decreases.
func TestETagAndVersionAreChangeDetectors(t *testing.T) {
	e := newEnv(t)
	events := map[time.Duration]func(){
		-4 * time.Minute:   func() { e.join("u1", 1); e.join("u2", 2); e.join("mentor1", 3) },
		-235 * time.Second: func() { e.deliverAll() },
		-10 * time.Second:  func() { e.join("u3", 4) },
		0:                  func() { e.applied("u2", KindMasterSet) },
		20 * time.Second:   func() { e.deliverAll() },
		90 * time.Second:   func() { e.applied("u2", KindExtend60) },
		120 * time.Second:  func() { e.applied("u2", KindPause) },
		200 * time.Second:  func() { e.applied("u2", KindResume) },
		300 * time.Second:  func() { e.applied("u2", KindSkip) },
		400 * time.Second:  func() { e.leave("u1") },
		420 * time.Second:  func() { e.deliverAll() },
		500 * time.Second:  func() { e.applied("u3", KindEarlyEndPropose) },
		540 * time.Second:  func() {},
		700 * time.Second:  func() { e.applied("u2", KindEarlyEndPropose) },
		705 * time.Second:  func() { e.applied("u3", KindEarlyEndVote) },
	}
	prev := map[string]View{}
	changes, same := 0, 0
	for d := -5 * time.Minute; d <= 31*time.Minute; d += 5 * time.Second {
		e.at(d)
		if f, ok := events[d]; ok {
			f()
		}
		e.ag.cache.invalidate(loc)
		for _, u := range []string{"u1", "u2", "mentor1"} {
			v := e.view(u)
			p, ok := prev[u]
			prev[u] = v
			if !ok {
				continue
			}
			sv, sp := strippedJSON(t, v), strippedJSON(t, p)
			if (v.ETag == p.ETag) != (sv == sp) {
				t.Fatalf("%v %s: etag equal %v, view equal %v\n%s\n%s", d, u, v.ETag == p.ETag, sv == sp, sp, sv)
			}
			tv, tp := *v.Timeline, *p.Timeline
			tv.ServerNow, tv.EffectiveNow, tv.SlotElapsedMs, tv.SlotRemainingMs, tv.MeetingElapsedMs, tv.MeetingRemainingMs = "", "", 0, 0, 0, 0
			tp.ServerNow, tp.EffectiveNow, tp.SlotElapsedMs, tp.SlotRemainingMs, tp.MeetingElapsedMs, tp.MeetingRemainingMs = "", "", 0, 0, 0, 0
			bv, _ := json.Marshal(tv)
			bp, _ := json.Marshal(tp)
			if string(bv) != string(bp) && v.Timeline.TimelineVersion == p.Timeline.TimelineVersion {
				t.Fatalf("%v %s: the timeline changed under version %d\n%s\n%s", d, u, v.Timeline.TimelineVersion, bp, bv)
			}
			if v.Timeline.TimelineVersion < p.Timeline.TimelineVersion {
				t.Fatalf("%v %s: version decreased", d, u)
			}
			if sv == sp {
				same++
			} else {
				changes++
			}
		}
	}
	if changes < 30 || same < 300 {
		t.Fatalf("exercised too little: %d changes, %d unchanged", changes, same)
	}
}

// ---- no wall clock ----------------------------------------------------------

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
	if len(wallClockUses(t, "x.go", "package x\nimport \"time\"\nvar a, b = time.Now(), time.Since\n")) != 2 ||
		len(wallClockUses(t, "x.go", "package x\nimport \"time\"\nfunc f(t time.Time) bool { return t.After(t) }\n")) != 0 {
		t.Fatal("checker")
	}
}

func TestSourceNeverReadsWallClock(t *testing.T) {
	checked := 0
	for _, dir := range []string{".", "../agenda4meetingus", "../room4meetingus", "../feed4meetingus", "../contract4meetingus",
		"../consent4meetingus", "../consent4meetingus/consenttest", "../consentstore4meetingus", "../roomconsent4meetingus"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, en := range entries {
			if en.IsDir() || !strings.HasSuffix(en.Name(), ".go") || strings.HasSuffix(en.Name(), "_test.go") {
				continue
			}
			b, _ := os.ReadFile(filepath.Join(dir, en.Name()))
			if uses := wallClockUses(t, en.Name(), string(b)); len(uses) > 0 {
				t.Errorf("%s uses %v; use the injected clock", filepath.Join(dir, en.Name()), uses)
			}
			checked++
		}
	}
	if checked < 30 {
		t.Fatal("sources not found", checked)
	}
}
