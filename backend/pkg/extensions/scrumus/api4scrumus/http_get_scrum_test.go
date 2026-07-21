package api4scrumus

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
	"github.com/stretchr/testify/assert"
)

func TestHttpGetScrum(t *testing.T) {
	setupMockVerify(t)

	oldGetScrum := getScrum
	t.Cleanup(func() { getScrum = oldGetScrum })

	t.Run("success", func(t *testing.T) {
		var gotReq facade4scrumus.GetScrumRequest
		getScrum = func(ctx facade.ContextWithUser, request facade4scrumus.GetScrumRequest) (dbo4scrumus.Scrum, error) {
			gotReq = request
			return dbo4scrumus.Scrum{}, nil
		}

		req := httptest.NewRequest(http.MethodGet, "/v0/scrum?space=space1&date=2024-07-10", nil)
		w := httptest.NewRecorder()

		httpGetScrum(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.EqualValues(t, "space1", gotReq.SpaceID)
		assert.Equal(t, "2024-07-10", gotReq.MeetingID)
	})
}
