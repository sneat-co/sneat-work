package roomagenda4meetingus

import (
	"context"
	"encoding/base64"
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

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/daily4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/feed4meetingus"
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

type allowAll struct{}

func (allowAll) AllowUser(context.Context, room4meetingus.Op, string) (bool, time.Duration) {
	return true, 0
}
func (allowAll) AllowRoom(context.Context, room4meetingus.Op, room4meetingus.Location) (bool, time.Duration) {
	return true, 0
}

const (
	product   = coretypes.ExtID("commitius")
	noAgenda  = coretypes.ExtID("other")
	space     = coretypes.SpaceID("space1")
	meetingID = "sess1"
	aliasKey  = "0123456789abcdef0123456789abcdef"
	account   = "acct1"
)

var (
	tStart  = time.Unix(1800003600, 0).UTC()
	loc     = room4meetingus.Location{Product: product, SpaceID: space, MeetingID: meetingID}
	hookKey = []byte("feed-hook-key-0123456789abcdef01")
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

func (f meetingFactory) ExtensionID() coretypes.ExtID {
	if f.ext == "" {
		return product
	}
	return f.ext
}
func (meetingFactory) NewRecordData() dbo4meetingus.MeetingInstance { return &dbo4meetingus.Meeting{} }

type recovery struct{}

func (recovery) RecoverIntent(context.Context, room4meetingus.IntentFailure) error { return nil }

type env struct {
	t    *testing.T
	ctx  context.Context
	clk  *clock
	db   *recDB
	fake *dailyfake.Fake
	tr   p.Transport
	auth *roomtest.Authority
	plan *roomtest.AgendaPlan
	svc  *room4meetingus.Service
	feed *feed4meetingus.Feed
	ag   *Service
	// sessions: provider session id per user id (the latest join)
	sessions map[string]string
}

func allow(uid string, at time.Time, kind c.ParticipantKind) c.EntryDecision {
	return c.EntryDecision{Allowed: true, DecisionID: "dec-" + uid, ValidUntil: at.Add(10 * time.Minute), SpaceID: space,
		ContactID: "c-" + uid, Kind: kind, MaxDevices: 2}
}

func verifier(t *testing.T) p.WebhookVerifier {
	v, err := daily4meetingus.NewWebhookVerifier([]daily4meetingus.WebhookSecret{
		{Account: account, Secret: p.NewSecret(base64.StdEncoding.EncodeToString(hookKey))}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func newEnv(t *testing.T, roomOpts ...room4meetingus.Option) *env {
	t.Helper()
	return newEnvSpan(t, 20*time.Minute, roomOpts...)
}

// basePlan: a 60 s opening, 4 min turns, 2 min late turns, a 2 min closing,
// roster c-u1..c-u3, MaxPause 150 s, a 10 minute extension.
func basePlan(span time.Duration) c.AgendaPlan {
	return c.AgendaPlan{MeetingID: meetingID, StartsAt: tStart, EndsAt: tStart.Add(span), Extension: 10 * time.Minute,
		Opening: time.Minute, Closing: 2 * time.Minute, TurnDuration: 4 * time.Minute, LateTurnDuration: 2 * time.Minute,
		MaxPause: 150 * time.Second, Roster: []string{"c-u1", "c-u2", "c-u3"}}
}

// newEnvSpan is newEnv for a meeting of the given length (plus 10 minutes' extension).
func newEnvSpan(t *testing.T, span time.Duration, roomOpts ...room4meetingus.Option) *env {
	t.Helper()
	e := &env{t: t, clk: &clock{t: tStart.Add(-5 * time.Minute)}, db: newRecDB(), sessions: map[string]string{}}
	e.fake = dailyfake.New(e.clk.Now, dailyfake.WithWebhooks(hookKey))
	client, err := daily4meetingus.New(daily4meetingus.Config{Mode: p.ModeTest, RoomHost: "fake.daily.test",
		APIKey: p.NewSecret(e.fake.APIKey()), HTTPClient: e.fake.Client(), Now: e.clk.Now, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	e.tr = client
	e.auth = roomtest.NewAuthority(c.EntryDecision{})
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		kind := c.KindMember
		if strings.HasPrefix(q.UserID, "mentor") {
			kind = c.KindMentor
		}
		return allow(q.UserID, q.At, kind), nil
	})
	sched := roomtest.NewSchedule(c.Schedule{MeetingID: meetingID, OccurrenceRevision: "rev1", OpensAt: tStart.Add(-5 * time.Minute),
		StartsAt: tStart, EndsAt: tStart.Add(span), ExtensionMinutes: 10, Kind: c.SessionGroup, SeriesID: "series1"})
	e.ctx = facade.WithSneatDB(context.Background(), e.db)
	e.plan = roomtest.NewAgendaPlan(basePlan(span))
	all := append([]room4meetingus.Option{room4meetingus.WithClock(e.clk.Now), room4meetingus.WithTransport(account, p.ModeTest, client),
		room4meetingus.WithAliasKey(p.NewSecret(aliasKey)), room4meetingus.WithIntentRecovery(recovery{}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: product, Authority: e.auth, Schedule: sched, Meetings: meetingFactory{},
			Agenda: e.plan}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: noAgenda, Authority: e.auth, Schedule: sched, Meetings: meetingFactory{ext: noAgenda}}),
		room4meetingus.WithPollInterval(time.Millisecond), room4meetingus.WithRateLimiter(allowAll{}),
		room4meetingus.WithSleep(func(ctx context.Context, d time.Duration) error { time.Sleep(d); return ctx.Err() })}, roomOpts...)
	e.svc, err = room4meetingus.New(all...)
	if err != nil {
		t.Fatal(err)
	}
	e.feed, err = feed4meetingus.New(feed4meetingus.Config{Now: e.clk.Now, Mode: p.ModeTest, Verifier: verifier(t), Parser: daily4meetingus.WebhookParser{}})
	if err != nil {
		t.Fatal(err)
	}
	e.ag = New(e.svc, e.feed)
	t.Cleanup(func() {
		e.db.mu.Lock()
		defer e.db.mu.Unlock()
		if len(e.db.violations) > 0 {
			t.Errorf("transaction harness violations: %v", e.db.violations)
		}
	})
	return e
}

// admitted enters uid with request n and returns the result (fatal unless admitted).
func (e *env) admitted(uid string, n int) room4meetingus.EnterResult {
	e.t.Helper()
	res, err := e.svc.Enter(e.ctx, room4meetingus.EnterRequest{UserID: uid, Location: loc, RequestID: fmt.Sprintf("request-%012d", n),
		Role: c.RoleParticipant})
	if err != nil || res.Outcome != room4meetingus.OutcomeAdmitted {
		e.t.Fatalf("not admitted: %+v %v", res, err)
	}
	return res
}

func (e *env) get(key *record.Key, data any) bool {
	e.t.Helper()
	rec := record.NewRecordWithData(key, data)
	if err := e.db.GetMulti(context.Background(), []record.Record{rec}); err != nil {
		e.t.Fatal(err)
	}
	return rec.Exists()
}

func (e *env) gate() room4meetingus.GateRecord {
	e.t.Helper()
	var g room4meetingus.GateRecord
	if !e.get(room4meetingus.EpochKey(loc, 1), &g) {
		e.t.Fatal("no gate")
	}
	return g
}

func (e *env) put(key *record.Key, data any) {
	e.t.Helper()
	if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, data))
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) roomName() string { return e.gate().RoomName }

// deliver ingests one signed webhook.
func (e *env) deliver(w dailyfake.Webhook) feed4meetingus.Result {
	e.t.Helper()
	res, err := e.feed.Ingest(e.ctx, w.Body, w.Header)
	if err != nil {
		e.t.Fatalf("ingest: %v (%s)", err, w.Body)
	}
	return res
}

// deliverAll delivers what the fake emitted so far.
func (e *env) deliverAll() []feed4meetingus.Result {
	e.t.Helper()
	var out []feed4meetingus.Result
	for _, w := range e.fake.TakeWebhooks() {
		out = append(out, e.deliver(w))
	}
	return out
}

// ---- agenda helpers ----------------------------------------------------------

// join admits uid (request n) and joins the provider room with the token;
// the join webhook is emitted but not delivered.
func (e *env) join(uid string, n int) {
	e.t.Helper()
	res := e.admitted(uid, n)
	sid, err := e.fake.Join(e.roomName(), res.Credential.Reveal())
	if err != nil {
		e.t.Fatal(err)
	}
	e.sessions[uid] = sid
}

// leave leaves uid's latest provider session (not delivered).
func (e *env) leave(uid string) {
	e.t.Helper()
	if err := e.fake.Leave(e.sessions[uid]); err != nil {
		e.t.Fatal(err)
	}
}

// at sets the clock to tStart + d.
func (e *env) at(d time.Duration) {
	e.clk.mu.Lock()
	defer e.clk.mu.Unlock()
	e.clk.t = tStart.Add(d)
}

// view reads uid's agenda (fatal on an error or a reason).
func (e *env) view(uid string) View {
	e.t.Helper()
	v, err := e.ag.Agenda(e.ctx, Request{UserID: uid, Location: loc})
	if err != nil || v.Reason != "" {
		e.t.Fatalf("agenda of %s: %+v %v", uid, v, err)
	}
	return v
}

var reqN int

// adjust sends one adjustment by uid based on uid's current view.
func (e *env) adjust(uid string, kind Kind, mod ...func(*AdjustRequest)) AdjustResult {
	e.t.Helper()
	e.ag.cache.invalidate(loc) // act on the current state, not a cached one
	v := e.view(uid)
	reqN++
	req := AdjustRequest{UserID: uid, Location: loc, RequestID: fmt.Sprintf("adjust-request-%06d", reqN), Kind: kind,
		BasedOnVersion: v.Timeline.TimelineVersion}
	if slotKind(kind) {
		req.BasedOnSlot = slotRef(v)
	}
	if kind == KindEarlyEndVote {
		req.Vote = VoteApprove
		for _, ee := range v.Timeline.EarlyEnds {
			req.RequestedAt, _ = time.Parse(time.RFC3339Nano, ee.RequestedAt)
		}
	}
	for _, m := range mod {
		m(&req)
	}
	res, err := e.ag.Adjust(e.ctx, req)
	if err != nil {
		e.t.Fatalf("adjust %s by %s: %v", kind, uid, err)
	}
	return res
}

func (e *env) applied(uid string, kind Kind, mod ...func(*AdjustRequest)) View {
	e.t.Helper()
	res := e.adjust(uid, kind, mod...)
	if res.Outcome != OutcomeApplied {
		e.t.Fatalf("%s by %s not applied: %s %s", kind, uid, res.Outcome, res.Reason)
	}
	return res.View
}

func (e *env) logRecord() LogRecord {
	e.t.Helper()
	var l LogRecord
	e.get(LogKey(loc, 1), &l)
	return l
}

func (e *env) writes() (int, string) {
	e.db.mu.Lock()
	defer e.db.mu.Unlock()
	return e.db.rwTx, strings.Join(e.db.written, "\n")
}

func aliasSecret() p.Secret { return p.NewSecret(aliasKey) }

// facadeless is a context with no database.
func facadeless() context.Context {
	return facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, errors.New("no database")
	})
}

// slotRef is the current slot of v (a placeholder when none).
func slotRef(v View) *SlotRef {
	if i := v.Timeline.CurrentIndex; i >= 0 {
		return &SlotRef{ID: v.Timeline.Slots[i].ID, Attempt: v.Timeline.Slots[i].Attempt}
	}
	return &SlotRef{ID: "none", Attempt: 1}
}
