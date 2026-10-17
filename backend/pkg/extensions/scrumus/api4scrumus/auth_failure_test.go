package api4scrumus

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/assert"
)

func TestEndpoints_AuthFailure(t *testing.T) {
	oldVerify := apicore.VerifyRequestAndCreateUserContext
	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		w.WriteHeader(http.StatusUnauthorized)
		return nil, errors.New("unauthorized")
	}
	t.Cleanup(func() {
		apicore.VerifyRequestAndCreateUserContext = oldVerify
	})

	endpoints := []struct {
		name    string
		handler http.HandlerFunc
		method  string
		path    string
	}{
		{"add_comment", httpPostAddComment, http.MethodPost, "/v0/scrum/add_comment"},
		{"add_task", httpPostAddTask, http.MethodPost, "/v0/scrum/add_task"},
		{"delete_task", httpDeleteTask, http.MethodDelete, "/v0/scrum/delete_task"},
		{"get_scrum", httpGetScrum, http.MethodGet, "/v0/scrum/get_scrum"},
		{"reorder_task", httpPostReorderTask, http.MethodPost, "/v0/scrum/reorder_task"},
		{"set_metric", httpPostSetMetric, http.MethodPost, "/v0/scrum/set_metric"},
		{"set_task_completion", httpPostSetTaskCompletion, http.MethodPost, "/v0/scrum/set_task_completion"},
		{"thumbup", httpPostThumbUp, http.MethodPost, "/v0/scrum/thumbup"},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(ep.method, ep.path, nil)
			ep.handler(w, req)
			assert.True(t, w.Code == http.StatusUnauthorized || w.Code == http.StatusInternalServerError)
		})
	}
}
