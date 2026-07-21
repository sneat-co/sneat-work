package facade4retrospectus

import (
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/const4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
)

// MeetingRecordFactory factory
type MeetingRecordFactory struct {
}

// ExtensionID "retrospectus" — retrospective records are stored at
// spaces/{spaceID}/ext/retrospectus/meetings/{meetingID}
func (MeetingRecordFactory) ExtensionID() coretypes.ExtID {
	return const4retrospectus.ExtensionID
}

// NewRecordData creates new retrospective meeting record
func (MeetingRecordFactory) NewRecordData() dbo4meetingus.MeetingInstance {
	return &dbo4retrospectus.Retrospective{}
}
