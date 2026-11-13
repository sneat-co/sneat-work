package roomconsent4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/daily4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// ---- log capture -----------------------------------------------------------

type logSink struct {
	mu      sync.Mutex
	entries []string
}

func (l *logSink) Log(_ context.Context, e logus.LogEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, fmt.Sprintf(e.MessageFormat, e.MessageArgs...))
	return nil
}

var logs = &logSink{}

func TestMain(m *testing.M) {
	logus.AddLogEntryHandler(logs)
	os.Exit(m.Run())
}

// ---- recorder transaction harness -----------------------------------------
//
// The same recorder as room4meetingus/harness_test.go: every read-write
// transaction FAILS (and records a violation) on a read after a write and on
// two writes in one transaction whose field paths are equal or one is a
// prefix of the other (a whole-document Set is the empty path, a prefix of
// every path). It records every committed document as JSON, so tests can scan
// storage for secrets and display names.

var errHarness = errors.New("harness violation")

type recDB struct {
	dal.DB
	mu         sync.Mutex
	violations []string
	written    []string
	rwTx       int
	fault      func(op, key string) error // "read" | "write"; consulted before the operation runs
}

func newRecDB() *recDB { return &recDB{DB: dalgo2memory.New(dalgo2memory.FirestoreProfile())} }

func (d *recDB) check(op string, keys ...*record.Key) error {
	d.mu.Lock()
	f := d.fault
	d.mu.Unlock()
	if f == nil {
		return nil
	}
	for _, k := range keys {
		if err := f(op, k.String()); err != nil {
			return err
		}
	}
	return nil
}

func (d *recDB) setFault(f func(op, key string) error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fault = f
}

func (d *recDB) violate(s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.violations = append(d.violations, s)
}

func (d *recDB) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, o ...dal.TransactionOption) error {
	return d.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return f(ctx, roTx{ReadTransaction: tx, db: d})
	}, o...)
}

func (d *recDB) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if err := d.check("read", record.NewKeyWithID("query", "x")); err != nil {
		return nil, err
	}
	return d.DB.ExecuteQueryToRecordsReader(ctx, q)
}

type roTx struct {
	dal.ReadTransaction
	db *recDB
}

func (t roTx) GetMulti(ctx context.Context, rs []record.Record) error {
	if err := t.db.check("read", recKeys(rs)...); err != nil {
		return err
	}
	return t.ReadTransaction.GetMulti(ctx, rs)
}

func (t roTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if err := t.db.check("read", record.NewKeyWithID("query", "x")); err != nil {
		return nil, err
	}
	return t.ReadTransaction.ExecuteQueryToRecordsReader(ctx, q)
}

func (d *recDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, o ...dal.TransactionOption) error {
	d.mu.Lock()
	d.rwTx++
	d.mu.Unlock()
	var last *recTx
	err := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		last = &recTx{ReadwriteTransaction: tx, db: d, paths: map[string][]string{}}
		return f(ctx, last)
	}, o...)
	if err == nil && last != nil {
		d.mu.Lock()
		d.written = append(d.written, last.buf...)
		d.mu.Unlock()
	}
	return err
}

type recTx struct {
	dal.ReadwriteTransaction
	db    *recDB
	wrote bool
	paths map[string][]string
	buf   []string
}

func (t *recTx) read(keys ...*record.Key) error {
	if t.wrote {
		t.db.violate(fmt.Sprintf("read after write: %v", keys))
		return errHarness
	}
	return t.db.check("read", keys...)
}

func conflicts(a, b string) bool {
	return a == "" || b == "" || a == b || strings.HasPrefix(a, b+".") || strings.HasPrefix(b, a+".")
}

func (t *recTx) write(key *record.Key, data any, fields ...string) error {
	if err := t.db.check("write", key); err != nil {
		return err
	}
	t.wrote = true
	doc := key.String()
	if len(fields) == 0 {
		fields = []string{""}
	}
	for _, f := range fields {
		for _, prev := range t.paths[doc] {
			if conflicts(prev, f) {
				t.db.violate(fmt.Sprintf("field path conflict in %s: %q vs %q", doc, prev, f))
				return errHarness
			}
		}
		t.paths[doc] = append(t.paths[doc], f)
	}
	if data != nil {
		b, _ := json.Marshal(data)
		t.buf = append(t.buf, doc+" "+string(b))
	}
	return nil
}

