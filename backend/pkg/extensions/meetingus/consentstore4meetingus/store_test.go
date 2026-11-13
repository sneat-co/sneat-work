package consentstore4meetingus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"
	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus/consenttest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newDB() dal.DB { return dalgo2memory.New(dalgo2memory.FirestoreProfile()) }

func withDB(db dal.DB) context.Context { return facade.WithSneatDB(context.Background(), db) }

// The store contract, over dalgo2memory's Firestore profile: every store
// the suite opens has a fresh database of its own.
func TestConformance(t *testing.T) {
	consenttest.Conformance(t, context.Background(), func(*testing.T) consent.Store {
		return dbStore{db: newDB(), s: New(WithConflict(dalgo2memory.IsTransactionConflict))}
	})
}

// dbStore runs the Store with its own database in the context.
type dbStore struct {
	db dal.DB
	s  *Store
}

func (d dbStore) RunTx(ctx context.Context, fn func(context.Context, consent.ReadWriter) error) error {
	return d.s.RunTx(facade.WithSneatDB(ctx, d.db), fn)
}

var key = consent.StreamKey{Space: "space1", Product: "commitius", Series: "series1", User: "u1"}

func ev(seq int, typ consent.EventType, answer consent.Answer) consent.Event {
	return consent.Event{Seq: seq, CommandID: fmt.Sprintf("c%d", seq), Purpose: consent.PurposeRecording, Type: typ, User: key.User,
		Scope: consent.Scope{Kind: consent.ScopeSeries}, Answer: answer, At: time.Date(2026, 11, 13, 9, 0, seq, 0, time.UTC),
		Cause: consent.Cause{Kind: consent.CauseUser, By: key.User}}
}

func TestPaths(t *testing.T) {
	h := HeadKey(key).String()
	if !strings.HasPrefix(h, "spaces/space1/ext/meetingus/recordingConsents/") || strings.Contains(h, "u1") {
		t.Fatal(h)
	}
	if e := EventKey(key, 7).String(); e != h+"/events/7" {
		t.Fatal(e)
	}
	other := key
	other.Series = "series2"
	if HeadKey(other).String() == h {
		t.Fatal("series must separate streams")
	}
}

func run(t *testing.T, db dal.DB, fn func(ctx context.Context, rw *ReadWriter) error) error {
	t.Helper()
	return db.RunReadwriteTransaction(withDB(db), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return fn(ctx, On(tx))
	})
}

func TestAnnexRoundTripAndHead(t *testing.T) {
	db := newDB()
	annex := Annex{WordingID: "w1", Locale: "en", Facts: `{"a":1}`, RequestID: "r1", Choice: "no_call", RecordedAs: "no_series",
		Mismatch: true, Client: &ClientRef{WordingID: "w0", Locale: "de", Version: 3, Hash: "h", Kind: "group"}}
	at := time.Date(2026, 11, 13, 9, 30, 0, 123456789, time.UTC)
	err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		return rw.AppendStored(ctx, key, 0, []consent.Event{ev(1, consent.EventWithdrawn, ""), ev(2, consent.EventWithdrawn, "")}, []Annex{annex}, at)
	})
	if err != nil {
		t.Fatal(err)
	}
	var h HeadRecord
	var stored []Stored
	err = run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		if err := rw.r.GetMulti(ctx, []record.Record{record.NewRecordWithData(HeadKey(key), &h)}); err != nil {
			return err
		}
		var err error
		stored, err = rw.LoadStored(ctx, key)
		return err
	})
	if err != nil || h.Seq != 2 || h.UserID != "u1" || h.Series != "series1" || h.Product != "commitius" || !h.UpdatedAt.Equal(at.Truncate(time.Microsecond)) {
		t.Fatal(h, err)
	}
	if len(stored) != 2 || stored[0].Annex.Client.Hash != "h" || stored[0].Annex.Facts != `{"a":1}` || stored[1].Annex != (Annex{}) {
		t.Fatalf("%+v", stored)
	}
	// the head instant defaults to the last event's
	k2 := key
	k2.User = "u2"
	e := ev(1, consent.EventWithdrawn, "")
	e.User, e.Cause.By = "u2", "u2"
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error { return rw.Append(ctx, k2, 0, []consent.Event{e}) }); err != nil {
		t.Fatal(err)
	}
	_ = run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		return rw.r.GetMulti(ctx, []record.Record{record.NewRecordWithData(HeadKey(k2), &h)})
	})
	if !h.UpdatedAt.Equal(e.At) {
		t.Fatal(h)
	}
	// more annexes than events
	err = run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		return rw.AppendStored(ctx, key, 2, []consent.Event{ev(3, consent.EventWithdrawn, "")}, []Annex{{}, {}}, at)
	})
	if !errors.Is(err, consent.ErrInvalidAppend) {
		t.Fatal(err)
	}
}

func put(t *testing.T, db dal.DB, k *record.Key, data any) {
	t.Helper()
	err := db.RunReadwriteTransaction(withDB(db), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(k, data))
	})
	if err != nil {
		t.Fatal(err)
	}
}

