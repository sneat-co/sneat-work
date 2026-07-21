package api4scrumus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

var getScrum = facade4scrumus.GetScrum

// httpGetScrum is an API endpoint that returns scrum data for a space & date.
// The scrum is identified by the "space" and "date" query parameters, where
// "date" is the scrum meeting id (YYYY-MM-DD). This mirrors the delete_task
// endpoint's identifier convention.
func httpGetScrum(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.Request(verify.AuthenticationRequired(true)))
	if err != nil {
		return
	}
	query := r.URL.Query()
	request := facade4scrumus.GetScrumRequest{
		SpaceID:   coretypes.SpaceID(query.Get("space")),
		MeetingID: query.Get("date"),
	}
	response, err := getScrum(ctx, request)
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, response)
}
