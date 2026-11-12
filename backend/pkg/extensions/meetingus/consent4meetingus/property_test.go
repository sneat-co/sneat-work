package consent4meetingus_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus/consenttest"
)

// world is one random scenario: a disclosure that changes (with a strictly
// increasing version, hashes drawn from a small pool so A->B->A happens
// without superseded events) and occurrences that get rescheduled.
type world struct {
	r      *rand.Rand
	cur    c.Disclosure
	starts map[c.OccurrenceID]time.Time
	occs   []c.OccurrenceID
}

func newWorld(r *rand.Rand) *world {
	return &world{
		r: r, cur: discV(1, "hA"),
		starts: map[c.OccurrenceID]time.Time{"occ-1": startA, "occ-2": startB, "occ-3": startA.Add(72 * time.Hour)},
		occs:   []c.OccurrenceID{"occ-1", "occ-2", "occ-3"},
	}
}

func (w *world) change() {
	w.cur = discV(w.cur.Version+1, []string{"hA", "hB", "hC"}[w.r.Intn(3)])
}
func (w *world) occ() c.OccurrenceID { return w.occs[w.r.Intn(len(w.occs))] }

// genStream builds a valid stream for u by applying random commands: skewed
// clocks (claimed instants may go backwards), replays with new instants,
// answers to the pending ask and arbitrary answers, withdrawals, disclosure
// changes with and without superseded events, reschedules.
func (w *world) genStream(u c.UserID) []c.Event {
	r := w.r
	var evs []c.Event
	var issued []c.Command
	n := 2 + r.Intn(12)
	for i := 0; i < n; i++ {
		o := w.occ()
		cmd := c.Command{ID: fmt.Sprintf("%s-%d", u, i), User: u, At: at(r.Intn(26) - 5), Cause: userCause(u), Disclosure: w.cur, OccurrenceStart: w.starts[o]}
		switch r.Intn(10) {
		case 0, 1:
			cmd.Type, cmd.Cause = c.CmdAsk, c.Cause{Kind: c.CauseSystem}
			cmd.Scope = c.Scope{Kind: []c.ScopeKind{c.ScopeSeries, c.ScopeCall}[r.Intn(2)], Occurrence: o}
		case 2, 3, 4: // yes: usually to the pending ask
			cmd.Type, cmd.Answer = c.CmdAnswer, c.AnswerYes
			if p := c.Derive(evs).PendingAsk; p != nil && r.Intn(5) > 0 {
				cmd.Disclosure, cmd.OccurrenceStart = p.Disclosure, p.OccurrenceStart
				cmd.Scope = c.Scope{Kind: c.ScopeSeries}
				if p.Scope.Kind == c.ScopeCall || r.Intn(2) == 0 {
					cmd.Scope = c.Scope{Kind: c.ScopeCall, Occurrence: p.Scope.Occurrence}
				}
			} else {
				cmd.Scope = []c.Scope{{Kind: c.ScopeSeries}, {Kind: c.ScopeCall, Occurrence: o}}[r.Intn(2)]
			}
		case 5:
			cmd.Type, cmd.Answer = c.CmdAnswer, c.AnswerNo
			cmd.Scope = []c.Scope{{Kind: c.ScopeNone}, {Kind: c.ScopeCall, Occurrence: o}}[r.Intn(2)]
		case 6:
			cmd.Type = c.CmdWithdraw
			cmd.Scope = []c.Scope{{Kind: c.ScopeSeries}, {Kind: c.ScopeCall, Occurrence: o}}[r.Intn(2)]
		case 7: // disclosure change, sometimes recorded as superseded, sometimes not
			w.change()
			if r.Intn(2) == 0 {
				cmd.Type, cmd.Cause, cmd.Disclosure = c.CmdSupersede, c.Cause{Kind: c.CauseDisclosureChange}, w.cur
			} else {
				continue
			}
		case 8: // reschedule
			w.starts[o] = w.starts[o].Add(time.Duration(1+r.Intn(5)) * time.Hour)
			continue
		default: // retry of an earlier command with a new instant
			if len(issued) == 0 {
				continue
			}
			cmd = issued[r.Intn(len(issued))]
			cmd.At = at(r.Intn(40) - 10)
		}
		if out, err := c.Apply(evs, cmd); err == nil {
			if !c.Replayed(evs, out) {
				evs = append(evs, out...)
			}
		}
		issued = append(issued, cmd)
	}
	return evs
}

