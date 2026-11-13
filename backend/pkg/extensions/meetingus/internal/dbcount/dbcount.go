// Package dbcount is a test-only dal.DB wrapper that counts document reads
// and writes per collection the way Firestore bills them, so tests can pin
// what a room operation costs. It lives under meetingus/internal so no other
// module can import it; a guard test fails if any non-test package does.
//
// Billing model (Firestore):
//   - a read is one document fetched by Get, GetMulti (per key), Exists, or
//     returned by a query; a query that returns nothing costs one read;
//   - reads are billed for every transaction attempt, including attempts
//     that are rolled back and retried;
//   - a write (Set, Insert, Update, Delete, per document) is billed only when
//     its transaction commits, so writes of a rolled-back attempt are not
//     counted (they are counted in AbortedWrites).
//
// Collections are labelled by their collection path with the leading
// "spaces/ext/" or "ext/" removed, e.g. "rooms/epochs/admissions" or
// "entryAttempts".
package dbcount

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
)

// EmptyQuery labels the one read billed for a query that returned nothing.
const EmptyQuery = "(empty query)"

// Counts is a snapshot of what was billed.
type Counts struct {
	Reads  map[string]int // per collection
	Writes map[string]int // per collection, committed only (deletes included)
	// AbortedWrites: writes of read-write attempts that did not commit.
	AbortedWrites int
	// Transactions: read-write transactions run; Attempts: their attempts
	// (more than Transactions when an attempt was retried).
	Transactions, Attempts int
}

// TotalReads is the sum of Reads.
func (c Counts) TotalReads() int { return sum(c.Reads) }

// TotalWrites is the sum of Writes.
func (c Counts) TotalWrites() int { return sum(c.Writes) }

func sum(m map[string]int) (n int) {
	for _, v := range m {
		n += v
	}
	return n
}

// Sub returns c minus earlier (the cost of what ran in between).
func (c Counts) Sub(earlier Counts) Counts {
	return Counts{Reads: subMap(c.Reads, earlier.Reads), Writes: subMap(c.Writes, earlier.Writes),
		AbortedWrites: c.AbortedWrites - earlier.AbortedWrites,
		Transactions:  c.Transactions - earlier.Transactions, Attempts: c.Attempts - earlier.Attempts}
}

func subMap(a, b map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range a {
		if d := v - b[k]; d != 0 {
			out[k] = d
		}
	}
	return out
}

// String renders the counts in a stable order, e.g.
// "reads 3 {rooms:1 rooms/epochs:2} writes 1 {entryAttempts:1} tx 1/1".
func (c Counts) String() string {
	return fmt.Sprintf("reads %d %s writes %d %s tx %d/%d", c.TotalReads(), render(c.Reads), c.TotalWrites(),
		render(c.Writes), c.Transactions, c.Attempts)
}

func render(m map[string]int) string {
	parts := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, fmt.Sprintf("%s:%d", k, m[k]))
	}
	return "{" + strings.Join(parts, " ") + "}"
}

// Label is the collection label of a key.
func Label(k *record.Key) string {
	p := k.CollectionPath()
	for _, prefix := range []string{"spaces/ext/", "ext/"} {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			return rest
		}
	}
	return p
}

// ErrRetry is what the first attempt of a read-write transaction returns
// when RetryFirstAttempt is set: the attempt is rolled back and run again.
var ErrRetry = errors.New("dbcount: simulated contention retry")

// DB counts what passes through it.
type DB struct {
	dal.DB
	// RetryFirstAttempt rolls back the first attempt of every read-write
	// transaction and runs it again (as a Firestore contention retry would).
	RetryFirstAttempt bool

	mu     sync.Mutex
	counts Counts
}

// New wraps db.
func New(db dal.DB) *DB {
	return &DB{DB: db, counts: Counts{Reads: map[string]int{}, Writes: map[string]int{}}}
}

// Counts returns a snapshot.
func (d *DB) Counts() Counts {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.counts
	c.Reads, c.Writes = maps.Clone(c.Reads), maps.Clone(c.Writes)
	return c
}

