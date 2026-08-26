//go:build firestore_e2e

package e2e4retrospectus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
)

// createRealUser creates a user record via the real facade4auth.CreateUserRecords
// facade (isCreateDefaultSpaces=false so no extra spaces are provisioned). The
// user id is taken from the ctx's user id. Requires overrideAuthUserInfo to have
// been called for this uid.
func createRealUser(t *testing.T, u authUser) {
	t.Helper()
	ctx := facade.NewContextWithUserID(context.Background(), u.uid)
	firstName, lastName := person.DeductNamesFromFullName(u.fullName)
	_, err := facade4auth.CreateUserRecords(ctx, dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "password", ID: u.email},
		Email:       u.email,
		Names: person.NameFields{
			FullName:  u.fullName,
			FirstName: firstName,
			LastName:  lastName,
		},
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "e2e", RemoteAddr: "127.0.0.1"},
	}, false)
	if err != nil {
		t.Fatalf("CreateUserRecords(%s) failed: %v", u.uid, err)
	}
}

// createTeamSpace creates a team space owned by the given user via the real
// facade4spaceus.CreateSpace facade. A "company" space is the codebase's
// multi-user team space (there is no dedicated SpaceTypeTeam constant). Returns
// the created space id.
func createTeamSpace(t *testing.T, ownerUID, title string) coretypes.SpaceID {
	t.Helper()
	ctx := facade.NewContextWithUserID(context.Background(), ownerUID)
	params, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeCompany,
		Title: title,
	})
	if err != nil {
		t.Fatalf("CreateSpace failed: %v", err)
	}
	if params.Space.ID == "" {
		t.Fatal("CreateSpace returned empty space id")
	}
	return params.Space.ID
}

// seedSpaceMembership makes the given user a full member of an existing space.
//
// This is the one deliberately-seeded step: the production join path (invite ->
// claim) is a separate subsystem out of scope for a retro e2e. We reproduce the
// exact linkage that the join flow persists, so the retro facades see a genuine
// member:
//   - the uid is added to spaces/{id}.userIDs,
//   - the uid is added to spaces/{id}/ext/contactus.userIDs and a contact brief
//     carrying the uid + member/contributor roles is added there,
//   - a space brief is added to the user record.
//
// It is applied to BOTH the space creator (whose contactus-space membership
// facade4spaceus.CreateSpace does not fully populate) and the invited second
// user. All subsequent retro actions by these users go through the real facades.
func seedSpaceMembership(t *testing.T, spaceID coretypes.SpaceID, u authUser, contactID string) {
	t.Helper()
	ctx := context.Background()
	err := facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := time.Now()

		space := dbo4spaceus.NewSpaceEntry(spaceID)
		contactusSpace := flowcontactus.NewSpaceEntry(spaceID)
		user := dbo4userus.NewUserEntry(u.uid)
		if err := tx.GetMulti(ctx, []record.Record{space.Record, contactusSpace.Record, user.Record}); err != nil {
			return err
		}

		roles := []string{
			const4contactus.SpaceMemberRoleMember,
			const4contactus.SpaceMemberRoleContributor,
		}
		firstName, lastName := person.DeductNamesFromFullName(u.fullName)

		// (1) space.userIDs
		space.Data.AddUserID(u.uid)
		space.Data.IncreaseVersion(now, u.uid)
		if err := space.Data.Validate(); err != nil {
			return err
		}

		// (2) contactus space: userIDs + contact brief with UserID + roles.
		//     Reuse an existing contact for this user (e.g. the creator contact
		//     that CreateSpace already added) instead of creating a duplicate.
		contactusSpace.Data.AddUserID(u.uid)
		if existingID, _ := contactusSpace.Data.GetContactBriefByUserID(u.uid); existingID != "" {
			contactID = existingID
		}
		memberBrief := &briefs4contactus.ContactBrief{}
		memberBrief.Type = briefs4contactus.ContactTypePerson
		memberBrief.Names = &person.NameFields{FullName: u.fullName, FirstName: firstName, LastName: lastName}
		memberBrief.Gender = "unknown"
		memberBrief.UserID = u.uid
		memberBrief.Roles = roles
		memberBrief.Joined = true
		contactusSpace.Data.AddContact(contactID, memberBrief)
		if err := contactusSpace.Data.Validate(); err != nil {
			return err
		}

		// (3) user's space brief.
		userSpaceBrief := &dbo4userus.UserSpaceBrief{
			SpaceBrief:    space.Data.SpaceBrief,
			UserContactID: contactID,
			Roles:         roles,
		}
		user.Data.SetSpaceBrief(spaceID, userSpaceBrief)
		if err := user.Data.Validate(); err != nil {
			return err
		}

		// NOTE: use tx.Set per record rather than tx.SetMulti. In
		// dalgo2firestore@v0.9.0 tx.SetMulti issues non-transactional doc.Set
		// writes (and swallows the error), which are dropped inside a
		// read-write transaction; tx.Set correctly registers the write on the
		// Firestore transaction.
		space.Record.MarkAsChanged()
		contactusSpace.Record.MarkAsChanged()
		user.Record.MarkAsChanged()
		for _, rec := range []record.Record{space.Record, contactusSpace.Record, user.Record} {
			if err := tx.Set(ctx, rec); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seedSpaceMembership(%s) failed: %v", u.uid, err)
	}
}

// NOTE: feedback items are no longer seeded directly into the user retro doc.
// The e2e now drives the REAL AddRetroItem facade (upcoming path), which persists
// to the canonical users/{uid}/retrospectives/{spaceID} document with minted ids
// and validated types. See addFeedbackItem / assertUserRetroItems in
// retro_e2e_test.go.
