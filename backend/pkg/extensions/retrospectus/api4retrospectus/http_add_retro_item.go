package api4retrospectus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/facade4retrospectus"
)

var addRetroItem = facade4retrospectus.AddRetroItem

// httpPostAddRetroItem adds an item to a retrospective
func httpPostAddRetroItem(w http.ResponseWriter, r *http.Request) {
	ctx, err := verifyAuthorizedJSONRequest(w, r, verify.MinJSONRequestSize, 10*verify.KB)
	if err != nil {
		return
	}
	request := facade4retrospectus.AddRetroItemRequest{}
	if err := apicore.DecodeRequestBody(w, r, &request); err != nil {
		return
	}
	response, err := addRetroItem(ctx, request)
	apicore.ReturnJSON(ctx, w, r, http.StatusCreated, err, response)
}
