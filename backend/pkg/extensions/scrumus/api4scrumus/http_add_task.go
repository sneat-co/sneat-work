package api4scrumus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

var addTask = facade4scrumus.AddTask

// addTaskBody is the wire body for add_task: task identifier alias fields + title.
type addTaskBody struct {
	taskRequestAlias
	Title string `json:"title"`
}

// httpPostAddTask adds a task
func httpPostAddTask(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
	if err != nil {
		return
	}
	var body addTaskBody
	if err = apicore.DecodeRequestBody(w, r, &body); err != nil {
		return
	}
	request := facade4scrumus.AddTaskRequest{
		TaskRequest: body.toTaskRequest(),
		Title:       body.Title,
	}
	response, err := addTask(ctx, request)
	apicore.ReturnJSON(ctx, w, r, http.StatusCreated, err, response)
}
