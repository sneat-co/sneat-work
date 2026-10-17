package facade4meetingus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/strongo/validation"
)

// WorkerParams parameters
type WorkerParams struct {
	*flowcontactus.SpaceWorkerParams
	Meeting WorkerMeeting
}

type workerItem struct {
	Key    *record.Key
	Record record.Record
}

func (v workerItem) GetID() string {
	return v.Key.ID.(string)
}

// WorkerSpaceDbo a worker for a space
type WorkerSpaceDbo struct {
	workerItem
}

// Data returns *dbo4spaceus.SpaceDbo
func (v WorkerSpaceDbo) Data() *dbo4spaceus.SpaceDbo {
	return v.Record.Data().(*dbo4spaceus.SpaceDbo)
}

// WorkerMeeting a worker for a meeting
type WorkerMeeting struct {
	workerItem
}

// NewWorkerMeeting creates a new WorkerMeeting
func NewWorkerMeeting(key *record.Key, rec record.Record) WorkerMeeting {
	return WorkerMeeting{workerItem: workerItem{Key: key, Record: rec}}
}

// Data returns *dbo4meetingus.Meeting
func (v WorkerMeeting) Data() *dbo4meetingus.Meeting {
	return v.Record.Data().(dbo4meetingus.MeetingInstance).BaseMeeting()
}

// RecordFactory a factory to create a meeting record
type RecordFactory interface {
	// ExtensionID returns the ID of the extension owning the meeting records (e.g. "scrumus", "retrospectus").
	// Meeting records are stored at spaces/{spaceID}/ext/{extensionID}/meetings/{meetingID}.
	ExtensionID() coretypes.ExtID

	// NewRecordData creates an instance of a meeting record
	NewRecordData() dbo4meetingus.MeetingInstance
}

// Worker is a meeting worker
type Worker = func(ctx context.Context, tx dal.ReadwriteTransaction, params WorkerParams) (err error)

// RunMeetingWorker runs meeting worker
func RunMeetingWorker(ctx context.Context, userCtx facade.UserContext, request Request, recordFactory RecordFactory, worker Worker) error {
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params, err := GetMeetingAndSpace(ctx, tx, userCtx, request.SpaceID, request.MeetingID, recordFactory)
		if err != nil {
			return fmt.Errorf("failed to get meeting & space records: %w", err)
		}
		return worker(ctx, tx, params)
	})
}

// GetMeetingAndSpace retrieve meeting and space records
var GetMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, recordFactory RecordFactory) (params WorkerParams, err error) {
	params.SpaceWorkerParams = flowcontactus.NewSpaceWorkerParams(userCtx, spaceID)
	// Create space parameter
	// Create meeting parameter
	meetingKey := dbo4meetingus.NewMeetingKey(spaceID, recordFactory.ExtensionID(), meetingID)
	params.Meeting = WorkerMeeting{
		workerItem: workerItem{
			Key:    meetingKey,
			Record: record.NewRecordWithData(meetingKey, recordFactory.NewRecordData()),
		},
	}
	records := []record.Record{
		params.Meeting.Record,
		params.Space.Record,
	}
	if err = tx.GetMulti(ctx, records); err != nil {
		return
	}

	if !params.Space.Record.Exists() {
		return params, fmt.Errorf("unknown space ID: %s", params.Space.Key.ID)
	}

	userBelongsToSpace := false
	teamData := params.Space.Data
	if len(teamData.UserIDs) == 0 {
		err = validation.NewErrBadRequestFieldValue("UserIDs",
			fmt.Sprintf("space record have no references to any user, key: %v; data: %+v",
				params.Space.Key.String(),
				teamData,
			))
		return
	}
	userID := userCtx.GetUserID()
	for _, v := range teamData.UserIDs {
		if v == userID {
			userBelongsToSpace = true
			break
		}
	}
	if !userBelongsToSpace {
		err = validation.NewErrBadRequestFieldValue("UserIDs", fmt.Sprintf("User does not belong to team, uid=%v, team.UserIDs: %+v", userID, teamData.UserIDs))
		return
	}

	if !params.Meeting.Record.Exists() {
		meeting := params.Meeting.Data()
		team := params.Space.Data
		contactusSpace := flowcontactus.NewSpaceEntry(params.Space.ID)
		if err := tx.Get(ctx, contactusSpace.Record); err != nil {
			return params, fmt.Errorf("failed to get contactus team record: %w", err)
		}
		meeting.UserIDs = team.UserIDs
		for contactID, teamMember := range contactusSpace.Data.Contacts {
			if teamMember.IsSpaceMember() {
				meeting.AddContact(spaceID, contactID, &dbo4meetingus.MeetingMemberBrief{ContactBrief: *teamMember})
			}
		}
	}
	return
}
