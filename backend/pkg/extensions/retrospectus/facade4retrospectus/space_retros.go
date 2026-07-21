package facade4retrospectus

import (
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
)

func getSpaceRetroDocKey(spaceID coretypes.SpaceID, meetingID string) *dal.Key {
	return dbo4retrospectus.NewSpaceRetrospectiveKey(spaceID, meetingID)
}