func recKeys(recs []record.Record) []*record.Key {
	keys := make([]*record.Key, len(recs))
	for i, r := range recs {
		keys[i] = r.Key()
	}
	return keys
}

func (t *recTx) Get(ctx context.Context, r record.Record) error {
	if err := t.read(r.Key()); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Get(ctx, r)
}
func (t *recTx) GetMulti(ctx context.Context, rs []record.Record) error {
	if err := t.read(recKeys(rs)...); err != nil {
		return err
	}
	return t.ReadwriteTransaction.GetMulti(ctx, rs)
}
func (t *recTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if err := t.read(); err != nil {
		return nil, err
	}
	return t.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, q)
}
func (t *recTx) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, o ...recordset.Option) (dal.RecordsetReader, error) {
	if err := t.read(); err != nil {
		return nil, err
	}
	return t.ReadwriteTransaction.ExecuteQueryToRecordsetReader(ctx, q, o...)
}
func (t *recTx) Set(ctx context.Context, r record.Record) error {
	if err := t.write(r.Key(), r.Data()); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Set(ctx, r)
}
func (t *recTx) SetMulti(ctx context.Context, rs []record.Record) error {
	for _, r := range rs {
		if err := t.write(r.Key(), r.Data()); err != nil {
			return err
		}
	}
	return t.ReadwriteTransaction.SetMulti(ctx, rs)
}
func (t *recTx) Update(ctx context.Context, k *record.Key, us []update.Update, pre ...dal.Precondition) error {
	paths := make([]string, len(us))
	for i, u := range us {
		paths[i] = strings.Join(u.FieldPath(), ".")
	}
	if err := t.write(k, nil, paths...); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Update(ctx, k, us, pre...)
}
func (t *recTx) Delete(ctx context.Context, k *record.Key) error {
	if err := t.write(k, nil); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Delete(ctx, k)
}

// ---- environment -----------------------------------------------------------

type limiter struct {
	mu     sync.Mutex
	refuse map[room4meetingus.Op]bool
	calls  map[room4meetingus.Op]int
}

func (l *limiter) AllowUser(_ context.Context, op room4meetingus.Op, _ string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls[op]++
	if l.refuse[op] {
		return false, 7 * time.Second
	}
	return true, 0
}
func (*limiter) AllowRoom(context.Context, room4meetingus.Op, room4meetingus.Location) (bool, time.Duration) {
	return true, 0
}

func (l *limiter) set(op room4meetingus.Op, refuse bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refuse[op] = refuse
}

func (l *limiter) count(op room4meetingus.Op) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls[op]
}

const (
	product   = coretypes.ExtID("commitius")
	noConsent = coretypes.ExtID("other")
	space     = coretypes.SpaceID("space1")
	meetingID = "sess1"
	series    = "series1"
	wordingV1 = "cm-recording-consent-v1-draft"
)

