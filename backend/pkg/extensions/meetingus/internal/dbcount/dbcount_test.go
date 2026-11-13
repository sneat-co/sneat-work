package dbcount

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
)

type doc struct {
	N int `json:"n" firestore:"n"`
}

var (
	room   = record.NewKeyWithID("spaces", "s1")
	ext    = record.NewKeyWithParentAndID(room, "ext", "meetingus")
	rooms  = func(id string) *record.Key { return record.NewKeyWithParentAndID(ext, "rooms", id) }
	neutra = record.NewKeyWithID("ext", "meetingus")
	inbox  = func(id string) *record.Key { return record.NewKeyWithParentAndID(neutra, "providerInbox", id) }
)

func newDB(t *testing.T) *DB {
	t.Helper()
	return New(dalgo2memory.New(dalgo2memory.FirestoreProfile()))
}

func rec(k *record.Key, n int) record.Record { return record.NewRecordWithData(k, &doc{N: n}) }

func seed(t *testing.T, d *DB, keys ...*record.Key) {
	t.Helper()
	if err := d.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for _, k := range keys {
			if err := tx.Set(ctx, rec(k, 1)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, got Counts, s string) {
	t.Helper()
	if got.String() != s {
		t.Fatalf("got  %s\nwant %s", got, s)
	}
}

func TestLabel(t *testing.T) {
	for k, w := range map[*record.Key]string{
		rooms("r1"): "rooms",
		record.NewKeyWithParentAndID(rooms("r1"), "epochs", "1"): "rooms/epochs",
		inbox("e1"):                       "providerInbox",
		record.NewKeyWithID("users", "u"): "users",
	} {
		if got := Label(k); got != w {
			t.Errorf("%v: %s, want %s", k, got, w)
		}
	}
}

func TestCountsArithmetic(t *testing.T) {
	a := Counts{Reads: map[string]int{"x": 3, "y": 1}, Writes: map[string]int{"x": 2}, AbortedWrites: 4, Transactions: 3, Attempts: 5}
	b := Counts{Reads: map[string]int{"x": 1, "y": 1}, Writes: map[string]int{}, AbortedWrites: 1, Transactions: 1, Attempts: 1}
	d := a.Sub(b)
	want(t, d, "reads 2 {x:2} writes 2 {x:2} tx 2/4")
	if d.AbortedWrites != 3 || a.TotalReads() != 4 || a.TotalWrites() != 2 {
		t.Fatalf("%+v", d)
	}
}

func query(collection string) dal.Query {
	return dal.From(dal.NewCollectionRef(collection, "", neutra)).NewQuery().Limit(10).
		SelectIntoRecord(func() record.Record { return record.NewRecordWithData(inbox("x"), &doc{}) })
}

func drain(t *testing.T, r dal.RecordsReader) {
	t.Helper()
	for {
		if _, err := r.Next(); err != nil {
			if !errors.Is(err, dal.ErrNoMoreRecords) {
				t.Fatal(err)
			}
			break
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	_ = r.Close() // a second Close bills nothing more
}

// reads exercises every read method of s and returns nothing.
func reads(t *testing.T, ctx context.Context, s dal.ReadSession) {
	t.Helper()
	if err := s.Get(ctx, rec(rooms("r1"), 0)); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists(ctx, rooms("missing")); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := s.GetMulti(ctx, []record.Record{rec(rooms("r1"), 0), rec(inbox("e1"), 0)}); err != nil {
		t.Fatal(err)
	}
	r, err := s.ExecuteQueryToRecordsReader(ctx, query("providerInbox"))
	if err != nil {
		t.Fatal(err)
	}
	drain(t, r)
	r, err = s.ExecuteQueryToRecordsReader(ctx, query("nothing"))
	if err != nil {
		t.Fatal(err)
	}
	drain(t, r)
	_, _ = s.ExecuteQueryToRecordsetReader(ctx, query("providerInbox"))
}

const readsWant = "reads 7 {(empty query):1 (recordset query):1 providerInbox:2 rooms:3} writes 0 {} tx 0/0"

func TestTopLevelReads(t *testing.T) {
	d := newDB(t)
	seed(t, d, rooms("r1"), inbox("e1"))
	want(t, d.Measure(func() { reads(t, context.Background(), d) }), readsWant)
}

func TestReadonlyTransactionReads(t *testing.T) {
	d := newDB(t)
	seed(t, d, rooms("r1"), inbox("e1"))
	want(t, d.Measure(func() {
		if err := d.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
			reads(t, ctx, tx)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}), readsWant)
}

func writeAll(ctx context.Context, tx dal.ReadwriteTransaction) error {
	us := []update.Update{update.ByFieldName("n", 2)}
	return errors.Join(
		tx.Set(ctx, rec(rooms("a"), 1)),
		tx.SetMulti(ctx, []record.Record{rec(rooms("b"), 1), rec(inbox("c"), 1)}),
		tx.Insert(ctx, rec(rooms("d"), 1)),
		tx.InsertMulti(ctx, []record.Record{rec(rooms("e"), 1)}),
		tx.Update(ctx, rooms("r1"), us),
		tx.UpdateRecord(ctx, rec(rooms("r1"), 0), us),
		tx.UpdateMulti(ctx, []*record.Key{rooms("r1")}, us),
		tx.Delete(ctx, inbox("e1")),
		tx.DeleteMulti(ctx, []*record.Key{rooms("b")}),
	)
}

func TestReadwriteTransactionCommit(t *testing.T) {
	d := newDB(t)
	seed(t, d, rooms("r1"), inbox("e1"))
	got := d.Measure(func() {
		if err := d.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			reads(t, ctx, tx)
			return writeAll(ctx, tx)
		}); err != nil {
			t.Fatal(err)
		}
	})
	want(t, got, "reads 7 {(empty query):1 (recordset query):1 providerInbox:2 rooms:3} writes 10 {providerInbox:2 rooms:8} tx 1/1")
}

func TestReadwriteTransactionAbort(t *testing.T) {
	d := newDB(t)
	seed(t, d, rooms("r1"))
	boom := errors.New("boom")
	got := d.Measure(func() {
		err := d.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Get(ctx, rec(rooms("r1"), 0)); err != nil {
				return err
			}
			_ = tx.Set(ctx, rec(rooms("a"), 1))
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
	})
	want(t, got, "reads 1 {rooms:1} writes 0 {} tx 1/1")
	if got.AbortedWrites != 1 {
		t.Fatal(got.AbortedWrites)
	}
}

func TestRetryFirstAttempt(t *testing.T) {
	d := newDB(t)
	seed(t, d, rooms("r1"))
	d.RetryFirstAttempt = true
	got := d.Measure(func() {
		if err := d.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Get(ctx, rec(rooms("r1"), 0)); err != nil {
				return err
			}
			return tx.Set(ctx, rec(rooms("a"), 1))
		}); err != nil {
			t.Fatal(err)
		}
	})
	want(t, got, "reads 2 {rooms:2} writes 1 {rooms:1} tx 1/2")
	if got.AbortedWrites != 1 {
		t.Fatal(got.AbortedWrites)
	}
	// a first attempt that fails on its own is not retried
	boom := errors.New("boom")
	got = d.Measure(func() {
		if err := d.RunReadwriteTransaction(context.Background(), func(context.Context, dal.ReadwriteTransaction) error {
			return boom
		}); !errors.Is(err, boom) {
			t.Fatal(err)
		}
	})
	want(t, got, "reads 0 {} writes 0 {} tx 1/1")
}

// failingDB fails every query and never runs a transaction worker.
type failingDB struct{ dal.DB }

var errQuery = errors.New("query failed")

func (failingDB) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return nil, errQuery
}

func (failingDB) RunReadwriteTransaction(context.Context, dal.RWTxWorker, ...dal.TransactionOption) error {
	return errQuery
}

func TestFailures(t *testing.T) {
	d := New(failingDB{DB: dalgo2memory.New(dalgo2memory.FirestoreProfile())})
	got := d.Measure(func() {
		if _, err := d.ExecuteQueryToRecordsReader(context.Background(), query("x")); !errors.Is(err, errQuery) {
			t.Fatal(err)
		}
		if err := d.RunReadwriteTransaction(context.Background(), nil); !errors.Is(err, errQuery) {
			t.Fatal(err)
		}
	})
	want(t, got, "reads 1 {(empty query):1} writes 0 {} tx 1/0")
}
