// Package flowcontactus defines Flow's narrow dependency on Contactus.
//
// Flow owns meetings, scrums and retrospectives. It needs a space's contact
// briefs to materialise a meeting roster, but it must not depend on Contactus'
// implementation module. The Contactus contract owns the brief types and the
// extension ID; this package owns the minimal persistence projection Flow reads
// from the stable spaces/{spaceID}/ext/contactus record.
package flowcontactus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// SpaceContacts is the Contactus data needed by Flow. Contact brief semantics
// remain in the ext-contactus contract; Flow neither owns nor reimplements
// Contactus operations.
type SpaceContacts struct {
	briefs4contactus.WithSingleSpaceContactsWithoutContactIDs[*briefs4contactus.ContactBrief]
}

func (v *SpaceContacts) Validate() error {
	return v.WithSingleSpaceContactsWithoutContactIDs.Validate()
}

// SpaceEntry addresses the Contactus module record using its contract-defined
// extension ID.
type SpaceEntry = record.DataWithID[coretypes.ExtID, *SpaceContacts]

func NewSpaceEntry(spaceID coretypes.SpaceID) SpaceEntry {
	return dbo4spaceus.NewSpaceModuleEntry(spaceID, const4contactus.ExtensionID, new(SpaceContacts))
}

// SpaceWorkerParams combines the core space worker with Flow's read projection.
type SpaceWorkerParams = dal4spaceus.ModuleSpaceWorkerParams[*SpaceContacts]

func NewSpaceWorkerParams(userCtx facade.UserContext, spaceID coretypes.SpaceID) *SpaceWorkerParams {
	return dal4spaceus.NewSpaceModuleWorkerParams(
		const4contactus.ExtensionID,
		dal4spaceus.NewSpaceWorkerParams(userCtx, spaceID),
		new(SpaceContacts),
	)
}

var runModuleSpaceWorkerWithUserCtx = dal4spaceus.RunModuleSpaceWorkerWithUserCtx[*SpaceContacts]

// RunSpaceWorker executes against Flow's Contactus projection inside the same
// transaction as the Flow operation.
func RunSpaceWorker(
	ctx facade.ContextWithUser,
	spaceID coretypes.SpaceID,
	worker func(context.Context, dal.ReadwriteTransaction, *SpaceWorkerParams) error,
) error {
	return runModuleSpaceWorkerWithUserCtx(
		ctx,
		spaceID,
		const4contactus.ExtensionID,
		new(SpaceContacts),
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
			return worker(ctx, tx, params)
		},
	)
}
