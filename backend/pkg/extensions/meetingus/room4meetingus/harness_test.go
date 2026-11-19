package room4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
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
)

// ---- log capture -----------------------------------------------------------

type logSink struct {
	mu      sync.Mutex
	entries []string
}

func (l *logSink) Log(_ context.Context, e logus.LogEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, fmt.Sprintf("%d %s", e.Severity, fmt.Sprintf(e.MessageFormat, e.MessageArgs...)))
	return nil
}

func (l *logSink) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.entries, "\n")
}

var logs = &logSink{}

func TestMain(m *testing.M) {
	installNetworkGuard()
	logus.AddLogEntryHandler(logs)
	os.Exit(m.Run())
}

// ---- recorder transaction harness -----------------------------------------
//
// recDB wraps the in-memory Firestore-profile database. Every read-write
// transaction gets a recTx that FAILS (error + recorded violation) on any read
// after a write and on any two writes in one transaction whose field paths
// are equal or one is a prefix of the other (a whole-document Set is the
// empty path, a prefix of every path). It also records every written document
// as JSON, so tests can scan storage for secrets.

var errHarness = errors.New("harness violation")

type recDB struct {
	dal.DB
	mu         sync.Mutex
	violations []string
	written    []string
	rwTx       int
	reads      []string // every key read inside a read-write transaction
	failRW     func(n int) error
	fault      func(op, key string) error // "read" | "write"; consulted before the operation runs
	queryErr   func(n int) error          // fails the n-th (1-based) query run outside transactions (Tick)
	queries    int
	nextErr    error // fails the first Next of a query run outside transactions
}

func (d *recDB) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	d.mu.Lock()
	d.queries++
	qf, n, ne := d.queryErr, d.queries, d.nextErr
	d.mu.Unlock()
	if qf != nil {
		if err := qf(n); err != nil {
			return nil, err
		}
	}
	r, err := d.DB.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil || ne == nil {
		return r, err
	}
	return nextFailReader{RecordsReader: r, err: ne}, nil
}

type nextFailReader struct {
	dal.RecordsReader
	err error
}

func (r nextFailReader) Next() (record.Record, error) { return nil, r.err }

// failNth fails the n-th (1-based) op on a key containing substr.
func failNth(op, substr string, n int) func(string, string) error {
	var mu sync.Mutex
	seen := 0
	return func(o, key string) error {
		match := strings.Contains(key, substr)
		if suffix, ok := strings.CutSuffix(substr, "$"); ok {
			match = strings.HasSuffix(key, suffix)
		}
		if o != op || !match {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if seen++; seen == n {
			return errors.New("injected " + op + " fault")
		}
		return nil
	}
}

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

func (d *recDB) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, o ...dal.TransactionOption) error {
	return d.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return f(ctx, roTx{ReadTransaction: tx, db: d})
	}, o...)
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

func newRecDB() *recDB { return &recDB{DB: dalgo2memory.New(dalgo2memory.FirestoreProfile())} }

func (d *recDB) violate(s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.violations = append(d.violations, s)
}

func (d *recDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, o ...dal.TransactionOption) error {
	d.mu.Lock()
	d.rwTx++
	n, fail := d.rwTx, d.failRW
	d.mu.Unlock()
	if fail != nil {
		if err := fail(n); err != nil {
			return err
		}
	}
	var last *recTx // the attempt that commits is the last one run
	err := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		last = &recTx{ReadwriteTransaction: tx, db: d, paths: map[string][]string{}}
		return f(ctx, last)
	}, o...)
	if err == nil && last != nil {
		d.mu.Lock()
		d.written = append(d.written, last.buf...) // only committed writes are recorded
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
	buf   []string // writes of this attempt, recorded on commit
}