var (
	tStart = time.Unix(1800003600, 0).UTC()
	loc    = room4meetingus.Location{Product: product, SpaceID: space, MeetingID: meetingID}
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (k *clock) Now() time.Time { k.mu.Lock(); defer k.mu.Unlock(); return k.t }
func (k *clock) Add(d time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.t = k.t.Add(d)
}

type meetingFactory struct{ ext coretypes.ExtID }

func (f meetingFactory) ExtensionID() coretypes.ExtID               { return f.ext }
func (meetingFactory) NewRecordData() dbo4meetingus.MeetingInstance { return &dbo4meetingus.Meeting{} }

type recovery struct{}

func (recovery) RecoverIntent(context.Context, room4meetingus.IntentFailure) error { return nil }

func facts() map[string]any {
	return map[string]any{"company": "Petamatic Limited", "moderators": "CommittedMe moderators", "privacyEmail": "privacy@example.com",
		"groupName": "Morning group", "approver": "mentor", "missedMembersCanWatch": true, "oneToOne": false}
}

func baseDisclosure() c.ConsentDisclosure {
	return c.ConsentDisclosure{WordingID: wordingV1, Locales: []string{"en", "de", "ru"}, Version: 1, Kind: c.SessionGroup, Facts: facts()}
}

func baseSchedule() c.Schedule {
	return c.Schedule{MeetingID: meetingID, OccurrenceRevision: "rev1", OpensAt: tStart.Add(-5 * time.Minute), StartsAt: tStart,
		EndsAt: tStart.Add(20 * time.Minute), ExtensionMinutes: 10, Kind: c.SessionGroup, SeriesID: series}
}

type env struct {
	t     *testing.T
	ctx   context.Context
	clk   *clock
	db    *recDB
	auth  *roomtest.Authority
	sched *roomtest.Schedule
	disc  *roomtest.Disclosure
	rec   *roomtest.Recording
	lim   *limiter
	room  *room4meetingus.Service
	cs    *Service
	reqN  int
}

func newEnv(t *testing.T, mods ...func(*room4meetingus.ProductBinding)) *env {
	t.Helper()
	e := &env{t: t, clk: &clock{t: tStart.Add(-10 * time.Minute)}, db: newRecDB(),
		lim: &limiter{refuse: map[room4meetingus.Op]bool{}, calls: map[room4meetingus.Op]int{}}}
	fake := dailyfake.New(e.clk.Now)
	client, err := daily4meetingus.New(daily4meetingus.Config{Mode: p.ModeTest, RoomHost: "fake.daily.test",
		APIKey: p.NewSecret(fake.APIKey()), HTTPClient: fake.Client(), Now: e.clk.Now, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	e.auth = roomtest.NewAuthority(c.EntryDecision{})
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		if strings.HasPrefix(q.UserID, "stranger") {
			return c.EntryDecision{Reason: c.ReasonNotFound}, nil
		}
		kind := c.KindMember
		if strings.HasPrefix(q.UserID, "mentor") {
			kind = c.KindMentor
		}
		return c.EntryDecision{Allowed: true, DecisionID: "dec-" + q.UserID, ValidUntil: q.At.Add(10 * time.Minute), SpaceID: space,
			ContactID: "c-" + q.UserID, Kind: kind, MaxDevices: 2}, nil
	})
	e.sched = roomtest.NewSchedule(baseSchedule())
	e.disc = roomtest.NewDisclosure(baseDisclosure())
	e.rec = roomtest.NewRecording(false)
	e.ctx = facade.WithSneatDB(context.Background(), e.db)
	b := room4meetingus.ProductBinding{Product: product, Authority: e.auth, Schedule: e.sched,
		Meetings: meetingFactory{ext: product}, Disclosure: e.disc, Recording: e.rec}
	for _, m := range mods {
		m(&b)
	}
	e.room, err = room4meetingus.New(room4meetingus.WithClock(e.clk.Now), room4meetingus.WithTransport("acct1", p.ModeTest, client),
		room4meetingus.WithAliasKey(p.NewSecret("0123456789abcdef0123456789abcdef")), room4meetingus.WithIntentRecovery(recovery{}),
		room4meetingus.WithProduct(b),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: noConsent, Authority: e.auth, Schedule: e.sched,
			Meetings: meetingFactory{ext: noConsent}}),
		room4meetingus.WithRateLimiter(e.lim))
	if err != nil {
		t.Fatal(err)
	}
	if e.cs, err = New(e.room); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.db.mu.Lock()
		defer e.db.mu.Unlock()
		if len(e.db.violations) > 0 {
			t.Errorf("transaction harness violations: %v", e.db.violations)
		}
	})
	return e
}

func (e *env) put(key *record.Key, data any) {
	e.t.Helper()
	if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, data))
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) get(key *record.Key, data any) bool {
	e.t.Helper()
	rec := record.NewRecordWithData(key, data)
	if err := e.db.GetMulti(context.Background(), []record.Record{rec}); err != nil {
		e.t.Fatal(err)
	}
	return rec.Exists()
}

// gateWith is a gate where every user has a participant entry, a live
// credential and a live connection.
func gateWith(users ...string) room4meetingus.GateRecord {
	g := room4meetingus.GateRecord{Epoch: 1, Product: string(product), SpaceID: string(space), MeetingID: meetingID, StartsAt: tStart,
		Participants: []room4meetingus.ParticipantEntry{}, Credentials: []room4meetingus.CredentialEntry{}, Connections: []room4meetingus.ConnectionEntry{},
		OpenAdmissions: []room4meetingus.OpenAdmissionEntry{}}
	for i, u := range users {
		alias := "alias-" + u
		g.Participants = append(g.Participants, room4meetingus.ParticipantEntry{UserID: u, Alias: alias, ContactID: "c-" + u, Kind: "member"})
		g.Credentials = append(g.Credentials, room4meetingus.CredentialEntry{AdmissionID: "adm-" + u, UserID: u, Alias: alias, Slot: 1})
		g.Connections = append(g.Connections, room4meetingus.ConnectionEntry{SessionID: fmt.Sprintf("sid-%d", i), Alias: alias, Slot: 1, JoinedAt: tStart})
	}
	return g
}

