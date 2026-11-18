package room4meetingus

import (
	"context"
	"errors"
	"reflect"
	"regexp"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// StreamCandidatePage lists locations with recorded provider epochs. It never
// represents proof that a stream is active, stopped, or safe to take over.
type StreamCandidatePage struct {
	Locations []Location
	// After is the last inspected locator's ID on a full page. It may be set
	// even when all scanned rows belonged to a different provider account.
	After string
}

var locatorDigest = regexp.MustCompile("^[0-9a-f]{64}$")

// ListStreamRecoveryCandidates is a server-side read for one RoomShow binding.
// At most limit (1..100) locator records are read. The existing locators span
// historical epochs and closed rooms. Deduplicate locations across pages before
// use. A complete stable traversal requires admission of new streams to be
// quiescent externally. This method neither claims ownership nor calls a provider.
func (s *Service) ListStreamRecoveryCandidates(ctx context.Context, product coretypes.ExtID, after string, limit int) (StreamCandidatePage, error) {
	if s.cf.products[product].Room != RoomShow || limit < 1 || limit > 100 || (after != "" && !locatorDigest.MatchString(after)) {
		return StreamCandidatePage{}, ErrInvalidRequest
	}
	q := dal.From(dal.NewCollectionRef(locatorsCollection, "", extKey())).NewQuery().
		WhereField("product", dal.Equal, string(product)).OrderBy(dal.Ascending(dal.DocumentID())).Limit(limit)
	if after != "" {
		q = q.StartAfter(dal.Cursor(after))
	}
	query := q.SelectIntoRecord(func() record.Record {
		return record.NewRecordWithIncompleteKey(locatorsCollection, reflect.String, &LocatorRecord{})
	})
	var page StreamCandidatePage
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) (err error) {
		page = StreamCandidatePage{}
		seen := make(map[Location]bool)
		rows, err := tx.ExecuteQueryToRecordsReader(ctx, query)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, rows.Close()) }()
		last := after
		for range limit {
			row, err := rows.Next()
			if errors.Is(err, dal.ErrNoMoreRecords) {
				return nil
			}
			if err != nil {
				return err
			}
			l := row.Data().(*LocatorRecord)
			id, _ := row.Key().ID.(string)
			mode, valid := p.ParseGroupRoomName(l.RoomName)
			loc := Location{Product: product, SpaceID: coretypes.SpaceID(l.SpaceID), MeetingID: l.MeetingID}
			if !loc.valid() || l.Product != string(product) || !accountPattern.MatchString(l.Account) || !valid || string(mode) != l.Mode || l.Epoch < 1 || l.Epoch > MaxEpochs || id <= last || row.Key().String() != LocatorKey(l.Account, l.Mode, l.RoomName).String() {
				return ErrInvalidRequest
			}
			last = id
			if s.cf.account == l.Account && s.cf.mode == mode && !seen[loc] {
				seen[loc] = true
				page.Locations = append(page.Locations, loc)
			}
		}
		page.After = last
		return nil
	})
	if err != nil {
		return StreamCandidatePage{}, err
	}
	return page, nil
}
