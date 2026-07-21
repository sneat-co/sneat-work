package api4retrospectus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/facade4retrospectus"
)

var moveRetroItem = facade4retrospectus.MoveRetroItem

// httpPostMoveRetroItem is an API endpoint that changes position of retrospective item
func httpPostMoveRetroItem(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
	if err != nil {
		return
	}
	request := facade4retrospectus.MoveRetroItemRequest{}
	if err = apicore.DecodeRequestBody(w, r, &request); err != nil {
		return
	}
	err = moveRetroItem(ctx, request)
	apicore.IfNoErrorReturnOK(ctx, w, r, err)
}