// Measure runs f and returns what it cost.
func (d *DB) Measure(f func()) Counts {
	before := d.Counts()
	f()
	return d.Counts().Sub(before)
}

func (d *DB) read(labels ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, l := range labels {
		d.counts.Reads[l]++
	}
}

func keyLabels(keys ...*record.Key) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = Label(k)
	}
	return out
}

func recLabels(rs []record.Record) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = Label(r.Key())
	}
	return out
}

// reader counts the reads of a session (the DB itself or a transaction).
type reader struct {
	db *DB
	s  dal.ReadSession
}

func (r reader) Get(ctx context.Context, rec record.Record) error {
	r.db.read(Label(rec.Key()))
	return r.s.Get(ctx, rec)
}

func (r reader) Exists(ctx context.Context, k *record.Key) (bool, error) {
	r.db.read(Label(k))
	return r.s.Exists(ctx, k)
}

func (r reader) GetMulti(ctx context.Context, rs []record.Record) error {
	r.db.read(recLabels(rs)...)
	return r.s.GetMulti(ctx, rs)
}

func (r reader) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	rr, err := r.s.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		r.db.read(EmptyQuery)
		return rr, err
	}
	return &countingReader{RecordsReader: rr, db: r.db}, nil
}

func (r reader) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, o ...recordset.Option) (dal.RecordsetReader, error) {
	r.db.read("(recordset query)")
	return r.s.ExecuteQueryToRecordsetReader(ctx, q, o...)
}

// countingReader bills each record a query returns, and one read for a
// query that returned none (on Close).
type countingReader struct {
	dal.RecordsReader
	db   *DB
	n    int
	done bool
}

func (c *countingReader) Next() (record.Record, error) {
	rec, err := c.RecordsReader.Next()
	if err == nil && rec != nil {
		c.n++
		c.db.read(Label(rec.Key()))
	}
	return rec, err
}

func (c *countingReader) Close() error {
	if !c.done && c.n == 0 {
		c.db.read(EmptyQuery)
	}
	c.done = true
	return c.RecordsReader.Close()
}

// Top-level (non-transactional) reads.

func (d *DB) Get(ctx context.Context, r record.Record) error { return reader{d, d.DB}.Get(ctx, r) }
func (d *DB) Exists(ctx context.Context, k *record.Key) (bool, error) {
	return reader{d, d.DB}.Exists(ctx, k)
}
func (d *DB) GetMulti(ctx context.Context, rs []record.Record) error {
	return reader{d, d.DB}.GetMulti(ctx, rs)
}
func (d *DB) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	return reader{d, d.DB}.ExecuteQueryToRecordsReader(ctx, q)
}
func (d *DB) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, o ...recordset.Option) (dal.RecordsetReader, error) {
	return reader{d, d.DB}.ExecuteQueryToRecordsetReader(ctx, q, o...)
}

// RunReadonlyTransaction counts the reads of a read-only transaction.
func (d *DB) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, o ...dal.TransactionOption) error {
	return d.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return f(ctx, roTx{ReadTransaction: tx, reader: reader{d, tx}})
	}, o...)
}

type roTx struct {
	dal.ReadTransaction
	reader
}

func (t roTx) Get(ctx context.Context, r record.Record) error { return t.reader.Get(ctx, r) }
func (t roTx) Exists(ctx context.Context, k *record.Key) (bool, error) {
	return t.reader.Exists(ctx, k)
}
func (t roTx) GetMulti(ctx context.Context, rs []record.Record) error {
	return t.reader.GetMulti(ctx, rs)
}
func (t roTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	return t.reader.ExecuteQueryToRecordsReader(ctx, q)
}
func (t roTx) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, o ...recordset.Option) (dal.RecordsetReader, error) {
	return t.reader.ExecuteQueryToRecordsetReader(ctx, q, o...)
}

