package facade4retrospectus

import (
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
)

func getUserRetroRecord(uid string, spaceID coretypes.SpaceID, data interface{}) dal.Record {
	key := dbo4retrospectus.NewUserRetrospectiveKey(uid, spaceID)
	return dal.NewRecordWithData(key, data)
}