func loadErr(t *testing.T, db dal.DB, k consent.StreamKey) error {
	t.Helper()
	return run(t, db, func(ctx context.Context, rw *ReadWriter) error { _, err := rw.Load(ctx, k); return err })
}

// Fail closed on anything stored that does not belong to its stream.
func TestCorruptStreams(t *testing.T) {
	db := newDB()
	put(t, db, HeadKey(key), &HeadRecord{Product: "commitius", Series: "series1", UserID: "someone-else", Seq: 1})
	if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
		t.Fatal("foreign head", err)
	}
	for _, h := range []HeadRecord{
		{Product: "other", Series: "series1", UserID: "u1", Seq: 1},
		{Product: "commitius", Series: "other", UserID: "u1", Seq: 1},
		{Product: "commitius", Series: "series1", UserID: "u1", Seq: -1},
		{Product: "commitius", Series: "series1", UserID: "u1", Seq: HardMaxEvents + 1},
	} {
		put(t, db, HeadKey(key), &h)
		if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
			t.Fatal(h, err)
		}
	}
	// a head naming an event that is not there
	put(t, db, HeadKey(key), &HeadRecord{Product: "commitius", Series: "series1", UserID: "u1", Seq: 2})
	r1 := toRecord(ev(1, consent.EventWithdrawn, ""), Annex{})
	put(t, db, EventKey(key, 1), &r1)
	if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
		t.Fatal("missing event", err)
	}
	// an event of another user or with another seq
	bad := r1
	bad.UserID = "u9"
	put(t, db, EventKey(key, 2), &bad)
	if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
		t.Fatal("foreign event", err)
	}
	bad = r1
	put(t, db, EventKey(key, 2), &bad)
	if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
		t.Fatal("seq mismatch", err)
	}
	r2 := toRecord(ev(2, consent.EventWithdrawn, ""), Annex{})
	put(t, db, EventKey(key, 2), &r2)
	if err := loadErr(t, db, key); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidKeys(t *testing.T) {
	db := newDB()
	for _, k := range []consent.StreamKey{
		{Product: "commitius", Series: "s", User: "u"},
		{Space: "a/b", Product: "commitius", Series: "s", User: "u"},
		{Space: "s", Product: "Bad", Series: "s", User: "u"},
		{Space: "s", Product: "commitius", Series: "", User: "u"},
		{Space: "s", Product: "commitius", Series: "s", User: "u/x"},
	} {
		if err := loadErr(t, db, k); !errors.Is(err, ErrInvalidKey) {
			t.Fatal(k, err)
		}
	}
}

func TestStreamBounds(t *testing.T) {
	db := newDB()
	put(t, db, HeadKey(key), &HeadRecord{Product: "commitius", Series: "series1", UserID: "u1", Seq: MaxEvents})
	appendOne := func(seq int, e consent.Event) error {
		return run(t, db, func(ctx context.Context, rw *ReadWriter) error {
			if _, err := rw.Head(ctx, key); err != nil {
				return err
			}
			return rw.Append(ctx, key, seq-1, []consent.Event{e})
		})
	}
	ask := ev(MaxEvents+1, consent.EventAsked, "")
	if err := appendOne(MaxEvents+1, ask); !errors.Is(err, ErrStreamFull) {
		t.Fatal("non-blocking past MaxEvents", err)
	}
	if err := appendOne(MaxEvents+1, ev(MaxEvents+1, consent.EventAnswered, consent.AnswerNo)); err != nil {
		t.Fatal("a refusal past MaxEvents", err)
	}
	if err := appendOne(MaxEvents+2, ev(MaxEvents+2, consent.EventAnswered, consent.AnswerYes)); !errors.Is(err, ErrStreamFull) {
		t.Fatal("a yes past MaxEvents", err)
	}
	put(t, db, HeadKey(key), &HeadRecord{Product: "commitius", Series: "series1", UserID: "u1", Seq: HardMaxEvents})
	if err := appendOne(HardMaxEvents+1, ev(HardMaxEvents+1, consent.EventWithdrawn, "")); !errors.Is(err, ErrStreamFull) {
		t.Fatal("a withdrawal past HardMaxEvents", err)
	}
}

// In the caller's transaction: the caller's own reads may come first; a
// read after the caller's write is refused by the database itself.
func TestOnCallersTransaction(t *testing.T) {
	db := newDB()
	other := record.NewKeyWithID("membership", "m1")
	err := db.RunReadwriteTransaction(withDB(db), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.GetMulti(ctx, []record.Record{record.NewRecordWithData(other, &map[string]any{})}); err != nil {
			return err
		}
		rw := On(tx)
		if _, err := rw.Head(ctx, key); err != nil {
			return err
		}
		if err := rw.Append(ctx, key, 0, []consent.Event{ev(1, consent.EventWithdrawn, "")}); err != nil {
			return err
		}
		return tx.Set(ctx, record.NewRecordWithData(other, &map[string]any{"ended": true}))
	})
	if err != nil {
		t.Fatal(err)
	}
	err = db.RunReadwriteTransaction(withDB(db), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, record.NewRecordWithData(other, &map[string]any{"ended": false})); err != nil {
			return err
		}
		_, err := On(tx).Head(ctx, key)
		return err
	})
	if !errors.Is(err, dalgo2memory.ErrReadAfterWriteInTransaction) {
		t.Fatal("a read after the caller's write must fail", err)
	}
}

