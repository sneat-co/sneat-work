package room4meetingus

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// TestStorageFaultsInEveryTransaction fails each read and write of the entry
// path in turn: the entry is refused as a service failure, nothing is revealed.
func TestStorageFaultsInEveryTransaction(t *testing.T) {
	adm := func(uid string, n int) string { return "/admissions/" + AttemptID(uid, rid(n)) }
	type tc struct {
		fault  func(string, string) error
		setup  func(e *env) // runs before the faulted entry
		uid    string
		n      int
		hook   func(e *env)
		reason c.Reason
	}
	cases := map[string]tc{
		"tx1 room read":    {fault: failNth("read", "rooms/commitius~sess1$", 1), reason: c.ReasonStorageUnavailable},
		"tx1 locator read": {fault: failNth("read", "roomLocators", 1), reason: c.ReasonStorageUnavailable},
		"tx1 create write": {fault: failNth("write", "roomLocators", 1), reason: c.ReasonStorageUnavailable},
		"poll gate read":   {fault: failNth("read", "epochs/1", 1), reason: c.ReasonStorageUnavailable},
		"claim gate read":  {fault: failNth("read", "epochs/1", 2), reason: c.ReasonStorageUnavailable},
		"tx1 attempt read": {fault: failNth("read", "entryAttempts", 2), reason: c.ReasonStorageUnavailable},
		"tx2 attempt read": {fault: failNth("read", "entryAttempts", 3), reason: c.ReasonStorageUnavailable},
		"tx1 join write":   {setup: func(e *env) { e.mustAdmit("u1", 1) }, uid: "u2", n: 2, fault: failNth("write", adm("u2", 2), 1), reason: c.ReasonStorageUnavailable},
		"tx2 refusal write": {hook: func(e *env) {
			e.svc.hooks.afterTx1 = func() { e.auth.Set(c.EntryDecision{Reason: c.ReasonNotFound}, nil) }
		}, fault: failNth("write", adm("u1", 1), 2), reason: c.ReasonStorageUnavailable},
		"tx3 refusal write":  {hook: func(e *env) { e.svc.hooks.afterMint = func() { e.clk.Add(31 * time.Second) } }, fault: failNth("write", adm("u1", 1), 3), reason: c.ReasonStorageUnavailable},
		"tx3 reveal write":   {fault: failNth("write", adm("u1", 1), 3), reason: c.ReasonStorageUnavailable},
		"abandon write":      {hook: func(e *env) { e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 429}) }, fault: failNth("write", adm("u1", 1), 2), reason: c.ReasonProviderUnavailable},
		"tx2 admission read": {fault: failNth("read", adm("u1", 1), 2), reason: c.ReasonStorageUnavailable},
		"tx3 gate read":      {fault: failNth("read", "epochs/1", 4), reason: c.ReasonStorageUnavailable},
	}
	for name, k := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if k.setup != nil {
				k.setup(e)
			}
			if k.hook != nil {
				k.hook(e)
			}
			uid, n := k.uid, k.n
			if uid == "" {
				uid = "u1"
			}
			if n == 0 {
				n = 1
			}
			e.db.fault = k.fault
			r := e.enter(uid, n)
			if r.Outcome != OutcomeRefused || r.Reason != k.reason || r.Credential.Reveal() != "" {
				t.Fatalf("%+v", r)
			}
		})
	}
	// the intent read failing is an intent failure
	e := newEnv(t)
	e.db.fault = failNth("read", "entryAttempts", 1)
	if _, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant}); !errors.Is(err, ErrServiceUnavailable) || len(e.rec.calls) != 1 {
		t.Fatal(err)
	}
}

func TestNoDatabaseInContext(t *testing.T) {
	e := newEnv(t)
	ctx := noDB()
	if _, err := e.svc.Enter(ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant}); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatal(err)
	}
	if _, err := e.svc.RetireCredentials(ctx, loc, 1); err == nil {
		t.Fatal("no error")
	}
}

func TestReadOnlyWrapper(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()
	k := record.NewKeyWithID("c", "d")
	err := db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		ro := readOnly{tx: tx}
		_ = ro.Options()
		if err := ro.Get(ctx, record.NewRecordWithData(k, &map[string]any{})); err == nil {
			return errors.New("get: " + errString(err))
		}
		if ok, err := ro.Exists(ctx, k); ok || err != nil {
			return errors.New("exists")
		}
		if err := ro.GetMulti(ctx, []record.Record{record.NewRecordWithData(k, &map[string]any{})}); err != nil {
			return err
		}
		q := dal.From(dal.NewRootCollectionRef("c", "")).NewQuery().SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(record.NewKeyWithID("c", "x"), &map[string]any{})
		})
		if r, err := ro.ExecuteQueryToRecordsReader(ctx, q); err == nil {
			_ = r.Close()
		}
		if r, err := ro.ExecuteQueryToRecordsetReader(ctx, q); err == nil {
			_ = r.Close()
		}
		// a port cannot write through it
		if _, canWrite := any(ro).(dal.ReadwriteTransaction); canWrite {
			return errors.New("writable")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func noDB() context.Context {
	return facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, errors.New("no db") })
}

func errString(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}

func validOpts() []Option {
	auth, sched := roomtest.NewAuthority(c.EntryDecision{}), roomtest.NewSchedule(c.Schedule{})
	return []Option{WithClock(func() time.Time { return tStart }), WithTransport("acct1", p.ModeTest, &countingTransport{}),
		WithAliasKey(p.NewSecret(aliasKey)), WithIntentRecovery(&recovery{}),
		WithProduct(ProductBinding{Product: product, Authority: auth, Schedule: sched, Meetings: meetingFactory{ext: product}})}
}

