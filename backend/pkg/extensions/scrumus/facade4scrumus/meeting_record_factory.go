package facade4scrumus

import (
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
)

// MeetingRecordFactory factory
type MeetingRecordFactory struct {
}

// ExtensionID "scrumus" — scrum records are stored at
// spaces/{spaceID}/ext/scrumus/meetings/{meetingID}
func (MeetingRecordFactory) ExtensionID() coretypes.ExtID {
	return const4srumus.ExtensionID
}

// NewRecordData create new scrum meeting record
func (MeetingRecordFactory) NewRecordData() dbo4meetingus.MeetingInstance {
	return &dbo4scrumus.Scrum{}
}
