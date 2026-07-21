package api4scrumus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

var addComment = facade4scrumus.AddComment

// addCommentBody is the wire body for add_comment: task identifier alias + message.
type addCommentBody struct {
	taskRequestAlias
	Message string `json:"message"`
}

// httpPostAddComment adds a comment
func httpPostAddComment(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
	if err != nil {
		return
	}
	var body addCommentBody
	if err = apicore.DecodeRequestBody(w, r, &body); err != nil {
		return
	}
	request := facade4scrumus.AddCommentRequest{
		TaskRequest: body.toTaskRequest(),
		Message:     body.Message,
	}
	comment, err := addComment(ctx, request)
	apicore.ReturnJSON(ctx, w, r, http.StatusCreated, err, comment)
}