// naive is an independent oracle: it does not share code with Effective. It
// works from the end of the stream backwards over plain predicates.
func naive(evs []c.Event, o c.Occurrence, cur c.Disclosure, at time.Time) bool {
	counts := func(e c.Event) bool { // a call-level yes that counts
		return e.Type == c.EventAnswered && e.Answer == c.AnswerYes && e.Scope.Kind == c.ScopeCall &&
			e.Scope.Occurrence == o.ID && !e.At.After(at) && e.OccurrenceStart.Equal(o.Start)
	}
	isBlock := func(e c.Event) bool {
		callRef := e.Scope.Kind == c.ScopeCall && e.Scope.Occurrence == o.ID
		return callRef && (e.Type == c.EventWithdrawn || e.Type == c.EventAnswered && e.Answer == c.AnswerNo)
	}
	// 1. a call-level block with no counting call yes after it wins.
	for i := len(evs) - 1; i >= 0; i-- {
		if counts(evs[i]) {
			break
		}
		if isBlock(evs[i]) {
			return false
		}
	}
	// 2. the last deciding event must be a counting yes under the current disclosure.
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		switch {
		case e.Type == c.EventWithdrawn && e.Scope.Kind == c.ScopeSeries,
			e.Type == c.EventAnswered && e.Scope.Kind == c.ScopeNone:
			return false
		case counts(e), e.Type == c.EventAnswered && e.Scope.Kind == c.ScopeSeries && !e.At.After(at):
			if e.Disclosure != cur || cur.Hash == "" {
				return false
			}
			for _, later := range evs[i+1:] { // a later supersede to other content lapses it
				if later.Type == c.EventSuperseded && later.Disclosure != e.Disclosure {
					return false
				}
			}
			return true
		}
	}
	return false
}