func (t *recTx) read(keys ...*record.Key) error {
	if t.wrote {
		t.db.violate(fmt.Sprintf("read after write: %v", keys))
		return errHarness
	}
	t.db.mu.Lock()
	for _, k := range keys {
		t.db.reads = append(t.db.reads, k.String())
	}
	t.db.mu.Unlock()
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

func updatePaths(us []update.Update) []string {
	out := make([]string, len(us))
	for i, u := range us {
		if fp := u.FieldPath(); len(fp) > 0 {
			out[i] = strings.Join(fp, ".")
		} else {
			out[i] = u.FieldName()
		}
	}
	return out
}

func (t *recTx) Get(ctx context.Context, r record.Record) error {
	if err := t.read(r.Key()); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Get(ctx, r)
}
func (t *recTx) Exists(ctx context.Context, k *record.Key) (bool, error) {
	if err := t.read(k); err != nil {
		return false, err
	}
	return t.ReadwriteTransaction.Exists(ctx, k)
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
func (t *recTx) Insert(ctx context.Context, r record.Record, o ...dal.InsertOption) error {
	if err := t.write(r.Key(), r.Data()); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Insert(ctx, r, o...)
}
func (t *recTx) InsertMulti(ctx context.Context, rs []record.Record, o ...dal.InsertOption) error {
	for _, r := range rs {
		if err := t.write(r.Key(), r.Data()); err != nil {
			return err
		}
	}
	return t.ReadwriteTransaction.InsertMulti(ctx, rs, o...)
}
func (t *recTx) Delete(ctx context.Context, k *record.Key) error {
	if err := t.write(k, nil); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Delete(ctx, k)
}
func (t *recTx) DeleteMulti(ctx context.Context, ks []*record.Key) error {
	for _, k := range ks {
		if err := t.write(k, nil); err != nil {
			return err
		}
	}
	return t.ReadwriteTransaction.DeleteMulti(ctx, ks)
}
func (t *recTx) Update(ctx context.Context, k *record.Key, us []update.Update, pre ...dal.Precondition) error {
	if err := t.write(k, nil, updatePaths(us)...); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Update(ctx, k, us, pre...)
}
func (t *recTx) UpdateRecord(ctx context.Context, r record.Record, us []update.Update, pre ...dal.Precondition) error {
	if err := t.write(r.Key(), nil, updatePaths(us)...); err != nil {
		return err
	}
	return t.ReadwriteTransaction.UpdateRecord(ctx, r, us, pre...)
}
func (t *recTx) UpdateMulti(ctx context.Context, ks []*record.Key, us []update.Update, pre ...dal.Precondition) error {
	for _, k := range ks {
		if err := t.write(k, nil, updatePaths(us)...); err != nil {
			return err
		}
	}
	return t.ReadwriteTransaction.UpdateMulti(ctx, ks, us, pre...)
}

// ---- environment -----------------------------------------------------------

// allowAll is a RateLimiter that never limits (rate limits have their own tests).
type allowAll struct{}

func (allowAll) AllowUser(context.Context, Op, string) (bool, time.Duration)   { return true, 0 }
func (allowAll) AllowRoom(context.Context, Op, Location) (bool, time.Duration) { return true, 0 }

// ctxDB models real Firestore: an RPC on a cancelled context fails, so a
// read-write transaction whose context is cancelled does not commit.
type ctxDB struct{ *recDB }

func (d ctxDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, o ...dal.TransactionOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.recDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := f(ctx, tx); err != nil {
			return err
		}
		return ctx.Err()
	}, o...)
}

func (d ctxDB) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, o ...dal.TransactionOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.recDB.RunReadonlyTransaction(ctx, f, o...)
}

// reuseAfter: a never-used credential's slot can be given to a new one this
// long after it was minted (expiry + token skew + F; ruling R2-M1 (a)).
const reuseAfter = DefaultTokenLifetime + 5*time.Second + DefaultPresenceFreshness

const (
	product   = coretypes.ExtID("commitius")
	space     = coretypes.SpaceID("space1")
	meetingID = "sess1"
	aliasKey  = "0123456789abcdef0123456789abcdef"
)

