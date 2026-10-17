package api4scrumus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

// meetingParams holds records settings for MeetingID entity
var meetingParams = facade4meetingus.Params{
	RecordFactory: facade4scrumus.MeetingRecordFactory{},
	BeforeSafe:    beforeSafeScrum,
}

var updateLastScrumIDIfNeeded = facade4scrumus.UpdateLastScrumIDIfNeeded

func beforeSafeScrum(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
	if err := updateLastScrumIDIfNeeded(ctx, tx, params); err != nil {
		return fmt.Errorf("failed to update space with last scrum ID: %w", err)
	}
	return nil
}
