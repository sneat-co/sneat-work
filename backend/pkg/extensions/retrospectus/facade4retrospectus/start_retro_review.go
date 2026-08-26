package facade4retrospectus

import (
	"context"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/strongo/validation"
)

// StartRetroReview starts review
func StartRetroReview(ctx facade.ContextWithUser, request RetroRequest) (response RetrospectiveResponse, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	err = runRetroWorker(ctx, ctx.User(), request,
		func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			retrospective := params.Meeting.Record.Data().(*dbo4retrospectus.Retrospective)
			retrospective.Stage = dbo4retrospectus.StageReview
			now := time.Now()
			retrospective.TimeLastAction = &now

			var teamRetroUpdates []update.Update
			if teamRetroUpdates, err = moveRetroItemsFromUsers(ctx, tx, params); err != nil {
				return err
			}

			teamRetroUpdates = append(teamRetroUpdates,
				update.ByFieldName("stage", retrospective.Stage),
				update.ByFieldName("timeLastAction", retrospective.TimeLastAction),
			)

			if err = txUpdateRetrospective(ctx, tx, params.Meeting.Key, retrospective, teamRetroUpdates); err != nil {
				return err
			}

			response.ID = request.MeetingID
			response.Data = retrospective
			return err
		})
	return
}

func moveRetroItemsFromUsers(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) (teamRetrosUpdates []update.Update, err error) {
	retrospective := params.Meeting.Record.Data().(*dbo4retrospectus.Retrospective)

	//wg := sync.WaitGroup{}
	// Use a zero-length slice with capacity: appending to a length-N slice would
	// prepend N nil records, which crashes tx.GetMulti against a real backend
	// (nil record has no Key). The nil-guard below was written for exactly this
	// nil-free slice.
	userRetroRecords := make([]record.Record, 0, len(retrospective.Contacts))
	for _, member := range retrospective.Contacts {
		if member.UserID != "" && member.HasRole(const4contactus.SpaceMemberRoleContributor) {
			userRetroRecords = append(userRetroRecords, getUserRetroRecord(member.UserID, params.Space.ID, new(dbo4retrospectus.Retrospective)))
		}
		//}
	}
	if err = tx.GetMulti(ctx, userRetroRecords); err != nil {
		return
	}
	retroItems := make([]*dbo4retrospectus.RetroItem, 0)

	countsByMemberAndType := make(map[string]map[string]int, 0)
	for i, ur := range userRetroRecords {
		if ur == nil {
			continue
		}
		userRetro := ur.Data().(*dbo4retrospectus.Retrospective)

		if len(userRetro.Items) == 0 {
			continue
		}
		userRetroRecord := userRetroRecords[i]
		uid := userRetroRecord.Key().Parent().ID.(string)
		userCounts := make(map[string]int)
		countsByMemberAndType[uid] = userCounts
		for i, retroItem := range userRetro.Items {
			newItemErr := func(message string) error {
				return validation.NewErrBadRecordFieldValue(
					fmt.Sprintf("items[%v]{id=%v}", i, retroItem.ID),
					message,
				)
			}
			if retroItem.Type == "" {
				err = newItemErr("user's retro item has no type")
				return
			}
			if len(retroItem.Children) > 0 {
				err = newItemErr("user's retro item has child items")
				return
			}
			userCounts[retroItem.Type]++
			retroItems = append(retroItems, retroItem)
		}
		if err = txUpdate(ctx, tx, userRetroRecords[i].Key(), []update.Update{
			update.ByFieldName("items", update.DeleteField),
			update.ByFieldName("countsByMemberAndType", update.DeleteField),
		}); err != nil {
			return
		}
	}
	if len(retroItems) > 0 {
		// The review board addresses root-level columns by item TYPE ("type-as-parent"),
		// so we persist the flat per-user items grouped under one container node per type
		// whose ID equals the type. This makes column moves (type-as-parent) and
		// grouping-under-card (real parent ID) resolve through the same tree in MoveRetroItem.
		containers := groupRetroItemsByType(retroItems)
		retrospective.Items = containers
		teamRetrosUpdates = []update.Update{
			update.ByFieldName("items", containers),
		}
	}
	return
}

// groupRetroItemsByType groups a flat list of typed retro items into per-type container
// nodes. Each container's ID (and Type) is the item type, and the typed items become its
// children. Container order follows first-seen type order. This is the canonical
// "type-as-parent" shape the review board and dbo4retrospectus.MoveRetroItem operate on.
func groupRetroItemsByType(items []*dbo4retrospectus.RetroItem) []*dbo4retrospectus.RetroItem {
	if len(items) == 0 {
		return nil
	}
	containersByType := make(map[string]*dbo4retrospectus.RetroItem, len(items))
	containers := make([]*dbo4retrospectus.RetroItem, 0, len(items))
	for _, item := range items {
		container := containersByType[item.Type]
		if container == nil {
			container = &dbo4retrospectus.RetroItem{
				ID:   item.Type,
				Type: item.Type,
			}
			containersByType[item.Type] = container
			containers = append(containers, container)
		}
		container.Children = append(container.Children, item)
	}
	return containers
}
