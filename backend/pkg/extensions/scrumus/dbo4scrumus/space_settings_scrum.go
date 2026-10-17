package dbo4scrumus

import (
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/strongo/validation"
)

// ScrumSettings record
type ScrumSettings struct {
	Duration *dbo4spaceus.MeetingDurationSettings `json:"duration" firestore:"duration"`
}

// Validate validates record
func (v *ScrumSettings) Validate() error {
	if v.Duration != nil {
		if v.Duration.Total < 0 || v.Duration.PerMember < 0 {
			return validation.NewErrBadRecordFieldValue("duration", "duration must be non-negative")
		}
		return v.Duration.Validate()
	}
	return nil
}
