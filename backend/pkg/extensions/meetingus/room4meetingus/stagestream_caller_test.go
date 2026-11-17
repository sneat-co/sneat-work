package room4meetingus

import (
	"context"
	"errors"
	"github.com/dal-go/dalgo/dal"
	"slices"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// acceptedStreamCaller uses the real prompt -> turn transition, not an invented
// role marker. u1 is the current caller; u2 remains an ordinary on-air host.
func acceptedStreamCaller(e *env, onAir ...string) c.Stage {
	ch := stageChange(0, "u2")
	ch.Prompt = &c.StagePrompt{PromptID: "caller-one", UserID: "u1", QuestionID: "question-one"}
	e.setStage(ch)
	ch = stageChange(1, onAir...)
	ch.Turn = &c.StageTurn{PromptID: "caller-one", UserID: "u1", EndsAt: e.clk.Now().Add(time.Minute)}
	e.consent("u1", c.ConsentYes, "synthetic-wording")
	return e.setStage(ch)
}

func TestSyncCurrentCallerEligibility(t *testing.T) {
	for _, mode := range []string{"expired", "expiry-boundary", "withdrawn", "missing-attendee", "missing-consents", "missing-broadcast", "declined", "removed", "revoked", "healthy"} {
		t.Run(mode, func(t *testing.T) {
			e, sessions, _ := twoConnected(t)
			stage := acceptedStreamCaller(e, "u1", "u2")
			x, f := newStageStream(t, e)
			if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "expired":
				e.clk.Set(stage.Turn.EndsAt.Add(time.Nanosecond))
			case "expiry-boundary":
				e.clk.Set(stage.Turn.EndsAt)
			case "withdrawn":
				e.consent("u1", c.ConsentWithdrawn, "synthetic-wording")
			case "missing-attendee":
				if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Delete(ctx, AttendeeKey(loc, "u1"))
				}); err != nil {
					t.Fatal(err)
				}
			case "missing-consents":
				e.put(AttendeeKey(loc, "u1"), &c.Attendee{})
			case "missing-broadcast":
				e.put(AttendeeKey(loc, "u1"), &c.Attendee{Consents: &c.AttendeeConsents{}})
			case "declined":
				e.put(AttendeeKey(loc, "u1"), &c.Attendee{Consents: &c.AttendeeConsents{Broadcast: &c.Consent{Answer: c.ConsentDeclined}}})
			case "removed":
				at := e.attendee("u1")
				at.Removed = &c.AttendeeRemoval{At: e.clk.Now(), By: "u2", Reason: c.ReasonNotFound}
				e.put(AttendeeKey(loc, "u1"), at)
			case "revoked":
				e.put(RevocationKey(loc, "u1"), &RevocationRecord{UserID: "u1", Reason: c.ReasonNotFound, RevokedAt: e.clk.Now()})
			}
			before := e.db.writtenJSON()
			oa, err := x.Sync(e.ctx, stageSubject, mark)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{sessions[1]}
			if mode == "healthy" {
				want = []string{sessions[0], sessions[1]}
			}
			if !slices.Equal(oa.Layout.OnAir, want) || len(f.sent()) != 1 || !slices.Equal(f.sent()[0].Layout.OnAir, want) {
				t.Fatalf("unsafe caller layout: got %v, want %v", oa.Layout.OnAir, want)
			}
			if mode != "healthy" && !slices.Equal(oa.Removed, []string{"u1"}) {
				t.Fatalf("excluded caller not reported: %+v", oa)
			}
			if before != e.db.writtenJSON() {
				t.Fatal("layout wrote storage")
			}
		})
	}
}

func TestSyncExpiredOnlyCallerStopsStream(t *testing.T) {
	e, _, _ := twoConnected(t)
	stage := acceptedStreamCaller(e, "u1")
	x, f := newStageStream(t, e)
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
		t.Fatal(err)
	}
	e.clk.Set(stage.Turn.EndsAt)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamStopped) || !errors.Is(err, ErrNothingOnAir) {
		t.Fatal(err)
	}
	if len(f.sent()) != 0 || len(f.stopped()) != 1 {
		t.Fatal("expired sole caller left streaming")
	}
}

// Expiry is not misconduct revocation: a newly accepted invitation with current
// consent can return the same caller to the picture.
func TestCallerLayoutAllowsLaterInvitation(t *testing.T) {
	e, sessions, _ := twoConnected(t)
	st := acceptedStreamCaller(e, "u1", "u2")
	x, f := newStageStream(t, e)
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
		t.Fatal(err)
	}
	e.clk.Set(st.Turn.EndsAt)
	if _, err := x.Sync(e.ctx, stageSubject, mark); err != nil {
		t.Fatal(err)
	}
	st = e.setStage(stageChange(st.Rev, "u2"))
	ch := stageChange(st.Rev, "u2")
	ch.Prompt = &c.StagePrompt{PromptID: "caller-two", UserID: "u1", QuestionID: "question-two"}
	st = e.setStage(ch)
	ch = stageChange(st.Rev, "u2", "u1")
	ch.Turn = &c.StageTurn{PromptID: "caller-two", UserID: "u1", EndsAt: e.clk.Now().Add(time.Minute)}
	e.setStage(ch)
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Equal(oa.Layout.OnAir, []string{sessions[1], sessions[0]}) || len(oa.Removed) != 0 {
		t.Fatal(oa, err)
	}
	if len(f.stopped()) != 0 {
		t.Fatal("healthy host stream stopped")
	}
	var rev RevocationRecord
	if e.get(RevocationKey(loc, "u1"), &rev) {
		t.Fatal("expiry permanently revoked caller")
	}
}

func TestCallerLayoutReadFailureStopsTrackedStream(t *testing.T) {
	e, _, _ := twoConnected(t)
	acceptedStreamCaller(e, "u1", "u2")
	x, f := newStageStream(t, e)
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
		t.Fatal(err)
	}
	e.db.fault = failNth("read", "/attendees/u1$", 1)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamStopped) {
		t.Fatal(err)
	}
	if len(f.sent()) != 0 || len(f.stopped()) != 1 {
		t.Fatal("sent incomplete authorization snapshot")
	}
}