var (
	tStart = time.Unix(1800003600, 0).UTC() // scheduled start T
	loc    = Location{Product: product, SpaceID: space, MeetingID: meetingID}
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (k *clock) Now() time.Time  { k.mu.Lock(); defer k.mu.Unlock(); return k.t }
func (k *clock) Set(t time.Time) { k.mu.Lock(); defer k.mu.Unlock(); k.t = t }
func (k *clock) Add(d time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.t = k.t.Add(d)
}

type meetingFactory struct{ ext coretypes.ExtID }

func (f meetingFactory) ExtensionID() coretypes.ExtID { return f.ext }
func (meetingFactory) NewRecordData() dbo4meetingus.MeetingInstance {
	return &dbo4meetingus.Meeting{}
}

type recovery struct {
	mu    sync.Mutex
	calls []IntentFailure
	err   error
}

func (r *recovery) RecoverIntent(_ context.Context, f IntentFailure) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, f)
	return r.err
}

// countingTransport counts port calls and can fail selected ones.
type countingTransport struct {
	p.Transport
	ensures, tokens, presences atomic.Int32
	presenceErr                atomic.Value // error
	ensureHook, presenceHook   func()
	ensureCtx                  atomic.Value // context.Context of the last EnsureRoom
	tokenOverride              func(p.TokenRequest) (p.Credential, error)
	// lifecycle calls (F11), each failing with its *Err when set
	closes, ejects, gets, bans atomic.Int32
	closeErr, ejectErr, getErr atomic.Value // error
	banErr                     atomic.Value // error
	banNoop                    atomic.Bool  // BanAlias reports success without banning (a provider that did not apply it)
	presenceOverride           func() []p.PresentParticipant
	ejectMu                    sync.Mutex
	ejectSizes                 []int // the number of session ids of every Eject call
}

func loadErr(v *atomic.Value) error {
	if e, _ := v.Load().(error); e != nil && !errors.Is(e, errCleared) {
		return e
	}
	return nil
}

// errCleared clears a stored fault (an atomic.Value cannot hold nil).
var errCleared = &p.Error{Kind: "cleared"} // the same concrete type as every stored fault

func clearErr(v *atomic.Value) { v.Store(errCleared) }

func (t *countingTransport) CloseRoom(ctx context.Context, name string) error {
	t.closes.Add(1)
	if e := loadErr(&t.closeErr); e != nil {
		return e
	}
	return t.Transport.CloseRoom(ctx, name)
}
func (t *countingTransport) Eject(ctx context.Context, room string, ids ...string) error {
	t.ejects.Add(1)
	t.ejectMu.Lock()
	t.ejectSizes = append(t.ejectSizes, len(ids))
	t.ejectMu.Unlock()
	if e := loadErr(&t.ejectErr); e != nil {
		return e
	}
	return t.Transport.Eject(ctx, room, ids...)
}
func (t *countingTransport) GetRoom(ctx context.Context, name string) (p.Room, error) {
	t.gets.Add(1)
	if e := loadErr(&t.getErr); e != nil {
		return p.Room{}, e
	}
	return t.Transport.GetRoom(ctx, name)
}
func (t *countingTransport) BanAlias(ctx context.Context, room string, a p.Alias) (p.BanResult, error) {
	t.bans.Add(1)
	if e := loadErr(&t.banErr); e != nil {
		return p.BanResult{Unconfirmed: []int{1}}, e
	}
	if t.banNoop.Load() {
		return p.BanResult{}, nil
	}
	return t.Transport.BanAlias(ctx, room, a)
}

// providerCalls counts every lifecycle-relevant provider call.
func (t *countingTransport) providerCalls() int32 {
	return t.ensures.Load() + t.tokens.Load() + t.presences.Load() + t.closes.Load() + t.ejects.Load() + t.gets.Load() + t.bans.Load()
}

