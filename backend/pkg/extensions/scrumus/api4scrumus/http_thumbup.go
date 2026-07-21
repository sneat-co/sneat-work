package api4scrumus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

var thumbUp = facade4scrumus.ThumbUp

// thumbUpBody is the wire body for thumb_up_task: task identifier alias + value.
type thumbUpBody struct {
	taskRequestAlias
	Value bool `json:"value"`
}

// httpPostThumbUp add a thumb up
func httpPostThumbUp(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
	if err != nil {
		return
	}
	var body thumbUpBody
	if err = apicore.DecodeRequestBody(w, r, &body); err != nil {
		return
	}
	request := facade4scrumus.ThumbUpRequest{
		TaskRequest: body.toTaskRequest(),
		Value:       body.Value,
	}
	err = thumbUp(ctx, request)
	apicore.IfNoErrorReturnOK(ctx, w, r, err)
}
