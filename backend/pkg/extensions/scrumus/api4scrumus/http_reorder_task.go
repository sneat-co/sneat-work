package api4scrumus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

var reorderTask = facade4scrumus.ReorderTask

// reorderTaskBody is the wire body for reorder_task: task identifier alias +
// reorder coordinates.
type reorderTaskBody struct {
	taskRequestAlias
	Len    int    `json:"len"`
	From   int    `json:"from"`
	To     int    `json:"to"`
	After  string `json:"after"`
	Before string `json:"before"`
}

// httpPostReorderTask is an API endpoints that reorders tasks
func httpPostReorderTask(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
	if err != nil {
		return
	}
	var body reorderTaskBody
	if err = apicore.DecodeRequestBody(w, r, &body); err != nil {
		return
	}
	request := facade4scrumus.ReorderTaskRequest{
		TaskRequest: body.toTaskRequest(),
		Len:         body.Len,
		From:        body.From,
		To:          body.To,
		After:       body.After,
		Before:      body.Before,
	}
	err = reorderTask(ctx, request)
	apicore.IfNoErrorReturnOK(ctx, w, r, err)
}
