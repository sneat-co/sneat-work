package api4scrumus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

var setTaskCompletion = facade4scrumus.SetTaskCompletion

// setTaskCompletionBody is the wire body for set_task_completion: task identifier
// alias fields + the target completion state. The frontend does not send a task
// "type" here — completion always moves between the todo/done arrays — so the
// alias's Type field is simply left empty.
type setTaskCompletionBody struct {
	taskRequestAlias
	IsCompleted bool `json:"isCompleted"`
}

// httpPostSetTaskCompletion marks a member's task complete/incomplete.
func httpPostSetTaskCompletion(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
	if err != nil {
		return
	}
	var body setTaskCompletionBody
	if err = apicore.DecodeRequestBody(w, r, &body); err != nil {
		return
	}
	request := facade4scrumus.SetTaskCompletionRequest{
		SetCompletionTaskRequest: facade4scrumus.SetCompletionTaskRequest{
			TaskRequest: body.toTaskRequest(),
		},
		IsCompleted: body.IsCompleted,
	}
	err = setTaskCompletion(ctx, request)
	apicore.IfNoErrorReturnOK(ctx, w, r, err)
}
