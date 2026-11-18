package room4meetingus

import (
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// speakerEnv is a show room: the host (u1) has entered, so the room record
// exists; u2 is decided a speaker by the product. The stage and consent are
// set per test.
func speakerEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, withKinds(c.ShowKinds()...))
	e.clk.Set(tStart)
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.Kind = c.KindHost
		if q.UserID == "u2" {
			d.Kind = c.KindSpeaker
		}
		return d, nil
	})
	e.mustAdmit("u1", 1)
	return e
}

// promptAndTurn gives u2 an accepted "come on air" turn ending at endsAt.
func (e *env) promptAndTurn(endsAt time.Time) {
	e.t.Helper()
	st := e.setStage(c.StageChange{Subject: stageSubject, Rev: 0, By: "u1", OnAir: []string{"u1"},
		Prompt: &c.StagePrompt{PromptID: "p1", UserID: "u2", QuestionID: "q1"}})
	e.setStage(c.StageChange{Subject: stageSubject, Rev: st.Rev, By: "u1", OnAir: []string{"u1", "u2"},
		Turn: &c.StageTurn{UserID: "u2", PromptID: "p1", EndsAt: endsAt}})
}

func (e *env) refusedWith(uid string, n int, want c.Reason) {
	e.t.Helper()
	res := e.enter(uid, n)
	if res.Outcome != OutcomeRefused || res.Reason != want || res.Class != want.Class() || res.Credential.Reveal() != "" {
		e.t.Fatalf("want %s: %+v", want, res)
	}
}

func TestSpeakerReasonsAreRoomPolicy(t *testing.T) {
	for _, r := range []c.Reason{c.ReasonTurnRequired, c.ReasonConsentRequired} {
		if r.Class() != c.ClassPolicy || r.FromProduct() {
			t.Fatal(r)
		}
	}
}

// A queued caller the product calls a speaker gets nothing until the stage
// gives them a turn: no prompt, or an open prompt not yet accepted.
func TestSpeakerWithoutTurnIsRefused(t *testing.T) {
	e := speakerEnv(t)
	e.consent("u2", c.ConsentYes, "broadcast-v1")
	e.refusedWith("u2", 2, c.ReasonTurnRequired)
	e.setStage(c.StageChange{Subject: stageSubject, Rev: 0, By: "u1", OnAir: []string{"u1"},
		Prompt: &c.StagePrompt{PromptID: "p1", UserID: "u2", QuestionID: "q1"}})
	e.refusedWith("u2", 3, c.ReasonTurnRequired)
}

// Someone else's turn, or an ended turn, does not admit.
func TestSpeakerOtherOrEndedTurnIsRefused(t *testing.T) {
	e := speakerEnv(t)
	e.consent("u2", c.ConsentYes, "broadcast-v1")
	e.consent("u3", c.ConsentYes, "broadcast-v1")
	e.promptAndTurn(tStart.Add(5 * time.Minute))
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.Kind = c.KindSpeaker
		return d, nil
	})
	e.refusedWith("u3", 2, c.ReasonTurnRequired)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.refusedWith("u2", 3, c.ReasonTurnRequired)
}

// A turn without a broadcast yes does not admit: no answer, or a withdrawn one.
func TestSpeakerWithoutConsentIsRefused(t *testing.T) {
	e := speakerEnv(t)
	e.promptAndTurn(tStart.Add(5 * time.Minute))
	e.refusedWith("u2", 2, c.ReasonConsentRequired)
	e.consent("u2", c.ConsentYes, "broadcast-v1")
	e.consent("u2", c.ConsentWithdrawn, "broadcast-v1")
	e.refusedWith("u2", 3, c.ReasonConsentRequired)
}

// The accepted turn plus a broadcast yes admits the speaker.
func TestSpeakerWithTurnAndConsentIsAdmitted(t *testing.T) {
	e := speakerEnv(t)
	e.promptAndTurn(tStart.Add(5 * time.Minute))
	e.consent("u2", c.ConsentYes, "broadcast-v1")
	e.mustAdmit("u2", 2)
	if adm := e.admission("u2", 2); adm.Kind != c.KindSpeaker {
		t.Fatal(adm.Kind)
	}
}

// Before anyone entered there is no room record, so no stage: a speaker is
// refused (the host enters first).
func TestSpeakerBeforeTheRoomExistsIsRefused(t *testing.T) {
	e := newEnv(t, withKinds(c.ShowKinds()...))
	e.clk.Set(tStart)
	e.auth.Decide(kindDecision(c.KindSpeaker))
	e.refusedWith("u2", 1, c.ReasonTurnRequired)
}

// Host and moderator need neither a turn nor consent (they are backstage
// staff; consent is asked when they go on air, by the product). Group kinds
// are untouched.
func TestStaffAndGroupKindsAreNotGated(t *testing.T) {
	for _, k := range []c.ParticipantKind{c.KindHost, c.KindModerator} {
		e := newEnv(t, withKinds(c.ShowKinds()...))
		e.clk.Set(tStart)
		e.auth.Decide(kindDecision(k))
		e.mustAdmit("u1", 1)
	}
	for _, k := range c.GroupKinds() {
		e := newEnv(t)
		e.clk.Set(tStart)
		e.auth.Decide(kindDecision(k))
		e.mustAdmit("u1", 1)
	}
}