func TestProperties_AgainstIndependentOracle(t *testing.T) {
	users := []c.UserID{"a", "b", "c", "d", "e"}
	r := rand.New(rand.NewSource(20261112))
	allowed, blockedChecks := 0, 0
	for iter := 0; iter < 4000; iter++ {
		w := newWorld(r)
		per := map[c.UserID][]c.Event{}
		for _, u := range users {
			per[u] = w.genStream(u)
		}
		o := c.Occurrence{ID: w.occ()}
		o.Start = w.starts[o.ID]
		now := []time.Time{at(10), at(100)}[r.Intn(2)]
		cur := w.cur
		pop := users[:1+r.Intn(len(users))]

		want := true
		for _, u := range pop {
			if got, exp := c.Effective(per[u], o, cur, now).Consented, naive(per[u], o, cur, now); got != exp {
				t.Fatalf("iter %d user %s: Effective=%v oracle=%v\n%+v", iter, u, got, exp, per[u])
			}
			want = want && naive(per[u], o, cur, now)
		}
		ok, n := c.MayRecord(pop, per, o, cur, now)
		if ok != want || ok != (n == 0) || ok != (len(c.BlockingDetail(pop, per, o, cur, now)) == 0) {
			t.Fatalf("iter %d: MayRecord=%v/%d oracle=%v", iter, ok, n, want)
		}
		if ok {
			allowed++
		}

		// Adding a member with no consent never enables recording; adding anyone never turns no into yes.
		per["stranger"] = nil
		if ok2, _ := c.MayRecord(append(slices.Clone(pop), "stranger"), per, o, cur, now); ok2 {
			t.Fatal("adding a non-consenting member enabled recording")
		}
		for _, u := range users {
			if !ok {
				if ok2, _ := c.MayRecord(append(slices.Clone(pop), u), per, o, cur, now); ok2 {
					t.Fatal("adding a member turned no into yes")
				}
			}
		}

		for _, u := range pop {
			// Withdrawing: always accepted, whatever the clock says; afterwards the user
			// blocks and the population cannot record, even at an earlier `at`.
			for _, sc := range []c.Scope{{Kind: c.ScopeSeries}, {Kind: c.ScopeCall, Occurrence: o.ID}} {
				wd := c.Command{ID: "wd-final", Type: c.CmdWithdraw, User: u, Scope: sc, At: at(r.Intn(400) - 200), Cause: userCause(u)}
				out, err := c.Apply(per[u], wd)
				if err != nil {
					t.Fatalf("withdrawal refused: %v", err)
				}
				per2 := map[c.UserID][]c.Event{}
				for k, v := range per {
					per2[k] = v
				}
				per2[u] = append(slices.Clone(per[u]), out...)
				for _, a := range []time.Time{now, at(-1000), at(1000)} {
					if ok2, _ := c.MayRecord(pop, per2, o, cur, a); ok2 {
						t.Fatalf("withdrawn member %s left the population recordable (at %v)", u, a)
					}
				}
			}
			// "No": always accepted, with or without a matching ask, and then blocks.
			for _, sc := range []c.Scope{{Kind: c.ScopeNone}, {Kind: c.ScopeCall, Occurrence: o.ID}, {Kind: c.ScopeCall}, {}} {
				no := c.Command{ID: "no-final", Type: c.CmdAnswer, Answer: c.AnswerNo, User: u, Scope: sc, Disclosure: discV(99, "zz"),
					OccurrenceStart: o.Start, At: at(r.Intn(400) - 200), Cause: userCause(u)}
				out, err := c.Apply(per[u], no)
				if err != nil {
					t.Fatalf("no refused: %v", err)
				}
				if d := c.Effective(append(slices.Clone(per[u]), out...), o, cur, now); d.Consented {
					t.Fatalf("a recorded no left consent in force: %+v", d)
				}
			}

			// A series yes never turns a call-level refusal/withdrawal for o into consent for o.
			if callLevelBlock(per[u], o.ID) {
				blockedChecks++
				for _, d := range []c.Disclosure{cur, discV(cur.Version+1, "hA")} {
					evs := slices.Clone(per[u])
					evs = mustApply(t, evs, c.Command{ID: "ask-final", Type: c.CmdAsk, User: u, Scope: c.Scope{Kind: c.ScopeSeries, Occurrence: o.ID},
						Disclosure: d, OccurrenceStart: o.Start, At: at(60), Cause: c.Cause{Kind: c.CauseSystem}})
					evs = mustApply(t, evs, c.Command{ID: "yes-final", Type: c.CmdAnswer, Answer: c.AnswerYes, User: u, Scope: c.Scope{Kind: c.ScopeSeries},
						Disclosure: d, At: at(61), Cause: userCause(u)})
					if dec := c.Effective(evs, o, d, at(100)); dec.Consented {
						t.Fatalf("series yes revived a call-level block: %+v", dec)
					}
				}
			}
		}

		// A changed disclosure (even back to earlier content, with a higher
		// version, and without any superseded event) invalidates every earlier consent.
		for _, h := range []string{"hA", "hB", "hC", "changed"} {
			changed := discV(cur.Version+1, h)
			for _, u := range users {
				if c.Effective(per[u], o, changed, now).Consented {
					t.Fatalf("consent survived a disclosure change to %s", h)
				}
			}
		}
	}
	if allowed == 0 || blockedChecks == 0 {
		t.Fatalf("generator is vacuous: allowed=%d blockedChecks=%d", allowed, blockedChecks)
	}
}

// callLevelBlock: the latest call-level event for occ is a refusal or withdrawal.
func callLevelBlock(evs []c.Event, occ c.OccurrenceID) bool {
	blocked := false
	for _, e := range evs {
		if e.Scope.Kind != c.ScopeCall || e.Scope.Occurrence != occ {
			continue
		}
		switch {
		case e.Type == c.EventWithdrawn, e.Type == c.EventAnswered && e.Answer == c.AnswerNo:
			blocked = true
		case e.Type == c.EventAnswered && e.Answer == c.AnswerYes:
			blocked = false
		}
	}
	return blocked
}

