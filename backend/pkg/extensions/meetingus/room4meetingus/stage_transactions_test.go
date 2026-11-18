package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dal-go/dalgo/dal"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func TestPreparedStageAndConsentShareTheOriginalTransaction(t *testing.T) {
	e, _, _ := twoConnected(t)
	var stages c.RoomStageTransactions = e.svc
	var people c.RoomAttendeeReader = e.svc
	rollback := errors.New("discard prepared changes")
	change := stageChange(0, "u1")
	change.Prompt = &c.StagePrompt{UserID: "u2", PromptID: "p1", QuestionID: "q1"}
	for _, commit := range []bool{false, true} {
		err := e.svc.rw(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			consent, err := e.svc.PrepareConsentInTx(ctx, tx, consentOf("u1", c.ConsentYes, "original"))
			if err != nil {
				return err
			}
			stage, err := stages.PrepareStageInTx(ctx, tx, change)
			if err != nil {
				return err
			}
			prior, err := stages.ReadStageInTx(ctx, tx, stageSubject)
			if err != nil || prior != nil {
				t.Fatalf("stage changed before apply: %+v %v", prior, err)
			}
			att, err := people.ReadAttendeeInTx(ctx, tx, stageSubject, "u1")
			if err != nil || att != nil {
				t.Fatalf("consent changed before apply: %+v %v", att, err)
			}
			// Mutating a detached preview cannot alter the prepared writes.
			stage.Stage.OnAir[0] = "u3"
			stage.Stage.Prompt.UserID = "u3"
			if err = stage.Apply(ctx); err != nil {
				return err
			}
			if err = consent.Apply(ctx, tx); err != nil {
				return err
			}
			if !commit {
				return rollback
			}
			return nil
		})
		if !commit && !errors.Is(err, rollback) || commit && err != nil {
			t.Fatal(err)
		}
	}
	st, err := e.svc.Stage(e.ctx, stageSubject)
	if err != nil || st.Prompt.UserID != "u2" || !slices.Equal(st.OnAir, []string{"u1"}) {
		t.Fatalf("%+v %v", st, err)
	}
	att := e.attendee("u1")
	if att == nil || att.Consents.Broadcast.Answer != c.ConsentYes {
		t.Fatal(att)
	}
	if _, err = stages.ReadStageInTx(e.ctx, nil, c.Subject{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err = people.ReadAttendeeInTx(e.ctx, nil, stageSubject, "!"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
}
