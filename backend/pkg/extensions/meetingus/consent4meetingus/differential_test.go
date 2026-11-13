package consent4meetingus_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// differentialCases is the default run's size; `go test -tags slow` runs
// 300k (differential_slow_test.go).
var differentialCases = 30000

// The PR 81 round 2 reviewer's differential test, kept: random streams,
// half built through Apply and half raw (supersedes included), two calls
// that move and move back between two starts, several current disclosures
// at once (EffectiveAny, as the room uses: locales, call and series
// prompts, text-digest edits under one version), instants before, between
// and after the events. The summary must decide EXACTLY as the whole
// stream: never grant where it does not, never refuse where it grants.
func TestSummaryDifferential(t *testing.T) {
	r := rand.New(rand.NewSource(81))
	occs := []c.OccurrenceID{"X", "Y"}
	starts := []time.Time{startA, startA.Add(time.Hour)}
	hashes := []string{"h1", "h2", "h3"}
	disc := func() c.Disclosure {
		return c.Disclosure{Version: 1 + r.Intn(3), Hash: hashes[r.Intn(3)], Kind: c.KindGroup}
	}
	user := c.Cause{Kind: c.CauseUser, By: "u"}
	checked, consented, viaApply := 0, 0, 0
	for iter := 0; iter < differentialCases; iter++ {
		var evs []c.Event
		n := 1 + r.Intn(9)
		when := startA.Add(-time.Hour)
		useApply := iter%2 == 0
		for i := 0; i < n; i++ {
			when = when.Add(time.Duration(r.Intn(3)) * time.Minute)
			occ, st := occs[r.Intn(2)], starts[r.Intn(2)]
			id := fmt.Sprintf("c%d", i)
			if useApply {
				var cmd c.Command
				switch r.Intn(6) {
				case 0, 1: // ask + yes
					d := disc()
					sc := c.Scope{Kind: c.ScopeSeries, Occurrence: occ}
					call := r.Intn(2) == 0
					if call {
						sc.Kind = c.ScopeCall
					}
					o, err := c.Apply(evs, c.Command{ID: id + "a", Type: c.CmdAsk, User: "u", Scope: sc, Disclosure: d, OccurrenceStart: st, At: when,
						Cause: c.Cause{Kind: c.CauseUser, By: "x"}})
					if err != nil {
						continue
					}
					evs = append(evs, o...)
					cmd = c.Command{ID: id, Type: c.CmdAnswer, User: "u", Answer: c.AnswerYes, Scope: c.Scope{Kind: c.ScopeSeries}, Disclosure: d, At: when, Cause: user}
					if call {
						cmd.Scope, cmd.OccurrenceStart = c.Scope{Kind: c.ScopeCall, Occurrence: occ}, st
					}
				case 2:
					cmd = c.Command{ID: id, Type: c.CmdAnswer, User: "u", Answer: c.AnswerNo, Scope: c.Scope{Kind: c.ScopeNone}, At: when, Cause: user}
				case 3:
					cmd = c.Command{ID: id, Type: c.CmdAnswer, User: "u", Answer: c.AnswerNo, Scope: c.Scope{Kind: c.ScopeCall, Occurrence: occ},
						OccurrenceStart: st, At: when, Cause: user}
				case 4:
					cmd = c.Command{ID: id, Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeSeries}, At: when, Cause: user}
				case 5:
					cmd = c.Command{ID: id, Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeCall, Occurrence: occ}, At: when, Cause: user}
				}
				if o, err := c.Apply(evs, cmd); err == nil {
					evs = append(evs, o...)
				}
				continue
			}
			e := c.Event{Seq: len(evs) + 1, CommandID: "r" + id, Purpose: c.PurposeRecording, User: "u", At: when, ClaimedAt: when, Cause: user}
			switch r.Intn(7) {
			case 0:
				e.Type, e.Answer, e.Scope, e.Disclosure = c.EventAnswered, c.AnswerYes, c.Scope{Kind: c.ScopeSeries}, disc()
			case 1:
				e.Type, e.Answer, e.Scope, e.Disclosure, e.OccurrenceStart = c.EventAnswered, c.AnswerYes, c.Scope{Kind: c.ScopeCall, Occurrence: occ}, disc(), st
			case 2:
				e.Type, e.Answer, e.Scope = c.EventAnswered, c.AnswerNo, c.Scope{Kind: c.ScopeNone}
			case 3:
				e.Type, e.Answer, e.Scope, e.OccurrenceStart = c.EventAnswered, c.AnswerNo, c.Scope{Kind: c.ScopeCall, Occurrence: occ}, st
			case 4:
				e.Type, e.Scope = c.EventWithdrawn, c.Scope{Kind: c.ScopeSeries}
			case 5:
				e.Type, e.Scope = c.EventWithdrawn, c.Scope{Kind: c.ScopeCall, Occurrence: occ}
			case 6:
				e.Type, e.Disclosure, e.Cause = c.EventSuperseded, disc(), c.Cause{Kind: c.CauseDisclosureChange}
			}
			evs = append(evs, e)
		}
		if len(evs) == 0 || !c.ValidStream(evs, "u") {
			continue
		}
		if useApply {
			viaApply++
		}
		for _, o := range occs {
			sum := c.Decisive(c.SeriesDecisive(evs), c.CallDecisive(evs, o))
			for _, st := range starts { // the call where it was, moved, moved back
				occ := c.Occurrence{ID: o, Start: st}
				qat := startA.Add(time.Duration(r.Intn(30)-45) * time.Minute)
				if r.Intn(2) == 0 {
					qat = startA.Add(24 * time.Hour)
				}
				currents := []c.Disclosure{disc()}
				for r.Intn(2) == 0 && len(currents) < 4 {
					currents = append(currents, disc())
				}
				full := c.EffectiveAny(evs, "u", occ, currents, qat)
				part := c.EffectiveAny(sum, "u", occ, currents, qat)
				checked++
				if full.Consented {
					consented++
				}
				if part.Consented != full.Consented || part.Reason != full.Reason {
					var b strings.Builder
					for _, e := range evs {
						fmt.Fprintf(&b, "\n  %d %s %s/%s %s v%d/%s start=%s at=%s", e.Seq, e.Type, e.Scope.Kind, e.Scope.Occurrence, e.Answer, e.Disclosure.Version,
							e.Disclosure.Hash, e.OccurrenceStart.Format("15:04"), e.At.Format("15:04"))
					}
					t.Fatalf("summary %s, stream %s (apply=%v) occ=%s@%s at=%s currents=%v%s", part.Reason, full.Reason, useApply, occ.ID,
						occ.Start.Format("15:04"), qat.Format("15:04"), currents, b.String())
				}
			}
		}
	}
	if viaApply < differentialCases/4 || consented < checked/50 {
		t.Fatal("too few apply-built or consenting cases", viaApply, consented, checked)
	}
}