func TestConfigValidation(t *testing.T) {
	if _, err := New(validOpts()...); err != nil {
		t.Fatal(err)
	}
	auth, sched := roomtest.NewAuthority(c.EntryDecision{}), roomtest.NewSchedule(c.Schedule{})
	bad := map[string]Option{
		"duplicate product":   WithProduct(ProductBinding{Product: product, Authority: auth, Schedule: sched, Meetings: meetingFactory{ext: product}}),
		"factory of another":  WithProduct(ProductBinding{Product: "other", Authority: auth, Schedule: sched, Meetings: meetingFactory{ext: product}}),
		"no authority":        WithProduct(ProductBinding{Product: "other", Schedule: sched, Meetings: meetingFactory{ext: "other"}}),
		"bad product id":      WithProduct(ProductBinding{Product: "Other", Authority: auth, Schedule: sched, Meetings: meetingFactory{ext: "Other"}}),
		"short alias key":     WithAliasKey(p.NewSecret("short")),
		"no clock":            WithClock(nil),
		"no transport":        WithTransport("acct1", p.ModeTest, nil),
		"bad account":         WithTransport("bad account!", p.ModeTest, &countingTransport{}),
		"bad mode":            WithTransport("acct1", "staging", &countingTransport{}),
		"no recovery":         WithIntentRecovery(nil),
		"no sleep":            WithSleep(nil),
		"lifetime too short":  WithTokenLifetime(39 * time.Second),
		"lifetime too long":   WithTokenLifetime(p.MaxTokenLifetime + time.Second),
		"fractional lifetime": WithTokenLifetime(60*time.Second + time.Millisecond),
		"admission ttl":       WithAdmissionTTL(9 * time.Second),
		"presence ttl":        WithPresenceTTL(2 * time.Minute),
		"freshness":           WithPresenceFreshness(0),
		"claim ttl":           WithClaimTTL(time.Second),
		"poll":                WithPollInterval(10 * time.Second),
		"member status without a roster": WithProduct(ProductBinding{Product: "other", Authority: auth, Schedule: sched, Meetings: meetingFactory{ext: "other"},
			Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{}), ConsentMemberStatusVisible: true}),
		"member status without a disclosure": WithProduct(ProductBinding{Product: "other", Authority: auth, Schedule: sched, Meetings: meetingFactory{ext: "other"},
			Roster: roomtest.NewRoster(), ConsentMemberStatusVisible: true}),
	}
	for name, o := range bad {
		if _, err := New(append(validOpts(), o)...); !errors.Is(err, ErrInvalidConfig) {
			t.Error(name, err)
		}
	}
	if _, err := New(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
	ok := []Option{WithTokenLifetime(40 * time.Second), WithAdmissionTTL(5 * time.Minute), WithPresenceTTL(time.Second),
		WithPresenceFreshness(time.Minute), WithClaimTTL(2 * time.Minute), WithPollInterval(time.Millisecond)}
	if _, err := New(append(validOpts(), ok...)...); err != nil {
		t.Fatal(err)
	}
}

func TestCustomLifetimes(t *testing.T) {
	e := newEnv(t, WithTokenLifetime(120*time.Second), WithPresenceFreshness(5*time.Second))
	r := e.mustAdmit("u1", 1)
	if r.CredentialExpiresAt != e.clk.Now().Add(120*time.Second) {
		t.Fatal(r.CredentialExpiresAt)
	}
	e.mustAdmit("u1", 2)
	e.clk.Add(129 * time.Second)
	if r := e.enter("u1", 3); r.Reason != c.ReasonCheckingDevices || r.RetryAfter != DefaultReadbackInterval {
		t.Fatalf("%+v", r) // decidable at L + skew + F = 130 s (F = 5 s); the next readback in 5 s
	}
	e.clk.Add(time.Second + DefaultReadbackInterval)
	e.mustAdmit("u1", 4)
}

func TestSleepTimer(t *testing.T) {
	if err := sleepTimer(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepTimer(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestEarlier(t *testing.T) {
	a, b := tStart, tStart.Add(time.Second)
	if earlier(a, b) != a || earlier(b, a) != a {
		t.Fatal()
	}
}

// TestNoWallClock: the room packages read time only through the injected clock.
func TestNoWallClock(t *testing.T) {
	dirs := []string{".", "../contract4meetingus", "../contract4meetingus/roomtest"}
	for _, dir := range dirs {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal(dir, err)
		}
		for _, f := range append(files, "../api4meetingus/room_endpoints.go") {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			if bad := wallClockCalls(t, f); len(bad) > 0 {
				t.Errorf("%s uses %v", f, bad)
			}
		}
	}
	// the detector itself works
	tmp := filepath.Join(t.TempDir(), "x.go")
	_ = os.WriteFile(tmp, []byte("package x\nimport \"time\"\nvar _ = time.Now()\nvar _ = time.Since(time.Time{})\n"), 0o600)
	if len(wallClockCalls(t, tmp)) != 2 {
		t.Fatal("detector")
	}
}

func wallClockCalls(t *testing.T, file string) []string {
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && (sel.Sel.Name == "Now" || sel.Sel.Name == "Since" || sel.Sel.Name == "Until") {
				bad = append(bad, "time."+sel.Sel.Name)
			}
		}
		return true
	})
	return bad
}
