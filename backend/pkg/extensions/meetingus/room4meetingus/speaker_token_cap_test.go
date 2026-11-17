package room4meetingus

import (
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func speakerWithDeadline(t *testing.T, remaining time.Duration) (*env, time.Time) {
	t.Helper()
	e := speakerEnv(t)
	end := tStart.Add(remaining)
	e.promptAndTurn(end)
	e.consent("u2", c.ConsentYes, "broadcast-v1")
	return e, end
}

func TestSpeakerTokenBoundToTurn(t *testing.T) {
	for _, remaining := range []time.Duration{45 * time.Second, 30 * time.Second, 45*time.Second + 750*time.Millisecond} {
		t.Run(remaining.String(), func(t *testing.T) {
			e, end := speakerWithDeadline(t, remaining)
			got := e.mustAdmit("u2", 2)
			adm := e.admission("u2", 2)
			if !got.CredentialExpiresAt.Equal(wholeSecond(end)) || !adm.DecisionValidUntil.Equal(end) || !adm.PlannedExpiry.Equal(wholeSecond(end)) {
				t.Fatalf("credential=%v decision=%v planned=%v want turn=%v", got.CredentialExpiresAt, adm.DecisionValidUntil, adm.PlannedExpiry, end)
			}
		})
	}
}

func TestSpeakerNearTurnEdge(t *testing.T) {
	for _, remaining := range []time.Duration{29 * time.Second, 30*time.Second - 1} {
		t.Run(remaining.String(), func(t *testing.T) {
			e, _ := speakerWithDeadline(t, remaining)
			before := e.tr.tokens.Load()
			e.refusedWith("u2", 2, c.ReasonEnded)
			if e.tr.tokens.Load() != before {
				t.Fatal("too-short turn minted a token")
			}
		})
	}
}

func TestSpeakerProviderExpiryPastTurnNotRevealed(t *testing.T) {
	e, end := speakerWithDeadline(t, 45*time.Second)
	late := end.Add(time.Second)
	e.tr.tokenOverride = func(r p.TokenRequest) (p.Credential, error) {
		return p.NewIssuedCredential("synthetic-only", late), nil
	}
	got := e.enter("u2", 2)
	if got.Outcome != OutcomeRefused || got.Credential.Reveal() != "" {
		t.Fatalf("overlong credential revealed: %+v", got)
	}
	g := e.gate(1)
	cr := g.Credentials[g.credentialOf(AttemptID("u2", rid(2)))]
	if cr.ActualExpiry == nil || !cr.ActualExpiry.Equal(late) {
		t.Fatalf("lost potentially usable credential: %+v", cr)
	}
}

func TestSpeakerTurnRecheckedAcrossIssuance(t *testing.T) {
	for _, phase := range []string{"tx2", "tx3"} {
		for _, change := range []string{"expired", "withdrawn", "cleared"} {
			t.Run(phase+"/"+change, func(t *testing.T) {
				e, end := speakerWithDeadline(t, 45*time.Second)
				hook := func() {
					switch change {
					case "expired":
						e.clk.Set(end)
					case "withdrawn":
						e.consent("u2", c.ConsentWithdrawn, "broadcast-v1")
					case "cleared":
						e.setStage(c.StageChange{Subject: stageSubject, Rev: 2, By: "u1", OnAir: []string{"u1"}})
					}
				}
				if phase == "tx2" {
					e.svc.hooks.afterTx1 = hook
				} else {
					e.svc.hooks.afterMint = hook
				}
				got := e.enter("u2", 2)
				if got.Outcome != OutcomeRefused || got.Credential.Reveal() != "" {
					t.Fatalf("stale speaker allowed: %+v", got)
				}
			})
		}
	}
}

// A replacement is not a persisted prompt-identity fence. Even when the
// current same-user turn is valid, an earlier admission cannot gain more life.
func TestSpeakerReplacementCannotExtendAdmission(t *testing.T) {
	for _, phase := range []string{"tx2", "tx3"} {
		t.Run(phase, func(t *testing.T) {
			e, end := speakerWithDeadline(t, 45*time.Second)
			hook := func() {
				st := e.setStage(c.StageChange{Subject: stageSubject, Rev: 2, By: "u1", OnAir: []string{"u1"}})
				st = e.setStage(c.StageChange{Subject: stageSubject, Rev: st.Rev, By: "u1", OnAir: []string{"u1"}, Prompt: &c.StagePrompt{PromptID: "p2", UserID: "u2", QuestionID: "q2"}})
				e.setStage(c.StageChange{Subject: stageSubject, Rev: st.Rev, By: "u1", OnAir: []string{"u1", "u2"}, Turn: &c.StageTurn{PromptID: "p2", UserID: "u2", EndsAt: end.Add(time.Minute)}})
			}
			if phase == "tx2" {
				e.svc.hooks.afterTx1 = hook
			} else {
				e.svc.hooks.afterMint = hook
			}
			got := e.mustAdmit("u2", 2)
			if got.CredentialExpiresAt.After(end) || e.admission("u2", 2).DecisionValidUntil.After(end) {
				t.Fatal("replacement extended original admission")
			}
		})
	}
}

func TestSpeakerShortAuthorityStillRejected(t *testing.T) {
	e, end := speakerWithDeadline(t, 45*time.Second)
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.Kind = c.KindSpeaker
		d.ValidUntil = end.Add(-time.Second)
		return d, nil
	})
	got := e.enter("u2", 2)
	if got.Reason != c.ReasonAuthorityUnavailable || got.Credential.Reveal() != "" {
		t.Fatalf("short authority accepted: %+v", got)
	}
}

func TestSpeakerShortRemainingDuringIssuance(t *testing.T) {
	for _, phase := range []string{"tx2", "tx3"} {
		t.Run(phase, func(t *testing.T) {
			e, _ := speakerWithDeadline(t, 45*time.Second)
			hook := func() { e.clk.Add(16 * time.Second) }
			if phase == "tx2" {
				e.svc.hooks.afterTx1 = hook
			} else {
				e.svc.hooks.afterMint = hook
			}
			e.refusedWith("u2", 2, c.ReasonEnded)
		})
	}
	e, _ := speakerWithDeadline(t, 45*time.Second)
	e.tr.tokenOverride = func(r p.TokenRequest) (p.Credential, error) {
		return p.NewIssuedCredential("synthetic-short", tStart.Add(10*time.Second)), nil
	}
	got := e.enter("u2", 2)
	if got.Reason != c.ReasonTokenTooShort || got.Credential.Reveal() != "" {
		t.Fatalf("short provider credential: %+v", got)
	}
}
