package facade4scrumus

import (
	"context"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/strongo/validation"
)

// GetScrumRequest identifies the scrum meeting to fetch. A scrum is stored at the
// canonical path spaces/{spaceID}/ext/scrumus/meetings/{meetingID} where meetingID
// is the scrum date (YYYY-MM-DD).
type GetScrumRequest struct {
	SpaceID   coretypes.SpaceID `json:"spaceID"`
	MeetingID string            `json:"meetingID"`
}

// Validate validates the request
func (v GetScrumRequest) Validate() error {
	if strings.TrimSpace(string(v.SpaceID)) == "" {
		return validation.NewErrRecordIsMissingRequiredField("spaceID")
	}
	if strings.TrimSpace(v.MeetingID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("meetingID")
	}
	return nil
}

// GetScrum returns the scrum meeting document for a space + date. If the scrum
// document does not exist yet the returned Scrum is an "empty" scrum pre-populated
// with the space roster (mirroring how a not-yet-started meeting is materialised),
// so the UI can render members with no tasks. This follows the house convention of
// returning an empty meeting rather than a 404.
func GetScrum(ctx facade.ContextWithUser, request GetScrumRequest) (scrum dbo4scrumus.Scrum, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	userCtx := ctx.User()
	err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params, err := facade4meetingus.GetMeetingAndSpace(ctx, tx, userCtx, request.SpaceID, request.MeetingID, MeetingRecordFactory{})
		if err != nil {
			return err
		}
		scrum = *params.Meeting.Record.Data().(*dbo4scrumus.Scrum)
		return nil
	})
	return
}
