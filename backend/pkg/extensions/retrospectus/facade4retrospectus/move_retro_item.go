package facade4retrospectus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
)

// MoveRetroItem moves item
func MoveRetroItem(ctx facade.ContextWithUser, request MoveRetroItemRequest) (err error) {
	userCtx := ctx.User()
	uid := userCtx.GetUserID()
	var retrospectiveKey *record.Key
	if request.MeetingID == UpcomingRetrospectiveID {
		retrospectiveKey = dbo4retrospectus.NewUserRetrospectiveKey(uid, request.SpaceID)
	} else {
		retrospectiveKey = dbo4retrospectus.NewSpaceRetrospectiveKey(request.SpaceID, request.MeetingID)
	}

	err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		retrospective := new(dbo4retrospectus.Retrospective)
		retrospectiveRecord := record.NewRecordWithData(retrospectiveKey, retrospective)

		err = tx.Get(ctx, retrospectiveRecord)
		//err = txGetRetrospective(ctx, tx, retrospectiveRecord)
		//panic(fmt.Sprintf("err: %v\n retrospectiveRecord: %+v", err, retrospectiveRecord.Data()))
		if err != nil {
			return err
		} else if err := retrospectiveRecord.Error(); err != nil {
			return fmt.Errorf("retrospectiveRecord.Error(): %w", err)
		} else if !retrospectiveRecord.Exists() {
			return fmt.Errorf("retrospective not found by id: %v-%v", request.SpaceID, request.MeetingID)
		}
		if err = dbo4retrospectus.MoveRetroItem(retrospective.Items, request.Item, request.From, request.To); err != nil {
			return err
		}
		if err = txUpdateRetrospective(ctx, tx, retrospectiveKey, retrospective, []update.Update{
			update.ByFieldName("items", retrospective.Items),
		}); err != nil {
			return err
		}
		return nil
	})

	return err
}
