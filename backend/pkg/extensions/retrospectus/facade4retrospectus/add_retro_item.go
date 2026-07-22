package facade4retrospectus

import (
	"context"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/validate"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/strongo/random"
	"github.com/strongo/validation"
)

// UpcomingRetrospectiveID "upcoming"
const UpcomingRetrospectiveID = "upcoming"

// RetroItemRequest request params
type RetroItemRequest struct {
	facade4meetingus.Request
	Type string `json:"type"`
	Item string `json:"item"`
}

// Validate validates request
func (v *RetroItemRequest) Validate() error {
	if err := v.Request.Validate(); err != nil {
		return err
	}
	if v.Type == "" {
		return validation.NewErrRecordIsMissingRequiredField("type")
	}
	if !dbo4retrospectus.IsKnownItemType(v.Type) {
		return validation.NewErrBadRequestFieldValue("type", fmt.Sprintf("unknown item type: %v", v.Type))
	}
	return nil
}

// AddRetroItemRequest request params
type AddRetroItemRequest struct {
	RetroItemRequest
	Title string `json:"title"`
}

// AddRetroItemResponse response
type AddRetroItemResponse struct {
	ID          string    `json:"id"`
	TimeCreated time.Time `json:"timeCreated"`
}

// Validate validates response
func (v *AddRetroItemRequest) Validate() error {
	if err := v.RetroItemRequest.Validate(); err != nil {
		return err
	}
	if err := validate.RequestTitle(v.Title, "title"); err != nil {
		return err
	}
	if v.Title == "" {
		return validation.NewErrRecordIsMissingRequiredField("title")
	}
	return nil
}

// AddRetroItem adds item to retrospective
func AddRetroItem(ctx facade.ContextWithUser, request AddRetroItemRequest) (response AddRetroItemResponse, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	if request.MeetingID == UpcomingRetrospectiveID {
		response, err = addRetroItemToUserRetro(ctx, request)
		if err != nil {
			err = fmt.Errorf("failed to add item to future retrospective: %w", err)
		}
	} else {
		response, err = addRetroItemToSpaceRetro(ctx, request)
		if err != nil {
			err = fmt.Errorf("failed to add item to specific retrospective: %w", err)
		}
	}
	return
}

func addItemWithUniqueID(item *dbo4retrospectus.RetroItem, items []*dbo4retrospectus.RetroItem) []*dbo4retrospectus.RetroItem {
UniqueID:
	for {
		item.ID = random.ID(5)
		for i := 0; i < len(items); i++ {
			if items[i].ID == item.ID {
				continue UniqueID
			}
		}
		break
	}
	return append(items, item)
}

// addRetroItemToUserRetro adds a feedback-stage item to the user's canonical
// personal retrospective document at users/{uid}/retrospectives/{spaceID}. This
// is the document that StartRetroReview's moveRetroItemsFromUsers reads to seed
// the review board. Items carry a minted ID and a validated Type so the review
// step (which requires both) picks them up with no seeding.
func addRetroItemToUserRetro(ctx facade.ContextWithUser, request AddRetroItemRequest) (response AddRetroItemResponse, err error) {
	userCtx := ctx.User()
	uid := userCtx.GetUserID()

	user := dbo4userus.NewUserEntry(uid)
	userRetroKey := dbo4retrospectus.NewUserRetrospectiveKey(uid, request.SpaceID)

	err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		started := time.Now()

		userRetro := new(dbo4retrospectus.Retrospective)
		userRetroRecord := record.NewRecordWithData(userRetroKey, userRetro)
		if err = tx.GetMulti(ctx, []record.Record{user.Record, userRetroRecord}); err != nil {
			return err
		}

		if userSpaceInfo := user.Data.GetUserSpaceInfoByID(request.SpaceID); userSpaceInfo == nil {
			return validation.NewErrBadRequestFieldValue("space", fmt.Sprintf("user does not belong to this team %v, uid=%v", request.SpaceID, uid))
		}

		item := dbo4retrospectus.RetroItem{
			Title:   request.Title,
			Type:    request.Type,
			Created: started,
			By: &dbo4retrospectus.RetroUser{
				UserID: uid,
				Title:  user.Data.Names.GetFullName(),
			},
		}
		userRetro.Items = addItemWithUniqueID(&item, userRetro.Items)

		if err = item.Validate(); err != nil {
			return fmt.Errorf("invalid retro item: %w", err)
		}

		if userRetroRecord.Exists() {
			updates := []update.Update{
				update.ByFieldName("items", userRetro.Items),
			}
			if err = txUpdate(ctx, tx, userRetroKey, updates); err != nil {
				return fmt.Errorf("failed to update user retrospective record: %w", err)
			}
		} else {
			userRetroRecord.MarkAsChanged()
			if err = tx.Set(ctx, userRetroRecord); err != nil {
				return fmt.Errorf("failed to create user retrospective record: %w", err)
			}
		}
		response = AddRetroItemResponse{
			ID:          item.ID,
			TimeCreated: item.Created,
		}
		return nil
	})
	return
}

