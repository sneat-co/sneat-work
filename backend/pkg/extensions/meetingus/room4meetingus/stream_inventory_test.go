package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func TestInventoryPagesExistingProviderLocators(t *testing.T) {
	e, _, out, _ := recoveryEpochs(t, 2)
	add := func(product, account string, mode p.Mode, id string) {
		t.Helper()
		name, err := p.NewGroupRoomName(mode)
		if err != nil {
			t.Fatal(err)
		}
		e.put(LocatorKey(account, string(mode), name), &LocatorRecord{Account: account, Mode: string(mode), RoomName: name, Product: product, SpaceID: string(loc.SpaceID), MeetingID: id, Epoch: 1})
	}
	other := loc
	other.MeetingID = "second_show"
	add(string(product), e.svc.cf.account, e.svc.cf.mode, other.MeetingID)
	add(string(product), "different", e.svc.cf.mode, "another_merchant")
	add(string(product), e.svc.cf.account, p.ModeLive, "another_mode")
	add("privatefollow", e.svc.cf.account, e.svc.cf.mode, "private_id")
	page, err := e.svc.ListStreamRecoveryCandidates(e.ctx, product, "", 100)
	if err != nil || page.After != "" || len(page.Locations) != 2 || !slices.Contains(page.Locations, loc) || !slices.Contains(page.Locations, other) {
		t.Fatal(page, err)
	}
	got := map[Location]int{}
	after := ""
	for n := 0; ; n++ {
		page, err = e.svc.ListStreamRecoveryCandidates(e.ctx, product, after, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, loc := range page.Locations {
			got[loc]++
		}
		if page.After == "" {
			if n != 5 {
				t.Fatalf("read %d matching rows; want 5", n)
			}
			break
		}
		if page.After <= after || n > 5 {
			t.Fatal("non-progressing cursor", after, page.After)
		}
		after = page.After
	}
	if len(got) != 2 || got[loc] != 2 || got[other] != 1 || len(out.stopped()) != 0 {
		t.Fatal(got, out.stopped())
	}
}

type inventoryQueryDB struct {
	dal.DB
	query func() (dal.RecordsReader, error)
}

func (db inventoryQueryDB) RunReadonlyTransaction(ctx context.Context, do dal.ROTxWorker, _ ...dal.TransactionOption) error {
	return do(ctx, inventoryQueryTx{query: db.query})
}

type inventoryQueryTx struct {
	dal.ReadTransaction
	query func() (dal.RecordsReader, error)
}

func (tx inventoryQueryTx) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return tx.query()
}

type inventoryFailureRows struct {
	dal.RecordsReader
	nextErr, closeErr error
}

func (r inventoryFailureRows) Next() (record.Record, error) { return nil, r.nextErr }
func (r inventoryFailureRows) Close() error                 { return r.closeErr }

func TestInventoryFailsClosed(t *testing.T) {
	e, _, _, names := recoveryEpochs(t, 1)
	for _, tc := range []struct {
		after string
		limit int
	}{{"", 0}, {"", 101}, {"garbage", 1}, {strings.Repeat("A", 64), 1}} {
		if _, err := e.svc.ListStreamRecoveryCandidates(e.ctx, product, tc.after, tc.limit); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(tc, err)
		}
	}
	for _, kind := range []RoomKind{RoomGroup, RoomPrivateConversation} {
		service := &Service{cf: config{products: map[coretypes.ExtID]ProductBinding{product: {Product: product, Room: kind}}}}
		if _, err := service.ListStreamRecoveryCandidates(e.ctx, product, "", 1); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(kind, err)
		}
	}
	boom := errors.New("read failed")
	for _, query := range []func() (dal.RecordsReader, error){
		func() (dal.RecordsReader, error) { return nil, boom },
		func() (dal.RecordsReader, error) { return inventoryFailureRows{nextErr: boom}, nil },
		func() (dal.RecordsReader, error) {
			return inventoryFailureRows{nextErr: dal.ErrNoMoreRecords, closeErr: boom}, nil
		},
	} {
		page, err := e.svc.ListStreamRecoveryCandidates(facade.WithSneatDB(e.ctx, inventoryQueryDB{DB: e.db, query: query}), product, "", 1)
		if !errors.Is(err, boom) || len(page.Locations) != 0 || page.After != "" {
			t.Fatal(page, err)
		}
	}
	key := LocatorKey(e.svc.cf.account, string(e.svc.cf.mode), names[0])
	var valid LocatorRecord
	e.get(key, &valid)
	for _, corrupt := range []func(*LocatorRecord){
		func(r *LocatorRecord) { r.Account = "other" }, func(r *LocatorRecord) { r.MeetingID = "" }, func(r *LocatorRecord) { r.Mode = "other" }, func(r *LocatorRecord) { r.Epoch = MaxEpochs + 1 },
	} {
		v := valid
		corrupt(&v)
		e.put(key, &v)
		page, err := e.svc.ListStreamRecoveryCandidates(e.ctx, product, "", 100)
		if !errors.Is(err, ErrInvalidRequest) || len(page.Locations) != 0 || page.After != "" {
			t.Fatal(page, err)
		}
	}
}