func (t *countingTransport) EnsureRoom(ctx context.Context, name string, prof p.RoomProfile) (p.Room, error) {
	t.ensures.Add(1)
	t.ensureCtx.Store(ctx)
	if t.ensureHook != nil {
		t.ensureHook()
	}
	return t.Transport.EnsureRoom(ctx, name, prof)
}
func (t *countingTransport) IssueEntryToken(ctx context.Context, r p.TokenRequest) (p.Credential, error) {
	t.tokens.Add(1)
	if t.tokenOverride != nil {
		return t.tokenOverride(r)
	}
	return t.Transport.IssueEntryToken(ctx, r)
}
func (t *countingTransport) Presence(ctx context.Context, room string) ([]p.PresentParticipant, error) {
	t.presences.Add(1)
	if t.presenceHook != nil {
		t.presenceHook()
	}
	if e := loadErr(&t.presenceErr); e != nil {
		return nil, e
	}
	if t.presenceOverride != nil {
		return t.presenceOverride(), nil
	}
	return t.Transport.Presence(ctx, room)
}

// httpCounter counts room-create POSTs reaching the fake.
type httpCounter struct {
	next    http.RoundTripper
	creates atomic.Int32
}

func (h *httpCounter) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost && r.URL.Path == "/v1/rooms" {
		h.creates.Add(1)
	}
	return h.next.RoundTrip(r)
}

type env struct {
	t     *testing.T
	ctx   context.Context
	clk   *clock
	db    *recDB
	fake  *dailyfake.Fake
	http  *httpCounter
	tr    *countingTransport
	auth  *roomtest.Authority
	sched *roomtest.Schedule
	rec   *recovery
	svc   *Service
}

func baseSchedule() c.Schedule {
	return c.Schedule{MeetingID: meetingID, OccurrenceRevision: "rev1", OpensAt: tStart.Add(-5 * time.Minute), StartsAt: tStart,
		EndsAt: tStart.Add(20 * time.Minute), ExtensionMinutes: 10, Kind: c.SessionGroup, SeriesID: "series1",
		RosterContactIDs: []string{"c-u1", "c-u2"}}
}

// allow returns an admissible decision for uid (contact "c-"+uid).
func allow(uid string, at time.Time) c.EntryDecision {
	return c.EntryDecision{Allowed: true, DecisionID: "dec-" + uid, ValidUntil: at.Add(10 * time.Minute), SpaceID: space,
		ContactID: "c-" + uid, Kind: c.KindMember, MaxDevices: 2}
}

func newEnv(t *testing.T, opts ...Option) *env {
	t.Helper()
	return newEnvWith(t, nil, opts...)
}

// newPromptEnv is newEnv with a fake whose presence drops a departure at
// once (unlike Daily, which lists it ~30 s longer): for the device-slot
// rulings, which assume prompt departure facts (webhooks); the lag's effect
// on them is pinned by TestDeviceSlotsUnderPresenceLag.
func newPromptEnv(t *testing.T, opts ...Option) *env {
	t.Helper()
	return newEnvWith(t, []dailyfake.Option{dailyfake.WithPresenceLag(0)}, opts...)
}

