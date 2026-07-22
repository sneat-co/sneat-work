package facade4retrospectus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

var txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, record record.Record) (err error) {
	return getRetrospective(ctx, tx, record)
}

var getRetrospective = func(ctx context.Context, getter dal.ReadSession, record record.Record) error {
	return getter.Get(ctx, record)
}
