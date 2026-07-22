package facade4retrospectus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/strongo/validation"
)

// DeleteRetroItem deletes item from retrospective
func DeleteRetroItem(ctx facade.ContextWithUser, request RetroItemRequest) (err error) {
	if err = request.Validate(); err != nil {
		return
	}
	if request.Item == "" {
		return validation.NewErrRecordIsMissingRequiredField("item")
	}

	userCtx := ctx.User()
	if request.MeetingID == UpcomingRetrospectiveID {
		return deleteUserRetroItem(ctx, userCtx, request)
	}

	return
}

// deleteUserRetroItem removes a feedback-stage item from the user's canonical
// personal retrospective document at users/{uid}/retrospectives/{spaceID}. This
// mirrors the write path in addRetroItemToUserRetro.
func deleteUserRetroItem(ctx context.Context, userCtx facade.UserContext, request RetroItemRequest) (err error) {
	uid := userCtx.GetUserID()
	userRetroKey := dbo4retrospectus.NewUserRetrospectiveKey(uid, request.SpaceID)
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		userRetro := new(dbo4retrospectus.Retrospective)
		userRetroRecord := record.NewRecordWithData(userRetroKey, userRetro)
		if err = tx.Get(ctx, userRetroRecord); err != nil {
			return err
		}
		if !userRetroRecord.Exists() {
			return nil
		}
		items := make([]*dbo4retrospectus.RetroItem, 0, len(userRetro.Items))
		for _, item := range userRetro.Items {
			if item.ID != request.Item {
				items = append(items, item)
			}
		}
		if len(items) == len(userRetro.Items) {
			return nil
		}
		if err = txUpdate(ctx, tx, userRetroKey, []update.Update{
			update.ByFieldName("items", items),
		}); err != nil {
			return fmt.Errorf("failed to update user retrospective record after deleting item: %w", err)
		}
		return nil
	})
}