// Shuffled streams give the ordered answer; duplicated, foreign, unknown,
// gapped or otherwise corrupted streams never give consent.
func TestProperties_ShuffledDuplicatedCorrupted(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	muts := []func(e *c.Event){
		func(e *c.Event) { e.User = "mallory" },
		func(e *c.Event) { e.Type = "revoked" },
		func(e *c.Event) { e.At = time.Time{} },
		func(e *c.Event) { e.Purpose = "audience" },
		func(e *c.Event) { e.CommandID = "free text" },
		func(e *c.Event) { e.Seq = 0 },
		func(e *c.Event) { e.Scope = c.Scope{Kind: "q", Occurrence: "x"}; e.Type = c.EventWithdrawn },
	}
	checked, consenting := 0, 0
	for iter := 0; iter < 3000; iter++ {
		w := newWorld(r)
		evs := w.genStream("a")
		if len(evs) == 0 {
			continue
		}
		o := c.Occurrence{ID: w.occ()}
		o.Start = w.starts[o.ID]
		want := c.Effective(evs, o, w.cur, at(100))
		if want.Consented {
			consenting++
		}
		// shuffled == ordered
		sh := slices.Clone(evs)
		r.Shuffle(len(sh), func(i, j int) { sh[i], sh[j] = sh[j], sh[i] })
		if got := c.Effective(sh, o, w.cur, at(100)); got != want {
			t.Fatalf("shuffle changed the answer: %+v vs %+v", got, want)
		}
		bad := map[string][]c.Event{}
		dup := slices.Clone(evs)
		dup = append(dup, evs[r.Intn(len(evs))])
		bad["duplicate"] = dup
		for i, m := range muts {
			cp := slices.Clone(evs)
			m(&cp[r.Intn(len(cp))])
			bad[fmt.Sprintf("mutation %d", i)] = cp
		}
		if len(evs) > 1 {
			cp := slices.Clone(evs)
			i := r.Intn(len(cp) - 1) // never the last: dropping the tail is still a valid stream
			bad["gap"] = append(cp[:i], cp[i+1:]...)
		}
		for name, b := range bad {
			checked++
			if d := c.Effective(b, o, w.cur, at(100)); d.Consented {
				t.Fatalf("%s: corrupted stream consented: %+v", name, d)
			}
			if ok, _ := c.MayRecord([]c.UserID{"a"}, map[c.UserID][]c.Event{"a": b}, o, w.cur, at(100)); ok {
				t.Fatalf("%s: MayRecord accepted a corrupted stream", name)
			}
		}
	}
	if checked == 0 || consenting == 0 {
		t.Fatalf("vacuous: checked=%d consenting=%d", checked, consenting)
	}
}

// chaos fails RunTx at random: with conflicts, with hard errors, or by
// running fn but reporting failure before the commit.
type chaos struct {
	*consenttest.Memory
	r *rand.Rand
}

func (k chaos) RunTx(ctx context.Context, fn func(context.Context, c.ReadWriter) error) error {
	switch k.r.Intn(4) {
	case 0:
		return c.ErrSequenceConflict
	case 1:
		return errors.New("transient")
	case 2:
		_ = k.Memory.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
			_ = fn(ctx, rw)
			return errors.New("abort before commit") // fn ran, nothing committed
		})
		return c.ErrSequenceConflict
	}
	return k.Memory.RunTx(ctx, fn)
}

// A blocking command always ends persisted or returns ErrBlockingNotPersisted
// (and then nothing was persisted).
func TestProperties_BlockingEndsPersistedOrTyped(t *testing.T) {
	r := rand.New(rand.NewSource(99))
	persisted, typed := 0, 0
	for iter := 0; iter < 1500; iter++ {
		s := consenttest.NewMemory()
		w := newWorld(r)
		for _, e := range w.genStream("u") {
			if err := s.RunTx(context.Background(), func(ctx context.Context, rw c.ReadWriter) error {
				return rw.Append(ctx, key, e.Seq-1, []c.Event{e})
			}); err != nil {
				t.Fatal(err)
			}
		}
		before := s.Head(key)
		var cmd c.Command
		if r.Intn(2) == 0 {
			cmd = wdCmd("blk-1", c.Scope{Kind: c.ScopeSeries}, r.Intn(30)-10)
		} else {
			cmd = ansCmd("blk-1", c.Scope{Kind: c.ScopeCall, Occurrence: "occ-1"}, c.AnswerNo, "hA", r.Intn(30)-10)
		}
		_, err := c.Submit(context.Background(), chaos{Memory: s, r: r}, key, cmd)
		switch {
		case err == nil:
			persisted++
			evs := s.Events(key)
			if len(evs) != before+1 || evs[len(evs)-1].CommandID != "blk-1" {
				t.Fatalf("reported success but not persisted: %v", evs)
			}
		case errors.Is(err, c.ErrBlockingNotPersisted):
			typed++
			if s.Head(key) != before {
				t.Fatal("typed failure but the command was persisted")
			}
		default:
			t.Fatalf("blocking command ended with an untyped error: %v", err)
		}
	}
	if persisted == 0 || typed == 0 {
		t.Fatalf("vacuous: persisted=%d typed=%d", persisted, typed)
	}
}
