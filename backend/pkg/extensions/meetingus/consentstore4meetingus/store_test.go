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

// fill appends n series withdrawals (from seq from+1) through the store.
func fill(t *testing.T, db dal.DB, k consent.StreamKey, from, n int) {
	t.Helper()
	for done := 0; done < n; {
		batch := min(400, n-done)
		evs := make([]consent.Event, batch)
		for i := range evs {
			evs[i] = ev(from+done+i+1, consent.EventWithdrawn, "")
			evs[i].User, evs[i].Cause.By = k.User, k.User
		}
		if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error { return rw.Append(ctx, k, from+done, evs) }); err != nil {
			t.Fatal(err)
		}
		done += batch
	}
}

func readHead(t *testing.T, db dal.DB, k consent.StreamKey) HeadRecord {
	t.Helper()
	var h HeadRecord
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		return rw.r.GetMulti(ctx, []record.Record{record.NewRecordWithData(HeadKey(k), &h)})
	}); err != nil {
		t.Fatal(err)
	}
	return h
}

// Fail closed on anything stored that does not belong to its stream.
func TestCorruptStreams(t *testing.T) {
	db := newDB()
	fill(t, db, key, 0, 2)
	good := readHead(t, db, key)
	if err := loadErr(t, db, key); err != nil || good.V != SummaryVersion || good.Last == nil || good.Last.Seq != 2 || len(good.Decisive) != 1 {
		t.Fatal(good, err)
	}
	for name, mod := range map[string]func(h *HeadRecord){
		"foreign user":       func(h *HeadRecord) { h.UserID = "someone-else" },
		"product":            func(h *HeadRecord) { h.Product = "other" },
		"series":             func(h *HeadRecord) { h.Series = "other" },
		"negative":           func(h *HeadRecord) { h.Seq = -1 },
		"too long":           func(h *HeadRecord) { h.Seq = HardMaxEvents + 1 },
		"format":             func(h *HeadRecord) { h.V = 0 },
		"no last":            func(h *HeadRecord) { h.Last = nil },
		"last of another":    func(h *HeadRecord) { l := *h.Last; l.Seq = 1; h.Last = &l },
		"last user":          func(h *HeadRecord) { l := *h.Last; l.UserID = "u9"; h.Last = &l },
		"decisive user":      func(h *HeadRecord) { d := h.Decisive[0]; d.UserID = "u9"; h.Decisive = []EventRecord{d} },
		"decisive seq":       func(h *HeadRecord) { d := h.Decisive[0]; d.Seq = 7; h.Decisive = []EventRecord{d} },
		"summary dropped":    func(h *HeadRecord) { h.Decisive = nil },
		"summary changed":    func(h *HeadRecord) { d := h.Decisive[0]; d.ScopeKind = "call"; h.Decisive = []EventRecord{d} },
		"validity flipped":   func(h *HeadRecord) { h.Invalid = !h.Invalid },
		"last event changed": func(h *HeadRecord) { l := *h.Last; l.CommandID = "other"; h.Last = &l },
	} {
		h := good
		mod(&h)
		put(t, db, HeadKey(key), &h)
		if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
			t.Fatal(name, err)
		}
	}
	// a head naming an event that is not there
	h := good
	h.Seq, h.Last = 3, &EventRecord{Seq: 3, UserID: "u1"}
	put(t, db, HeadKey(key), &h)
	if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
		t.Fatal("missing event", err)
	}
	// an event of another user or with another seq
	r1 := toRecord(ev(1, consent.EventWithdrawn, ""), Annex{})
	bad := r1
	bad.UserID = "u9"
	put(t, db, EventKey(key, 3), &bad)
	if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
		t.Fatal("foreign event", err)
	}
	put(t, db, EventKey(key, 3), &r1)
	if err := loadErr(t, db, key); !errors.Is(err, ErrCorruptStream) {
		t.Fatal("seq mismatch", err)
	}
	put(t, db, HeadKey(key), &good)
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
	fill(t, db, key, 0, MaxEvents)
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
	fill(t, db, key, MaxEvents+1, HardMaxEvents-MaxEvents-1)
	if err := appendOne(HardMaxEvents+1, ev(HardMaxEvents+1, consent.EventWithdrawn, "")); !errors.Is(err, ErrStreamFull) {
		t.Fatal("a withdrawal past HardMaxEvents", err)
	}
	if (Summary{Seq: YesCap}).Closed() || !(Summary{Seq: YesCap + 1}).Closed() || !(Summary{Invalid: true}).Closed() {
		t.Fatal("closed past YesCap or invalid")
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
		"append load": {&failTx{getErr: boom, failGetAt: 3}, func(ctx context.Context, rw *ReadWriter) error {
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

// applied builds a valid stream of key's user from commands.
func applied(t *testing.T, cmds ...consent.Command) []consent.Event {
	t.Helper()
	var evs []consent.Event
	for _, cmd := range cmds {
		out, err := consent.Apply(evs, cmd)
		if err != nil {
			t.Fatal(cmd.ID, err)
		}
		evs = append(evs, out...)
	}
	return evs
}

// The summaries a reader decides from: the head's series half and one call
// document per occurrence, two documents per stream whatever its length.
func TestDecisiveReads(t *testing.T) {
	db := newDB()
	u := key.User
	at := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	start := at.Add(48 * time.Hour)
	d := consent.Disclosure{Version: 1, Hash: "h", Kind: consent.KindGroup}
	user := consent.Cause{Kind: consent.CauseUser, By: u}
	evs := applied(t,
		consent.Command{ID: "a1", Type: consent.CmdAsk, User: u, Scope: consent.Scope{Kind: consent.ScopeSeries, Occurrence: "m1"}, Disclosure: d,
			OccurrenceStart: start, At: at, Cause: consent.Cause{Kind: consent.CauseSystem}},
		consent.Command{ID: "y1", Type: consent.CmdAnswer, User: u, Answer: consent.AnswerYes, Scope: consent.Scope{Kind: consent.ScopeSeries},
			Disclosure: d, At: at, Cause: user},
		consent.Command{ID: "n1", Type: consent.CmdAnswer, User: u, Answer: consent.AnswerNo, Scope: consent.Scope{Kind: consent.ScopeCall, Occurrence: "m2"},
			At: at, Cause: user},
		consent.Command{ID: "w1", Type: consent.CmdWithdraw, User: u, Scope: consent.Scope{Kind: consent.ScopeCall, Occurrence: "m2"}, At: at, Cause: user})
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error { return rw.Append(ctx, key, 0, evs[:2]) }); err != nil {
		t.Fatal(err)
	}
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		if _, err := rw.Head(ctx, key); err != nil { // an Append after a Head alone loads the stream itself
			return err
		}
		return rw.Append(ctx, key, 2, evs[2:])
	}); err != nil {
		t.Fatal(err)
	}
	other := key
	other.User = "nobody"
	var sums map[consent.UserID]Summary
	err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		var err error
		sums, err = rw.Decisive(ctx, key, []consent.UserID{u, "nobody"}, "m2")
		return err
	})
	s := sums[u]
	if err != nil || s.Seq != 4 || s.Invalid || s.Closed() || s.Last == nil || s.Last.CommandID != "w1" || len(s.Series) != 1 || len(s.Call) != 1 ||
		s.Call[0].CommandID != "w1" || sums["nobody"].Seq != 0 || len(sums["nobody"].Events()) != 0 {
		t.Fatalf("%+v %v", sums, err)
	}
	occ := func(id consent.OccurrenceID) consent.Occurrence { return consent.Occurrence{ID: id, Start: start} }
	for _, o := range []consent.OccurrenceID{"m1", "m2"} {
		var got []consent.Event
		_ = run(t, db, func(ctx context.Context, rw *ReadWriter) error {
			m, err := rw.Decisive(ctx, key, []consent.UserID{u}, o)
			got = m[u].Events()
			return err
		})
		if a, b := consent.EffectiveFor(got, u, occ(o), d, at), consent.EffectiveFor(evs, u, occ(o), d, at); a != (consent.Decision{Consented: b.Consented, Reason: b.Reason, Seq: a.Seq}) {
			t.Fatal(o, a, b)
		}
	}
	// a corrupt call summary fails closed
	for name, cr := range map[string]CallRecord{
		"foreign":    {Product: "commitius", Series: "series1", UserID: "u9", Occurrence: "m2"},
		"occurrence": {Product: "commitius", Series: "series1", UserID: "u1", Occurrence: "m3"},
		"seq":        {Product: "commitius", Series: "series1", UserID: "u1", Occurrence: "m2", Decisive: []EventRecord{{Seq: 9, UserID: "u1"}}},
	} {
		put(t, db, CallKey(key, "m2"), &cr)
		err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
			_, err := rw.Decisive(ctx, key, []consent.UserID{u}, "m2")
			return err
		})
		if !errors.Is(err, ErrCorruptStream) {
			t.Fatal(name, err)
		}
	}
	put(t, db, HeadKey(key), &HeadRecord{Product: "commitius", Series: "series1", UserID: "u1", Seq: 1})
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		_, err := rw.Decisive(ctx, key, []consent.UserID{u}, "m1")
		return err
	}); !errors.Is(err, ErrCorruptStream) {
		t.Fatal(err)
	}
	// reads before writes; valid keys; database errors
	err = run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		rw.written[other] = true
		_, err := rw.Decisive(ctx, key, []consent.UserID{u}, "m1")
		return err
	})
	if !errors.Is(err, consent.ErrReadAfterWrite) {
		t.Fatal(err)
	}
	bad := key
	bad.Space = "a/b"
	if err := run(t, db, func(ctx context.Context, rw *ReadWriter) error {
		_, err := rw.Decisive(ctx, bad, []consent.UserID{u}, "m1")
		return err
	}); !errors.Is(err, ErrInvalidKey) {
		t.Fatal(err)
	}
	f := &failTx{getErr: errors.New("down")}
	if _, err := OnRead(f).Decisive(context.Background(), key, []consent.UserID{u}, "m1"); err == nil {
		t.Fatal("a failed read")
	}
}
