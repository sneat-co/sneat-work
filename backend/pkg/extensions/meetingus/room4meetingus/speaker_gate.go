package room4meetingus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// speakerGate is the room's own check on a speaker, whatever the product
// decided (backstage docs/askstage/VIDEO_ROOM_BUILD_PLAN.md, Meetingus slice
// 7): the stored stage must hold the person's accepted, unexpired turn, and
// their attendee record a broadcast "yes". It runs at every authorisation
// (entry, the later entry transactions, reconnects and State), so a turn that
// ended or a consent withdrawn stops the next token. It returns the accepted turn when the speaker may enter.
func speakerGate(ctx context.Context, tx dal.ReadTransaction, loc Location, userID string, now time.Time) (c.StageTurn, c.Reason, error) {
	room := &RoomRecord{}
	roomRec := record.NewRecordWithData(RoomKey(loc), room)
	att := newAttendeeRead(loc, userID)
	if err := tx.GetMulti(ctx, []record.Record{roomRec, att.rec}); err != nil {
		return c.StageTurn{}, "", err
	}
	if !roomRec.Exists() || room.Stage == nil || room.Stage.Turn == nil ||
		room.Stage.Turn.UserID != userID || !idPattern.MatchString(room.Stage.Turn.PromptID) || !now.Before(room.Stage.Turn.EndsAt) {
		return c.StageTurn{}, c.ReasonTurnRequired, nil
	}
	if a := att.stored(); a == nil || a.Consents == nil || a.Consents.Broadcast == nil ||
		a.Consents.Broadcast.Answer != c.ConsentYes {
		return c.StageTurn{}, c.ReasonConsentRequired, nil
	}
	return *room.Stage.Turn, "", nil
}
