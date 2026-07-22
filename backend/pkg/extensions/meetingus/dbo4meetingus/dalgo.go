package dbo4meetingus

import (
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// MeetingsCollection is the canonical name of the collection that stores meeting records
// (scrums, retrospectives, and other meeting kinds) under the owning extension's
// space module document: spaces/{spaceID}/ext/{extensionID}/meetings/{meetingID}.
const MeetingsCollection = "meetings"

// NewMeetingKey creates the canonical key of a meeting record:
// spaces/{spaceID}/ext/{extensionID}/meetings/{meetingID}.
func NewMeetingKey(spaceID coretypes.SpaceID, extensionID coretypes.ExtID, meetingID string) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(spaceID, extensionID, MeetingsCollection, meetingID)
}