func newEnvWith(t *testing.T, fakeOpts []dailyfake.Option, opts ...Option) *env {
	t.Helper()
	e := &env{t: t, clk: &clock{t: tStart.Add(-5 * time.Minute)}, db: newRecDB(), rec: &recovery{}}
	e.fake = dailyfake.New(e.clk.Now, fakeOpts...)
	e.http = &httpCounter{next: e.fake}
	client, err := daily4meetingus.New(daily4meetingus.Config{Mode: p.ModeTest, RoomHost: "fake.daily.test",
		APIKey: p.NewSecret(e.fake.APIKey()), HTTPClient: &http.Client{Transport: e.http}, Now: e.clk.Now, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	e.tr = &countingTransport{Transport: client}
	e.auth = roomtest.NewAuthority(c.EntryDecision{})
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) { return allow(q.UserID, q.At), nil })
	e.sched = roomtest.NewSchedule(baseSchedule())
	e.ctx = facade.WithSneatDB(context.Background(), e.db)
	all := append([]Option{
		WithClock(e.clk.Now), WithTransport("acct1", p.ModeTest, e.tr), WithAliasKey(p.NewSecret(aliasKey)),
		WithProduct(ProductBinding{Product: product, Authority: e.auth, Schedule: e.sched, Meetings: meetingFactory{ext: product}}),
		WithIntentRecovery(e.rec), WithPollInterval(time.Millisecond),
		WithSleep(func(ctx context.Context, d time.Duration) error { time.Sleep(d); return ctx.Err() }),
		WithRateLimiter(allowAll{}),
	}, opts...)
	e.svc, err = New(all...)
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

func rid(n int) string { return fmt.Sprintf("request-%012d", n) }

func (e *env) enter(uid string, n int) EnterResult {
	e.t.Helper()
	res, err := e.svc.Enter(e.ctx, EnterRequest{UserID: uid, Location: loc, RequestID: rid(n), Role: c.RoleParticipant})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) mustAdmit(uid string, n int) EnterResult {
	e.t.Helper()
	res := e.enter(uid, n)
	if res.Outcome != OutcomeAdmitted || res.Credential.Reveal() == "" {
		e.t.Fatalf("not admitted: %+v", res)
	}
	return res
}

// retireConfirmed runs RetireCredentials now and again ConfirmInterval later
// (two readbacks that both leave a slot out confirm it; ruling R2-M1) and
// returns how many both retired.
func (e *env) retireConfirmed() int {
	e.t.Helper()
	n1, err := e.svc.RetireCredentials(e.ctx, loc, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	e.clk.Add(DefaultConfirmInterval)
	n2, err := e.svc.RetireCredentials(e.ctx, loc, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	return n1 + n2
}

// get reads one record outside any transaction (test inspection only).
func (e *env) get(key *record.Key, data any) bool {
	e.t.Helper()
	rec := record.NewRecordWithData(key, data)
	if err := e.db.GetMulti(context.Background(), []record.Record{rec}); err != nil {
		e.t.Fatal(err)
	}
	return rec.Exists()
}

func (e *env) gate(epoch int) GateRecord {
	e.t.Helper()
	var g GateRecord
	if !e.get(EpochKey(loc, epoch), &g) {
		e.t.Fatal("no gate")
	}
	return g
}

func (e *env) attempt(uid string, n int) AttemptRecord {
	e.t.Helper()
	var a AttemptRecord
	if !e.get(AttemptKey(AttemptID(uid, rid(n))), &a) {
		e.t.Fatal("no attempt")
	}
	return a
}

func (e *env) admission(uid string, n int) AdmissionRecord {
	e.t.Helper()
	var a AdmissionRecord
	if !e.get(AdmissionKey(loc, 1, AttemptID(uid, rid(n))), &a) {
		e.t.Fatal("no admission")
	}
	return a
}

func (e *env) has(key *record.Key) bool {
	var m map[string]any
	return e.get(key, &m)
}

// logged returns the credentialLog entry of a request's credential.
func (e *env) logged(uid string, n int) (CredentialEntry, bool) {
	var cr CredentialEntry
	ok := e.get(CredentialLogKey(loc, 1, AttemptID(uid, rid(n))), &cr)
	return cr, ok
}

func (e *env) roomExists() bool {
	var r RoomRecord
	return e.get(RoomKey(loc), &r)
}

func (e *env) put(key *record.Key, data any) {
	e.t.Helper()
	if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, data))
	}); err != nil {
		e.t.Fatal(err)
	}
}

// activeCredentials counts the user's active credentials (unretired and not
// superseded), of either polarity.
func (g *GateRecord) activeCredentials(userID string) int {
	return g.activeOfPolarity(userID, false) + g.activeOfPolarity(userID, true)
}
