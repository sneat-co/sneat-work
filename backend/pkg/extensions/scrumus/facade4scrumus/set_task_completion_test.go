package facade4scrumus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
)

func TestSetTaskCompletionRequest_Validate(t *testing.T) {
	validBase := func() SetTaskCompletionRequest {
		return SetTaskCompletionRequest{
			SetCompletionTaskRequest: SetCompletionTaskRequest{
				TaskRequest: TaskRequest{
					Request: facade4meetingus.Request{
						SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
						MeetingID:    time.Now().Format("2006-01-02"),
					},
					ContactID: "m1",
					Task:      "t1",
					// Type intentionally empty — completion does not require it.
				},
			},
			IsCompleted: true,
		}
	}

	t.Run("valid_without_type", func(t *testing.T) {
		r := validBase()
		if err := r.Validate(); err != nil {
			t.Errorf("expected valid request (no type required), got: %v", err)
		}
	})

	t.Run("missing_contactID", func(t *testing.T) {
		r := validBase()
		r.ContactID = ""
		if err := r.Validate(); err == nil {
			t.Error("expected error for missing contactID")
		}
	})

	t.Run("missing_task", func(t *testing.T) {
		r := validBase()
		r.Task = ""
		if err := r.Validate(); err == nil {
			t.Error("expected error for missing task")
		}
	})

	t.Run("missing_spaceID", func(t *testing.T) {
		r := validBase()
		r.SpaceID = ""
		if err := r.Validate(); err == nil {
			t.Error("expected error for missing spaceID")
		}
	})
}
