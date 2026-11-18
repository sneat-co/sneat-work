package room4meetingus

import (
	"context"
	"errors"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"strings"
	"testing"
	"time"
)

func TestCombinedStageAttendeeSingleQueueAndDetachedOnce(t *testing.T) {
	for _, turn := range []bool{false, true} {
		for _, removal := range []bool{false, true} {
			e, st := expiryEnv(t)
			ch := c.StageAttendeeChange{Stage: stageChange(st.Rev, "host01")}
			if turn {
				ch.Stage.OnAir = append(ch.Stage.OnAir, "user1")
				ch.Stage.Turn = &c.StageTurn{UserID: "user1", PromptID: "prompt1", EndsAt: e.clk.Now().Add(time.Minute)}
			}
			consent := consentOf("user1", c.ConsentYes, "wording1")
			ch.Attendee.Consent = &consent
			if removal {
				r := removalOf("user1", "host01", c.ReasonRevokedMisconduct)
				ch.Attendee.Removal = &r
			}
			before := e.db.writtenJSON()
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				w, err := e.svc.PrepareStageAndAttendeeChangesInTx(ctx, tx, ch)
				if err != nil {
					return err
				}
				if before != e.db.writtenJSON() {
					t.Fatal("prepare wrote")
				}
				// A real remaining owning read proves no preparation eagerly wrote.
				if err = tx.GetMulti(ctx, []record.Record{record.NewRecordWithData(RoomKey(loc), &RoomRecord{})}); err != nil {
					return err
				}
				e.clk.Add(time.Millisecond)
				copy := w
				w.Stage.OnAir[0] = "forged"
				if w.Stage.Turn != nil {
					w.Stage.Turn.UserID = "forged"
				}
				ch.Stage.OnAir[0] = "input-forged"
				if err = w.Apply(ctx); err != nil {
					return err
				}
				return copy.Apply(ctx)
			})
			if err != nil {
				t.Fatal(turn, removal, err)
			}
			got, _ := e.svc.Stage(e.ctx, subject)
			if got.OnAir[0] != "host01" || (turn && got.Turn.UserID != "user1") {
				t.Fatal(got)
			}
			attendee := e.attendee("user1")
			if attendee == nil || attendee.Consents.Broadcast.Answer != c.ConsentYes || (removal && attendee.Removed == nil) {
				t.Fatal(attendee)
			}
			row, ok := e.sweepQueued(1)
			if ok != (turn || removal) || (ok && row.DueAt.After(e.clk.Now())) {
				t.Fatal(row, ok)
			}
		}
	}
}
func TestCombinedStageAttendeeRollbackAndValidation(t *testing.T) {
	for _, mode := range []string{"nil-tx", "wrong-consent-subject", "wrong-removal-subject", "stage", "attendee", "room-read", "queue-read", "room-write", "attendee-write", "queue-write", "no-epoch"} {
		t.Run(mode, func(t *testing.T) {
			e, st := expiryEnv(t)
			ch := c.StageAttendeeChange{Stage: stageChange(st.Rev, "host01", "user1")}
			ch.Stage.Turn = &c.StageTurn{UserID: "user1", PromptID: "prompt1", EndsAt: e.clk.Now().Add(time.Minute)}
			r := removalOf("user1", "host01", c.ReasonRevokedMisconduct)
			ch.Attendee.Removal = &r
			switch mode {
			case "wrong-consent-subject":
				v := consentOf("user1", c.ConsentYes, "v1")
				v.MeetingID = "other"
				ch.Attendee.Consent = &v
			case "wrong-removal-subject":
				r.MeetingID = "other"
			case "stage":
				ch.Stage.Rev++
			case "attendee":
				r.UserID = "invalid/user"
			case "room-read":
				n := 0
				e.db.fault = func(op, key string) error {
					if op == "read" && key == RoomKey(loc).String() {
						n++
						if n == 3 {
							return errors.New("third room read")
						}
					}
					return nil
				}
			case "queue-read":
				e.db.fault = failNth("read", "roomSweeps", 1)
			case "no-epoch":
				var room RoomRecord
				e.get(RoomKey(loc), &room)
				room.CurrentEpoch = 0
				e.put(RoomKey(loc), &room)
			}
			boom := errors.New("synthetic combined write failure")
			if strings.HasSuffix(mode, "write") {
				e.db.fault = func(op, key string) error {
					if op == "write" && ((mode == "room-write" && strings.Contains(key, "/rooms/") && !strings.Contains(key, "/attendees/") && !strings.Contains(key, "/revocations/")) || (mode == "attendee-write" && strings.Contains(key, "/attendees/")) || (mode == "queue-write" && strings.Contains(key, "roomSweeps"))) {
						return boom
					}
					return nil
				}
			}
			before := e.db.writtenJSON()
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if mode == "nil-tx" {
					tx = nil
				}
				w, err := e.svc.PrepareStageAndAttendeeChangesInTx(ctx, tx, ch)
				if err != nil {
					return err
				}
				first := w.Apply(ctx)
				if strings.HasSuffix(mode, "write") && !errors.Is(w.Apply(ctx), first) {
					t.Fatal("Apply error not cached")
				}
				return first
			})
			if err == nil || before != e.db.writtenJSON() {
				t.Fatal(mode, err)
			}
		})
	}
}