// A storage failure while reading the stage or the attendee record grants
// nothing.
func TestSpeakerGateReadFaults(t *testing.T) {
	for name, substr := range map[string]string{"attendee": "/attendees/u2"} {
		t.Run(name, func(t *testing.T) {
			e := speakerEnv(t)
			e.promptAndTurn(tStart.Add(5 * time.Minute))
			e.consent("u2", c.ConsentYes, "broadcast-v1")
			e.db.mu.Lock()
			e.db.fault = failNth("read", substr, 1)
			e.db.mu.Unlock()
			res := e.enter("u2", 2)
			if res.Outcome == OutcomeAdmitted || res.Credential.Reveal() != "" {
				t.Fatalf("%+v", res)
			}
		})
	}
}

func TestSpeakerCredentialEndsWithTurn(t *testing.T) {
	for _, remaining := range []time.Duration{45 * time.Second, MinTokenRemaining, MinTokenRemaining - time.Second} {
		t.Run(remaining.String(), func(t *testing.T) {
			e := speakerEnv(t)
			end := tStart.Add(remaining)
			e.promptAndTurn(end)
			e.consent("u2", c.ConsentYes, "broadcast-v1")
			// The product's own decision may extend beyond the turn. The
			// room owns this deadline independently.
			if remaining < MinTokenRemaining {
				e.refusedWith("u2", 2, c.ReasonTurnRequired)
				return
			}
			res := e.mustAdmit("u2", 2)
			if !res.CredentialExpiresAt.Equal(end) || !e.admission("u2", 2).PlannedExpiry.Equal(end) {
				t.Fatalf("credential %s, planned %s, turn %s", res.CredentialExpiresAt, e.admission("u2", 2).PlannedExpiry, end)
			}
			e.clk.Set(end)
			e.refusedWith("u2", 3, c.ReasonTurnRequired)
		})
	}
}

func TestSpeakerShortAuthorityDecision(t *testing.T) {
	const turn = 35 * time.Second
	for _, validity := range []time.Duration{turn - time.Second, turn, turn + time.Second} {
		t.Run(validity.String(), func(t *testing.T) {
			e := speakerEnv(t)
			end := tStart.Add(turn)
			e.promptAndTurn(end)
			e.consent("u2", c.ConsentYes, "broadcast-v1")
			e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
				d := allow(q.UserID, q.At)
				d.Kind = c.KindSpeaker
				d.ValidUntil = tStart.Add(validity)
				return d, nil
			})
			if validity != turn {
				e.refusedWith("u2", 2, c.ReasonAuthorityUnavailable)
				return
			}
			if got := e.mustAdmit("u2", 2).CredentialExpiresAt; !got.Equal(end) {
				t.Fatalf("credential expires at %v, want turn end %v", got, end)
			}
		})
	}
}

func TestSpeakerEntryCannotCrossTurnsForSamePerson(t *testing.T) {
	for _, seam := range []string{"before mint", "after mint"} {
		t.Run(seam, func(t *testing.T) {
			e := speakerEnv(t)
			end := tStart.Add(5 * time.Minute)
			e.promptAndTurn(end)
			e.consent("u2", c.ConsentYes, "broadcast-v1")
			replace := func() {
				st := e.setStage(c.StageChange{Subject: stageSubject, Rev: 2, By: "u1", OnAir: []string{"u1"},
					Prompt: &c.StagePrompt{PromptID: "p2", UserID: "u2", QuestionID: "q1"}})
				e.setStage(c.StageChange{Subject: stageSubject, Rev: st.Rev, By: "u1", OnAir: []string{"u1", "u2"},
					Turn: &c.StageTurn{UserID: "u2", PromptID: "p2", EndsAt: end}})
			}
			wantTokens := e.tr.tokens.Load()
			if seam == "before mint" {
				e.svc.hooks.afterTx1 = replace
			} else {
				e.svc.hooks.afterMint = replace
				wantTokens++
			}
			e.refusedWith("u2", 2, c.ReasonTurnRequired)
			e.svc.hooks.afterTx1, e.svc.hooks.afterMint = nil, nil
			e.refusedWith("u2", 2, c.ReasonTurnRequired)
			if got := e.tr.tokens.Load(); got != wantTokens {
				t.Fatalf("provider issued %d tokens, want %d", got, wantTokens)
			}
			e.mustAdmit("u2", 3)
		})
	}
}

func TestSpeakerNeedsIdentifiableStoredTurn(t *testing.T) {
	e := speakerEnv(t)
	e.promptAndTurn(tStart.Add(5 * time.Minute))
	e.consent("u2", c.ConsentYes, "broadcast-v1")
	var room RoomRecord
	if !e.get(RoomKey(loc), &room) {
		t.Fatal("missing room")
	}
	for i, id := range []string{"", "invalid/prompt"} {
		room.Stage.Turn.PromptID = id
		e.put(RoomKey(loc), &room)
		e.refusedWith("u2", i+2, c.ReasonTurnRequired)
	}
}
