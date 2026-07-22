package dbo4retrospectus

import (
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/const4retrospectus"
)

// UserRetrospectivesCollection is the canonical name of the user-scoped collection
// that stores a user's personal retrospective drafts (upcoming retro items) per space:
// users/{userID}/retrospectives/{spaceID}.
const UserRetrospectivesCollection = "retrospectives"

// NewSpaceRetrospectiveKey creates the canonical key of a space retrospective record:
// spaces/{spaceID}/ext/retrospectus/meetings/{retrospectiveID}.
func NewSpaceRetrospectiveKey(spaceID coretypes.SpaceID, retrospectiveID string) *record.Key {
	return dbo4meetingus.NewMeetingKey(spaceID, const4retrospectus.ExtensionID, retrospectiveID)
}

// NewUserRetrospectiveKey creates the canonical key of a user's personal retrospective
// record for a space: users/{userID}/retrospectives/{spaceID}.
func NewUserRetrospectiveKey(userID string, spaceID coretypes.SpaceID) *record.Key {
	userKey := dbo4userus.NewUserKey(userID)
	return record.NewKeyWithParentAndID(userKey, UserRetrospectivesCollection, string(spaceID))
}
