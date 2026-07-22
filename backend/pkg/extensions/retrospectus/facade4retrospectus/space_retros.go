package facade4retrospectus

import (
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
)

func getSpaceRetroDocKey(spaceID coretypes.SpaceID, meetingID string) *record.Key {
	return dbo4retrospectus.NewSpaceRetrospectiveKey(spaceID, meetingID)
}
