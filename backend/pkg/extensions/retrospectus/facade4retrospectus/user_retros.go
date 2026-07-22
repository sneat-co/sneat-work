package facade4retrospectus

import (
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
)

func getUserRetroRecord(uid string, spaceID coretypes.SpaceID, data interface{}) record.Record {
	key := dbo4retrospectus.NewUserRetrospectiveKey(uid, spaceID)
	return record.NewRecordWithData(key, data)
}
