package api4scrumus

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
	"github.com/stretchr/testify/assert"
)

func TestAddTask(t *testing.T) {
	// Call it with nils just to get coverage
	_, _ = addTask(nil, facade4scrumus.AddTaskRequest{})
}

func TestHttpPostAddTask(t *testing.T) {
	setupMockVerify(t)

	// Mock addTask facade function
	oldAddTask := addTask
	t.Cleanup(func() { addTask = oldAddTask })

	t.Run("success_canonical_fields", func(t *testing.T) {
		addTask = func(ctx facade.ContextWithUser, request facade4scrumus.AddTaskRequest) (*facade4scrumus.AddTaskResponse, error) {
			return &facade4scrumus.AddTaskResponse{}, nil
		}

		today := time.Now().Format("2006-01-02")
		reqBody, _ := json.Marshal(facade4scrumus.AddTaskRequest{
			TaskRequest: facade4scrumus.TaskRequest{
				Request: facade4meetingus.Request{
					SpaceRequest: dto4spaceus.SpaceRequest{
						SpaceID: coretypes.SpaceID("s1"),
					},
					MeetingID: today,
				},
				ContactID: "c1",
				Type:      "todo",
			},
			Title: "Test Title",
		})
		req := httptest.NewRequest(http.MethodPost, "/v0/scrum/add_task", bytes.NewReader(reqBody))
		w := httptest.NewRecorder()

		httpPostAddTask(w, req)

		if w.Code == http.StatusInternalServerError {
			t.Errorf("expected success, got 500: %s", w.Body.String())
		}
		assert.Equal(t, http.StatusCreated, w.Code)
	})

	// The Angular frontend posts { spaceID, meeting, memberID, type, task, title }
	// using the shared meeting/member contract field names. The handler must map
	// "meeting" -> MeetingID and "memberID" -> ContactID.
	t.Run("success_frontend_fields", func(t *testing.T) {
		var got facade4scrumus.AddTaskRequest
		addTask = func(ctx facade.ContextWithUser, request facade4scrumus.AddTaskRequest) (*facade4scrumus.AddTaskResponse, error) {
			got = request
			return &facade4scrumus.AddTaskResponse{}, nil
		}

		today := time.Now().Format("2006-01-02")
		reqBody, _ := json.Marshal(map[string]any{
			"spaceID":  "s1",
			"meeting":  today,
			"memberID": "c1",
			"type":     "todo",
			"task":     "t1",
			"title":    "Frontend Title",
		})
		req := httptest.NewRequest(http.MethodPost, "/v0/scrum/add_task", bytes.NewReader(reqBody))
		w := httptest.NewRecorder()

		httpPostAddTask(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		assert.EqualValues(t, "s1", got.SpaceID)
		assert.Equal(t, today, got.MeetingID)
		assert.Equal(t, "c1", got.ContactID)
		assert.Equal(t, "t1", got.Task)
		assert.Equal(t, "Frontend Title", got.Title)
	})

	t.Run("bad_request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v0/scrum/add_task", bytes.NewReader([]byte("invalid json")))
		w := httptest.NewRecorder()

		httpPostAddTask(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}
