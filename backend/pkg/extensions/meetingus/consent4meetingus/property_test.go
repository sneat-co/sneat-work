package consent4meetingus_test

import (
	"fmt"
	"math/rand"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// randomStream builds a valid event stream for user u by applying random
// commands (invalid ones are simply rejected), with increasing instants.
func randomStream(r *rand.Rand, u c.UserID, hashes []string) []c.Event {
	var evs []c.Event
	occs := []c.OccurrenceID{callA, callB}
	for i := 0; i < r.Intn(9); i++ {
		o := occs[r.Intn(2)]
		h := hashes[r.Intn(len(hashes))]
		cmd := c.Command{ID: fmt.Sprintf("%s-%d", u, i), User: u, At: at(i + 1), Disclosure: disc(h), Cause: userCause(u)}
		switch r.Intn(6) {
		case 0:
			cmd.Type, cmd.Scope = c.CmdAsk, c.Scope{Kind: c.ScopeSeries, Occurrence: o}
			cmd.Cause = c.Cause{Kind: c.CauseSystem}
		case 1:
			cmd.Type, cmd.Scope = c.CmdAsk, c.Scope{Kind: c.ScopeCall, Occurrence: o}
			cmd.Cause = c.Cause{Kind: c.CauseSystem}
		case 2:
			cmd.Type, cmd.Answer = c.CmdAnswer, c.AnswerYes
			cmd.Scope = []c.Scope{{Kind: c.ScopeSeries}, {Kind: c.ScopeCall, Occurrence: o}}[r.Intn(2)]
		case 3:
			cmd.Type, cmd.Answer = c.CmdAnswer, c.AnswerNo
			cmd.Scope = []c.Scope{{Kind: c.ScopeNone}, {Kind: c.ScopeCall, Occurrence: o}}[r.Intn(2)]
		case 4:
			cmd.Type = c.CmdWithdraw
			cmd.Scope = []c.Scope{{Kind: c.ScopeSeries}, {Kind: c.ScopeCall, Occurrence: o}}[r.Intn(2)]
		default:
			cmd.Type, cmd.Cause = c.CmdSupersede, c.Cause{Kind: c.CauseDisclosureChange}
		}
		if out, err := c.Apply(evs, cmd); err == nil {
			evs = append(evs, out...)
		}
	}
	return evs
}

func TestProperties(t *testing.T) {
	hashes := []string{"h1", "h2", "h3"}
	users := []c.UserID{"a", "b", "c", "d", "e"}
	r := rand.New(rand.NewSource(20261112))
	consentedSomewhere := 0
	for iter := 0; iter < 3000; iter++ {
		per := map[c.UserID][]c.Event{}
		for _, u := range users {
			per[u] = randomStream(r, u, hashes)
		}
		cur := disc(hashes[r.Intn(len(hashes))])
		occ := []c.OccurrenceID{callA, callB}[r.Intn(2)]
		now := at(100)
		pop := users[:1+r.Intn(len(users))]
		ok, block := c.MayRecord(pop, per, occ, cur, now)
		if ok {
			consentedSomewhere++
		}
		if ok != (len(block) == 0) {
			t.Fatalf("ok/blocking disagree: %v %v", ok, block)
		}

		// 1. Adding a non-consenting member can never turn MayRecord true.
		for _, u := range users {
			if c.Effective(per[u], occ, cur, now).Consented {
				continue
			}
			if ok2, _ := c.MayRecord(append(append([]c.UserID{}, pop...), u), per, occ, cur, now); ok2 {
				t.Fatalf("adding non-consenting %s enabled recording", u)
			}
		}
		// Adding anyone never turns a "no" into "yes".
		if !ok {
			for _, u := range users {
				if ok2, _ := c.MayRecord(append(append([]c.UserID{}, pop...), u), per, occ, cur, now); ok2 {
					t.Fatal("adding a member enabled recording")
				}
			}
		}

		// 2. Withdrawing can never turn MayRecord true, and blocks that user.
		for _, u := range users {
			for _, scope := range []c.Scope{{Kind: c.ScopeSeries}, {Kind: c.ScopeCall, Occurrence: occ}} {
				evs := per[u]
				wd := c.Command{ID: "wd-final", Type: c.CmdWithdraw, User: u, Scope: scope, At: at(50), Cause: userCause(u)}
				out, err := c.Apply(evs, wd)
				if err != nil {
					t.Fatalf("withdraw must always be allowed: %v", err)
				}
				per2 := map[c.UserID][]c.Event{}
				for k, v := range per {
					per2[k] = v
				}
				per2[u] = append(append([]c.Event{}, evs...), out...)
				if d := c.Effective(per2[u], occ, cur, now); d.Consented {
					t.Fatalf("withdrawn user still consented: %+v", d)
				}
				if ok2, _ := c.MayRecord(pop, per2, occ, cur, now); ok2 && !ok {
					t.Fatal("withdrawal enabled recording")
				}
			}
		}

		// 3. A changed disclosure hash invalidates all earlier consents.
		changed := disc("changed-hash")
		for _, u := range users {
			if d := c.Effective(per[u], occ, changed, now); d.Consented {
				t.Fatalf("consent survived disclosure change: %+v", d)
			}
		}
		if ok3, _ := c.MayRecord(pop, per, occ, changed, now); ok3 {
			t.Fatal("recording allowed under changed disclosure")
		}
	}
	if consentedSomewhere == 0 {
		t.Fatal("generator never produced an allowed recording; property tests are vacuous")
	}
}
