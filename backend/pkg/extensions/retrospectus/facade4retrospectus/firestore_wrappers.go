package facade4retrospectus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dal4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
)

var (
	getRetroSpaceEntry = dal4retrospectus.GetRetroSpaceEntry
	getUser            = dal4userus.GetUser
	txGetUsers         = dal4userus.TxGetUsers
	runSpaceWorker     = flowcontactus.RunSpaceWorker
)

//var fsRunTransaction = db.RunTransaction

var txCreate = func(ctx context.Context, inserter dal.ReadwriteTransaction, record record.Record) error {
	return inserter.Insert(ctx, record)
}

var txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	return updater.Update(ctx, key, updates, preconditions...)
}

var txUpdateSpace = dal4spaceus.TxUpdateSpace

var txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
	if retrospective.Version == 0 {
		retrospective.Version = 1
	}
	if err := retrospective.Validate(); err != nil {
		return err
	}
	record := record.NewRecordWithData(key, retrospective)
	return txCreate(ctx, tx, record)
}

var txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
	retrospective.Version++
	return txUpdate(ctx, tx, key, append(updates, update.ByFieldName("v", retrospective.Version)), opts...)
}