// RunReadwriteTransaction counts reads of every attempt and the writes of
// the attempt that commits.
func (d *DB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, o ...dal.TransactionOption) error {
	d.mu.Lock()
	d.counts.Transactions++
	d.mu.Unlock()
	var last *rwTx
	attempt := func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		d.mu.Lock()
		d.counts.Attempts++
		d.mu.Unlock()
		if last != nil { // the previous attempt did not commit
			d.abort(last)
		}
		last = &rwTx{ReadwriteTransaction: tx, reader: reader{d, tx}}
		return f(ctx, last)
	}
	run := attempt
	if d.RetryFirstAttempt {
		first := true
		run = func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			err := attempt(ctx, tx)
			if first && err == nil {
				first = false
				return ErrRetry
			}
			return err
		}
	}
	err := d.DB.RunReadwriteTransaction(ctx, run, o...)
	if errors.Is(err, ErrRetry) {
		err = d.DB.RunReadwriteTransaction(ctx, run, o...)
	}
	if last != nil {
		if err == nil {
			d.commit(last)
		} else {
			d.abort(last)
		}
	}
	return err
}

func (d *DB) commit(t *rwTx) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, l := range t.writes {
		d.counts.Writes[l]++
	}
	t.writes = nil
}

func (d *DB) abort(t *rwTx) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.counts.AbortedWrites += len(t.writes)
	t.writes = nil
}

type rwTx struct {
	dal.ReadwriteTransaction
	reader
	writes []string
}

func (t *rwTx) wrote(keys ...*record.Key) { t.writes = append(t.writes, keyLabels(keys...)...) }

func recordKeys(rs []record.Record) []*record.Key {
	out := make([]*record.Key, len(rs))
	for i, r := range rs {
		out[i] = r.Key()
	}
	return out
}

func (t *rwTx) Get(ctx context.Context, r record.Record) error { return t.reader.Get(ctx, r) }
func (t *rwTx) Exists(ctx context.Context, k *record.Key) (bool, error) {
	return t.reader.Exists(ctx, k)
}
func (t *rwTx) GetMulti(ctx context.Context, rs []record.Record) error {
	return t.reader.GetMulti(ctx, rs)
}
func (t *rwTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	return t.reader.ExecuteQueryToRecordsReader(ctx, q)
}
func (t *rwTx) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, o ...recordset.Option) (dal.RecordsetReader, error) {
	return t.reader.ExecuteQueryToRecordsetReader(ctx, q, o...)
}
func (t *rwTx) Set(ctx context.Context, r record.Record) error {
	t.wrote(r.Key())
	return t.ReadwriteTransaction.Set(ctx, r)
}
func (t *rwTx) SetMulti(ctx context.Context, rs []record.Record) error {
	t.wrote(recordKeys(rs)...)
	return t.ReadwriteTransaction.SetMulti(ctx, rs)
}
func (t *rwTx) Insert(ctx context.Context, r record.Record, o ...dal.InsertOption) error {
	t.wrote(r.Key())
	return t.ReadwriteTransaction.Insert(ctx, r, o...)
}
func (t *rwTx) InsertMulti(ctx context.Context, rs []record.Record, o ...dal.InsertOption) error {
	t.wrote(recordKeys(rs)...)
	return t.ReadwriteTransaction.InsertMulti(ctx, rs, o...)
}
func (t *rwTx) Delete(ctx context.Context, k *record.Key) error {
	t.wrote(k)
	return t.ReadwriteTransaction.Delete(ctx, k)
}
func (t *rwTx) DeleteMulti(ctx context.Context, ks []*record.Key) error {
	t.wrote(ks...)
	return t.ReadwriteTransaction.DeleteMulti(ctx, ks)
}
func (t *rwTx) Update(ctx context.Context, k *record.Key, us []update.Update, pre ...dal.Precondition) error {
	t.wrote(k)
	return t.ReadwriteTransaction.Update(ctx, k, us, pre...)
}
func (t *rwTx) UpdateRecord(ctx context.Context, r record.Record, us []update.Update, pre ...dal.Precondition) error {
	t.wrote(r.Key())
	return t.ReadwriteTransaction.UpdateRecord(ctx, r, us, pre...)
}
func (t *rwTx) UpdateMulti(ctx context.Context, ks []*record.Key, us []update.Update, pre ...dal.Precondition) error {
	t.wrote(ks...)
	return t.ReadwriteTransaction.UpdateMulti(ctx, ks, us, pre...)
}