type failTx struct {
	dal.ReadwriteTransaction
	getErr, setErr error
	getCalls       int
	failGetAt      int
}

func (f *failTx) GetMulti(ctx context.Context, recs []record.Record) error {
	f.getCalls++
	if f.getErr != nil && f.getCalls >= f.failGetAt {
		return f.getErr
	}
	return f.ReadwriteTransaction.GetMulti(ctx, recs)
}

func (f *failTx) SetMulti(ctx context.Context, recs []record.Record) error {
	if f.setErr != nil {
		return f.setErr
	}
	return f.ReadwriteTransaction.SetMulti(ctx, recs)
}

func TestDatabaseErrors(t *testing.T) {
	db := newDB()
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		return rw.Append(ctx, key, 0, []consent.Event{ev(1, consent.EventWithdrawn, "")})
	}); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	for name, tc := range map[string]struct {
		ftx *failTx
		op  func(ctx context.Context, rw *ReadWriter) error
	}{
		"head read": {&failTx{getErr: boom, failGetAt: 1}, func(ctx context.Context, rw *ReadWriter) error { _, err := rw.Head(ctx, key); return err }},
		"load head": {&failTx{getErr: boom, failGetAt: 1}, func(ctx context.Context, rw *ReadWriter) error { _, err := rw.Load(ctx, key); return err }},
		"events":    {&failTx{getErr: boom, failGetAt: 2}, func(ctx context.Context, rw *ReadWriter) error { _, err := rw.Load(ctx, key); return err }},
		"append head": {&failTx{getErr: boom, failGetAt: 1}, func(ctx context.Context, rw *ReadWriter) error {
			return rw.Append(ctx, key, 1, []consent.Event{ev(2, consent.EventWithdrawn, "")})
		}},
		"write": {&failTx{setErr: boom}, func(ctx context.Context, rw *ReadWriter) error {
			return rw.Append(ctx, key, 1, []consent.Event{ev(2, consent.EventWithdrawn, "")})
		}},
	} {
		err := db.RunReadwriteTransaction(withDB(db), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			tc.ftx.ReadwriteTransaction = tx
			return tc.op(ctx, On(tc.ftx))
		})
		if !errors.Is(err, boom) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRunTxErrors(t *testing.T) {
	s := New()
	cancelled, cancel := context.WithCancel(withDB(newDB()))
	cancel()
	nop := func(context.Context, consent.ReadWriter) error { return nil }
	if err := s.RunTx(cancelled, nop); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	noDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, errors.New("no database") })
	if err := s.RunTx(noDB, nop); err == nil {
		t.Fatal("no database: an error")
	}
	ctx := withDB(newDB())
	for _, tc := range []struct {
		err      error
		conflict bool
	}{
		{status.Error(codes.Aborted, "contention"), true},
		{fmt.Errorf("wrapped: %w", status.Error(codes.Unavailable, "down")), true},
		{status.Error(codes.PermissionDenied, "no"), false},
		{consent.ErrSequenceGap, false},
		{consent.ErrSequenceConflict, true},
	} {
		err := s.RunTx(ctx, func(context.Context, consent.ReadWriter) error { return tc.err })
		if errors.Is(err, consent.ErrSequenceConflict) != tc.conflict || !errors.Is(err, tc.err) {
			t.Errorf("%v: %v", tc.err, err)
		}
	}
	// without the in-memory classifier, the in-memory database's own
	// contention error is passed through as is
	if err := s.RunTx(ctx, func(context.Context, consent.ReadWriter) error { return dalgo2memory.ErrTransactionConflict }); errors.Is(err, consent.ErrSequenceConflict) {
		t.Fatal(err)
	}
	if !New(WithConflict(dalgo2memory.IsTransactionConflict)).conflict(dalgo2memory.ErrTransactionConflict) {
		t.Fatal("classifier not added")
	}
}

func TestOnRead(t *testing.T) {
	db := newDB()
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		return rw.Append(ctx, key, 0, []consent.Event{ev(1, consent.EventWithdrawn, "")})
	}); err != nil {
		t.Fatal(err)
	}
	err := db.RunReadonlyTransaction(withDB(db), func(ctx context.Context, tx dal.ReadTransaction) error {
		rw := OnRead(tx)
		evs, err := rw.Load(ctx, key)
		if err != nil || len(evs) != 1 {
			t.Fatal(evs, err)
		}
		return rw.Append(ctx, key, 1, []consent.Event{ev(2, consent.EventWithdrawn, "")})
	})
	if !errors.Is(err, consent.ErrInvalidAppend) {
		t.Fatal(err)
	}
}
