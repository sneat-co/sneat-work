package feed4meetingus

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

func (l *logSink) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.entries, "\n")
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

func (d *recDB) writtenJSON() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.written, "\n")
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

type meetingFactory struct{}

func (meetingFactory) ExtensionID() coretypes.ExtID                 { return product }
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
	svc  *room4meetingus.Service
	feed *Feed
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

func newEnv(t *testing.T, fakeOpts ...dailyfake.Option) *env {
	t.Helper()
	return newEnvSpan(t, 20*time.Minute, fakeOpts...)
}

// newEnvSpan is newEnv for a meeting of the given length (plus 10 minutes' extension).
func newEnvSpan(t *testing.T, span time.Duration, fakeOpts ...dailyfake.Option) *env {
	t.Helper()
	e := &env{t: t, clk: &clock{t: tStart.Add(-5 * time.Minute)}, db: newRecDB()}
	// Presence drops a departure at once here (Daily lists it ~30 s longer):
	// these tests pin the retirement rulings' timing. Under the real lag a
	// readback still shows the slot, so retirement only comes later (a shown
	// slot is never retired): conservative. The lag itself is pinned in
	// room4meetingus (ban confirmation, extension, emptiness, device slots).
	base := []dailyfake.Option{dailyfake.WithWebhooks(hookKey), dailyfake.WithPresenceLag(0)}
	e.fake = dailyfake.New(e.clk.Now, append(base, fakeOpts...)...)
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
	e.svc, err = room4meetingus.New(room4meetingus.WithClock(e.clk.Now), room4meetingus.WithTransport(account, p.ModeTest, client),
		room4meetingus.WithAliasKey(p.NewSecret(aliasKey)), room4meetingus.WithIntentRecovery(recovery{}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: product, Authority: e.auth, Schedule: sched, Meetings: meetingFactory{}}),
		room4meetingus.WithPollInterval(time.Millisecond), room4meetingus.WithRateLimiter(allowAll{}),
		room4meetingus.WithSleep(func(ctx context.Context, d time.Duration) error { time.Sleep(d); return ctx.Err() }))
	if err != nil {
		t.Fatal(err)
	}
	e.feed, err = New(Config{Now: e.clk.Now, Mode: p.ModeTest, Verifier: verifier(t), Parser: daily4meetingus.WebhookParser{}})
	if err != nil {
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

// enter enters uid with request n (fatal on an error).
func (e *env) enter(uid string, n int) room4meetingus.EnterResult {
	e.t.Helper()
	res, err := e.svc.Enter(e.ctx, room4meetingus.EnterRequest{UserID: uid, Location: loc, RequestID: fmt.Sprintf("request-%012d", n),
		Role: c.RoleParticipant})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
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

func (e *env) admission(uid string, n int) room4meetingus.AdmissionRecord {
	e.t.Helper()
	var a room4meetingus.AdmissionRecord
	if !e.get(room4meetingus.AdmissionKey(loc, 1, room4meetingus.AttemptID(uid, fmt.Sprintf("request-%012d", n))), &a) {
		e.t.Fatal("no admission")
	}
	return a
}

// userID is the provider user id of uid's admission n ("{alias}-{slot}").
func (e *env) userID(uid string, n int) string {
	a := e.admission(uid, n)
	return a.Alias + "-" + fmt.Sprint(a.Slot)
}

func (e *env) connections(alias string) (room4meetingus.ConnectionsRecord, bool) {
	var d room4meetingus.ConnectionsRecord
	ok := e.get(room4meetingus.ConnectionsKey(loc, 1, alias), &d)
	return d, ok
}

func (e *env) inbox(id string) InboxRecord {
	e.t.Helper()
	var r InboxRecord
	if !e.get(InboxKey(id), &r) {
		e.t.Fatal("no inbox record", id)
	}
	return r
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
func (e *env) deliver(w dailyfake.Webhook) Result {
	e.t.Helper()
	res, err := e.feed.Ingest(e.ctx, w.Body, w.Header)
	if err != nil {
		e.t.Fatalf("ingest: %v (%s)", err, w.Body)
	}
	return res
}

// deliverAll delivers what the fake emitted so far.
func (e *env) deliverAll() []Result {
	e.t.Helper()
	var out []Result
	for _, w := range e.fake.TakeWebhooks() {
		out = append(out, e.deliver(w))
	}
	return out
}

// ---- hand-built events -----------------------------------------------------

type evSpec struct {
	id, typ, room, user, session string
	joinedAt                     time.Time
	duration                     *float64 // participant.left only; nil = no duration
	at                           time.Time
}

func secs(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

func (s evSpec) body() []byte {
	payload := map[string]any{"room": s.room, "user_id": s.user, "user_name": dailyfake.DisplayName, "session_id": s.session}
	if !s.joinedAt.IsZero() {
		payload["joined_at"] = secs(s.joinedAt)
	}
	if s.duration != nil {
		payload["duration"] = *s.duration
	}
	at := s.at
	if at.IsZero() {
		at = s.joinedAt
	}
	b, _ := json.Marshal(map[string]any{"version": "1.0.0", "type": s.typ, "id": s.id, "event_ts": secs(at), "payload": payload})
	return b
}

func (e *env) signed(body []byte) dailyfake.Webhook {
	return dailyfake.SignWebhook(hookKey, e.clk.Now(), body)
}

func dur(d time.Duration) *float64 { f := d.Seconds(); return &f }

func join(id, room, user, session string, at time.Time) evSpec {
	return evSpec{id: id, typ: "participant.joined", room: room, user: user, session: session, joinedAt: at}
}

func leave(id, room, user, session string, joined time.Time, d time.Duration) evSpec {
	return evSpec{id: id, typ: "participant.left", room: room, user: user, session: session, joinedAt: joined, duration: dur(d),
		at: joined.Add(d)}
}
