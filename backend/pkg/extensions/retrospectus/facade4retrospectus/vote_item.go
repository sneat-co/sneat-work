package facade4retrospectus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/strongo/validation"
)

// VoteItemRequest request
type VoteItemRequest struct {
	RetroItemRequest
	Points int `json:"points"`
}

// Validate validates request
func (v *VoteItemRequest) Validate() error {
	if err := v.RetroItemRequest.Validate(); err != nil {
		return err
	}
	if v.Points == 0 {
		return validation.NewErrRecordIsMissingRequiredField("points")
	}
	return nil
}

var validateVoteItem = func(v *VoteItemRequest) error {
	return v.Validate()
}

// VoteItem votes an item
func VoteItem(ctx facade.ContextWithUser, request VoteItemRequest) error {
	if err := validateVoteItem(&request); err != nil {
		return err
	}
	userCtx := ctx.User()
	uid := userCtx.GetUserID()
	err := runRetroWorker(ctx, userCtx, request.Request,
		func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			retrospective := params.Meeting.Record.Data().(*dbo4retrospectus.Retrospective)
			nodesByID, err := retrospective.GetMapOfRetroItemsByID()
			if err != nil {
				return err
			}
			itemNode := nodesByID[request.Item]
			if itemNode == nil {
				return fmt.Errorf("%w: item id=%v", dbo4retrospectus.ErrItemNotFound, request.Item)
			}
			item := itemNode.Item()
			points := item.VotesByUser[uid]
			if points == request.Points {
				return nil
			}

			// Mutate the vote in the in-memory tree, then persist the whole
			// `items` array. A positional field-path update such as
			// "items.0.children.0.votesByUser.<uid>" cannot be used: Firestore
			// field paths address MAP keys, not array indices, so such an update
			// rewrites the `items` array into a map and corrupts the document.
			// This mirrors how MoveRetroItem persists tree changes.
			if request.Points == 0 {
				delete(item.VotesByUser, uid)
			} else {
				if item.VotesByUser == nil {
					item.VotesByUser = make(map[string]int, 1)
				}
				item.VotesByUser[uid] = request.Points
			}
			updates := []update.Update{
				update.ByFieldName("items", retrospective.Items),
			}
			if err = txUpdateRetrospective(ctx, tx, params.Meeting.Key, retrospective, updates); err != nil {
				return err
			}
			return err
		})
	return err
}