// inRoom writes the room and its epoch 1 gate.
func (e *env) inRoom(g room4meetingus.GateRecord) {
	e.t.Helper()
	e.put(room4meetingus.RoomKey(loc), &room4meetingus.RoomRecord{Product: string(product), SpaceID: string(space), MeetingID: meetingID, CurrentEpoch: 1})
	e.put(room4meetingus.EpochKey(loc, 1), &g)
}

func (e *env) view(uid string, locale ...string) View {
	e.t.Helper()
	req := Request{UserID: uid, Location: loc}
	if len(locale) > 0 {
		req.Locale = locale[0]
	}
	v, err := e.cs.Consent(e.ctx, req)
	if err != nil {
		e.t.Fatalf("consent of %s: %v", uid, err)
	}
	return v
}

func (e *env) ask(uid string, scope Scope) AskResult {
	e.t.Helper()
	e.reqN++
	res, err := e.cs.Ask(e.ctx, AskRequest{UserID: uid, Location: loc, RequestID: fmt.Sprintf("ask-request-%06d", e.reqN), Scope: scope})
	if err != nil {
		e.t.Fatalf("ask by %s: %v", uid, err)
	}
	return res
}

// answerReq is uid's answer to their current view.
func (e *env) answerReq(uid string, choice Choice) AnswerRequest {
	e.t.Helper()
	v := e.view(uid)
	req := AnswerRequest{UserID: uid, Location: loc, Choice: choice, BasedOnSeq: v.BasedOnSeq}
	d := v.Disclosure
	if v.Request != nil {
		req.RequestID = v.Request.RequestID
		if v.Request.Disclosure != nil {
			d = v.Request.Disclosure // the prompt shown is the request's
		}
	}
	if d != nil {
		req.WordingID, req.Locale, req.Version, req.Hash, req.Kind = d.WordingID, d.Locale, d.Version, d.Hash, d.Kind
	}
	if o := v.Occurrence; o != nil {
		req.OccurrenceID, req.OccurrenceRevision, req.OccurrenceStart = o.ID, o.Revision, o.Start
	}
	return req
}

func (e *env) answer(req AnswerRequest) AnswerResult {
	e.t.Helper()
	res, err := e.cs.Answer(e.ctx, req)
	if err != nil {
		e.t.Fatalf("answer %+v: %v", req, err)
	}
	return res
}

func (e *env) answered(uid string, choice Choice) AnswerResult {
	e.t.Helper()
	res := e.answer(e.answerReq(uid, choice))
	if res.Outcome != OutcomeRecorded {
		e.t.Fatalf("%s by %s: %+v", choice, uid, res)
	}
	return res
}

func (e *env) stream(uid string) []consentstore4meetingus.Stored {
	e.t.Helper()
	var out []consentstore4meetingus.Stored
	if err := e.db.DB.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		out, err = consentstore4meetingus.OnRead(tx).LoadStored(ctx, streamKey(loc, series, uid))
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) writes() (int, string) {
	e.db.mu.Lock()
	defer e.db.mu.Unlock()
	return e.db.rwTx, strings.Join(e.db.written, "\n")
}

func (e *env) mayRecord() (bool, int, bool, error) {
	var ok, unsafe bool
	var n int
	err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		ok, n, unsafe, err = e.cs.MayRecordNow(ctx, tx, loc, 1)
		return err
	})
	return ok, n, unsafe, err
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var _ = consent.ErrBlockingNotPersisted
var _ = errors.New

// invalidStream stores a stream the store can load but the domain refuses
// (its summary marks it invalid): every Apply fails, nobody on it consents.
func (e *env) invalidStream(uid string) {
	e.t.Helper()
	bad := consent.Event{Seq: 1, Purpose: consent.PurposeRecording, Type: consent.EventWithdrawn, User: consent.UserID(uid),
		Scope: consent.Scope{Kind: consent.ScopeSeries}, At: tStart}
	if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return consentstore4meetingus.On(tx).AppendStored(ctx, streamKey(loc, series, uid), 0, []consent.Event{bad}, nil, tStart)
	}); err != nil {
		e.t.Fatal(err)
	}
}