func addRetroItemToSpaceRetro(ctx facade.ContextWithUser, request AddRetroItemRequest) (response AddRetroItemResponse, err error) {
	userCtx := ctx.User()
	uid := userCtx.GetUserID()
	retrospectiveKey := getSpaceRetroDocKey(request.SpaceID, request.MeetingID)

	user := dbo4userus.NewUserEntry(uid)

	if err = dal4userus.GetUser(ctx, nil, user); err != nil {
		err = fmt.Errorf("failed to get user record: %w", err)
		return
	}

	err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, transaction dal.ReadwriteTransaction) error {
		now := time.Now()
		retrospective := new(dbo4retrospectus.Retrospective)
		retrospectiveRecord := record.NewRecordWithData(retrospectiveKey, retrospective)
		var isNew bool

		if err = txGetRetrospective(ctx, transaction, retrospectiveRecord); err != nil {
			return err
		} else if !retrospectiveRecord.Exists() {
			isNew = true
			response.TimeCreated = now
			retrospective = new(dbo4retrospectus.Retrospective)
			retrospective.TimeLastAction = &response.TimeCreated
		}

		if retrospective.Items == nil {
			retrospective.Items = make([]*dbo4retrospectus.RetroItem, 0, 1)
		}

		item := dbo4retrospectus.RetroItem{
			Title:   request.Title,
			Type:    request.Type,
			Created: now,
		}

		// adds item to retrospective
		{
			if user.Data.Names.FullName == "" {
				return fmt.Errorf("user[%v].Title is empty: %+v", uid, user)
			}

			if request.MeetingID != UpcomingRetrospectiveID {
				item.By = &dbo4retrospectus.RetroUser{
					UserID: uid,
					Title:  user.Data.Names.FullName,
				}
				if item.By.Title == "" {
					item.By.Title = user.Data.Names.GetFullName()
				}
			}
			retrospective.Items = addItemWithUniqueID(&item, retrospective.Items)
		}

		if err = retrospective.Validate(); err != nil {
			return err
		}

		if isNew {
			if err = txCreateRetrospective(ctx, transaction, retrospectiveKey, retrospective); err != nil {
				return fmt.Errorf("failed to create retrospective record: %w", err)
			}
		} else {
			updates := []update.Update{
				update.ByFieldName("lastAction", response.TimeCreated),
				update.ByFieldName("items", dal.ArrayUnion(item)),
				update.ByFieldName(
					fmt.Sprintf("countsByMemberAndType.%v.%v", uid, request.Type),
					dal.Increment(1),
				),
			}
			if err = txUpdate(ctx, transaction, retrospectiveKey, updates); err != nil {
				return fmt.Errorf("failed to update retrospective record: %w", err)
			}
		}
		return err
	})
	response.ID = retrospectiveKey.ID.(string)
	return
}
