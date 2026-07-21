package api4scrumus

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
	"github.com/stretchr/testify/assert"
)

func TestHttpPostSetTaskCompletion(t *testing.T) {
	setupMockVerify(t)

	oldSetTaskCompletion := setTaskCompletion
	t.Cleanup(func() { setTaskCompletion = oldSetTaskCompletion })

	// The Angular frontend posts { spaceID, meeting, memberID, task, isCompleted }
	// using the shared meeting/member contract field names (and no task "type" —
	// completion always moves between the todo/done arrays). The handler must map
	// "meeting" -> MeetingID and "memberID" -> ContactID.
	t.Run("success_frontend_fields", func(t *testing.T) {
		var got facade4scrumus.SetTaskCompletionRequest
		setTaskCompletion = func(ctx facade.ContextWithUser, request facade4scrumus.SetTaskCompletionRequest) error {
			got = request
			return nil
		}

		today := time.Now().Format("2006-01-02")
		reqBody, _ := json.Marshal(map[string]any{
			"spaceID":     "s1",
			"meeting":     today,
			"memberID":    "c1",
			"task":        "t1",
			"isCompleted": true,
		})
		req := httptest.NewRequest(http.MethodPost, "/v0/scrum/set_task_completion", bytes.NewReader(reqBody))
		w := httptest.NewRecorder()

		httpPostSetTaskCompletion(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.EqualValues(t, "s1", got.SpaceID)
		assert.Equal(t, today, got.MeetingID)
		assert.Equal(t, "c1", got.ContactID)
		assert.Equal(t, "t1", got.Task)
		assert.True(t, got.IsCompleted)
	})

	t.Run("bad_request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v0/scrum/set_task_completion", bytes.NewReader([]byte("invalid json")))
		w := httptest.NewRecorder()

		httpPostSetTaskCompletion(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}
