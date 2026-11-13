package room4meetingus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func TestIdempotentByRequestID(t *testing.T) {
	e := newEnv(t)
	first := e.mustAdmit("u1", 1)
	again := e.enter("u1", 1)
	if again.Outcome != OutcomeAlreadyIssued || again.Credential.Reveal() != "" || e.tr.tokens.Load() != 1 || e.http.creates.Load() != 1 {
		t.Fatalf("%+v", again)
	}
	if g := e.gate(1); len(g.Credentials) != 1 || g.Credentials[0].AdmissionID != AttemptID("u1", rid(1)) {
		t.Fatal(g.Credentials)
	}
	// another user re-using the same request id gets their own attempt
	other := e.mustAdmit("u2", 1)
	if other.Credential.Reveal() == first.Credential.Reveal() || AttemptID("u1", rid(1)) == AttemptID("u2", rid(1)) {
		t.Fatal("shared attempt")
	}
}

func TestDuplicateInFlightRequest(t *testing.T) {
	e := newEnv(t)
	var dup EnterResult
	e.svc.hooks.afterTx1 = func() {
		e.svc.hooks.afterTx1 = nil
		dup = e.enter("u1", 1) // the same request while the first is between tx1 and tx2
	}
	e.mustAdmit("u1", 1)
	if dup.Outcome != OutcomeInProgress || dup.Admission != AdmissionPending || e.tr.tokens.Load() != 1 {
		t.Fatalf("%+v", dup)
	}
	// and while minting
	e2 := newEnv(t)
	e2.svc.hooks.afterTx2 = func() {
		e2.svc.hooks.afterTx2 = nil
		dup = e2.enter("u1", 1)
	}
	e2.mustAdmit("u1", 1)
	if dup.Outcome != OutcomeInProgress || dup.Admission != AdmissionMinting || e2.tr.tokens.Load() != 1 {
		t.Fatalf("%+v", dup)
	}
}

func concurrentFirstEntries(t *testing.T, n int) {
	e := newEnv(t)
	var wg sync.WaitGroup
	results := make([]EnterResult, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = e.enter(fmt.Sprintf("u%d", i), i)
		}(i)
	}
	wg.Wait()
	g := e.gate(1)
	for i, r := range results {
		if r.Outcome != OutcomeAdmitted || !strings.HasSuffix(r.RoomURL, "/"+g.RoomName) {
			t.Fatalf("%d: %+v", i, r)
		}
	}
	if e.fake.RoomCount() != 1 || e.http.creates.Load() != 1 || e.tr.ensures.Load() != 1 || len(g.Credentials) != n || len(g.Participants) != n {
		t.Fatalf("rooms=%d creates=%d ensures=%d creds=%d", e.fake.RoomCount(), e.http.creates.Load(), e.tr.ensures.Load(), len(g.Credentials))
	}
	// exactly one locator exists, for the stored name (losing tx1 attempts generated names that never committed)
	locators := map[string]bool{}
	for _, line := range strings.Split(e.db.writtenJSON(), "\n") {
		if doc, _, ok := strings.Cut(line, " "); ok && strings.Contains(doc, "/roomLocators/") {
			locators[doc] = true
		}
	}
	committed := 0
	for doc := range locators {
		var lr LocatorRecord
		id := doc[strings.LastIndex(doc, "/")+1:]
		if e.get(record.NewKeyWithParentAndID(LocatorKey("a", "b", "c").Parent(), "roomLocators", id), &lr) {
			committed++
			if lr.RoomName != g.RoomName {
				t.Fatal("locator for another name")
			}
		}
	}
	if committed != 1 {
		t.Fatal("locators:", committed)
	}
	aliases := map[string]bool{}
	for _, pe := range g.Participants {
		aliases[pe.Alias] = true
	}
	if len(aliases) != n {
		t.Fatal("alias reuse")
	}
}

func TestConcurrentFirstEntries(t *testing.T) {
	t.Run("two", func(t *testing.T) { concurrentFirstEntries(t, 2) })
	t.Run("eight", func(t *testing.T) { concurrentFirstEntries(t, 8) })
}

// pause runs one entry with a change applied between two transactions and
// checks nothing is revealed.
func TestPausesBetweenTransactions(t *testing.T) {
	type change struct {
		apply func(e *env)
		want  c.Reason
	}
	shortDecision := func(e *env) {
		calls := 0
		e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
			calls++
			d := allow(q.UserID, q.At)
			if calls == 1 {
				d.ValidUntil = q.At.Add(c.MinDecisionHorizon + time.Second)
			}
			return d, nil
		})
	}
	changes := map[string]change{
		"membership lost":    {func(e *env) { e.auth.Set(c.EntryDecision{Reason: c.ReasonNotFound}, nil) }, c.ReasonNotFound},
		"misconduct":         {func(e *env) { e.auth.Set(c.EntryDecision{Reason: c.ReasonRevokedMisconduct}, nil) }, c.ReasonRevokedMisconduct},
		"cancelled":          {schedMod(func(s *c.Schedule) { s.Cancelled = true }), c.ReasonCancelled},
		"moved":              {schedMod(func(s *c.Schedule) { s.OccurrenceRevision = "rev2" }), c.ReasonMoved},
		"deadline passed":    {func(e *env) { e.clk.Add(DefaultAdmissionTTL) }, c.ReasonAdmissionExpired},
		"valid-until passed": {func(e *env) { e.clk.Add(c.MinDecisionHorizon + 2*time.Second) }, c.ReasonDecisionExpired},
		"contact changed": {func(e *env) {
			e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
				d := allow(q.UserID, q.At)
				d.ContactID = "other"
				return d, nil
			})
		}, c.ReasonNotFound},
		"authority unavailable": {func(e *env) { e.auth.Set(c.EntryDecision{}, errors.New("down")) }, c.ReasonAuthorityUnavailable},
		"schedule unavailable":  {func(e *env) { e.sched.Set(c.Schedule{}, errors.New("down")) }, c.ReasonScheduleUnavailable},
		// C3 (F11): the product revokes the person between the transactions
		"revoked": {func(e *env) {
			if err := e.svc.Revoke(e.ctx, c.Revocation{Product: product, SpaceID: space, MeetingID: meetingID, UserID: "u1",
				Reason: c.ReasonRevokedMisconduct}); err != nil {
				e.t.Fatal(err)
			}
		}, c.ReasonRevokedMisconduct},
		// F11: the room's deadline passes between the transactions
		"room closed": {func(e *env) { e.clk.Set(tStart.Add(30 * time.Minute)) }, c.ReasonEnded},
	}
	for name, ch := range changes {
		for _, window := range []string{"tx1-tx2", "tx2-tx3"} {
			t.Run(window+"/"+name, func(t *testing.T) {
				e := newEnv(t, WithAdmissionTTL(2*time.Minute))
				if name == "valid-until passed" {
					shortDecision(e)
				}
				if name == "deadline passed" {
					e = newEnv(t)
				}
				hook := func() { ch.apply(e) }
				if window == "tx1-tx2" {
					e.svc.hooks.afterTx1 = hook
				} else {
					e.svc.hooks.afterMint = hook
				}
				res := e.enter("u1", 1)
				if res.Outcome != OutcomeRefused || res.Reason != ch.want || res.Credential.Reveal() != "" {
					t.Fatalf("%+v", res)
				}
				adm, att, g := e.admission("u1", 1), e.attempt("u1", 1), e.gate(1)
				if att.State != attemptStateFor(ch.want) || adm.State == AdmissionMinted || adm.State == AdmissionPending || adm.State == AdmissionMinting {
					t.Fatal(att, adm)
				}
				if window == "tx1-tx2" {
					if e.tr.tokens.Load() != 0 || len(g.Credentials) != 0 || len(g.OpenAdmissions) != 0 {
						t.Fatal("allocated", g)
					}
				} else if e.tr.tokens.Load() != 1 || len(g.Credentials) != 1 || g.Credentials[0].RetiredAt != nil {
					t.Fatal("the possibly-minted credential must stay counted", g.Credentials)
				}
			})
		}
	}
}

func TestTokenTooShortIsNotRevealed(t *testing.T) {
	e := newEnv(t)
	e.svc.hooks.afterMint = func() { e.clk.Add(31 * time.Second) } // 29 s left < 30 s
	if res := e.enter("u1", 1); res.Reason != c.ReasonTokenTooShort || res.Credential.Reveal() != "" ||
		e.admission("u1", 1).State != AdmissionExpired {
		t.Fatalf("%+v", res)
	}
	// 30 s left is enough
	e2 := newEnv(t)
	e2.svc.hooks.afterMint = func() { e2.clk.Add(30 * time.Second) }
	e2.mustAdmit("u1", 1)
}

func TestDeviceSlotsAndRetirement(t *testing.T) {
	e := newEnv(t)
	issued := e.clk.Now()
	a := e.mustAdmit("u1", 1)
	b := e.mustAdmit("u1", 2)
	g := e.gate(1)
	if g.Credentials[0].Slot != 1 || g.Credentials[1].Slot != 2 || e.tr.presences.Load() != 0 {
		t.Fatal(g.Credentials)
	}
	sa, err := e.fake.Join(g.RoomName, a.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.fake.Join(g.RoomName, b.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	// the third device: a readback SHOWS both slots connected: the policy too_many_devices
	if r := e.enter("u1", 3); r.Reason != c.ReasonTooManyDevices || r.Class != c.ClassPolicy || e.tr.presences.Load() != 1 {
		t.Fatalf("third device: %+v", r)
	}
	// within the readback interval the cached snapshot decides in tx1: no admission, no provider call
	if r := e.enter("u1", 4); r.Reason != c.ReasonTooManyDevices || e.has(AdmissionKey(loc, 1, AttemptID("u1", rid(4)))) ||
		e.tr.presences.Load() != 1 {
		t.Fatalf("%+v", r)
	}
	// device A leaves: its unexpired credential cannot be decided yet: the
	// retryable checking_devices, with the wait until it can (expiry+skew+F)
	_ = e.fake.Leave(sa)
	e.clk.Add(10 * time.Second)
	r := e.enter("u1", 5)
	if r.Reason != c.ReasonCheckingDevices || r.Class != c.ClassRetry || r.RetryAfter != reuseAfter-10*time.Second ||
		e.attempt("u1", 5).State != AttemptRefusedRetry || !e.attempt("u1", 5).ReviewExcluded {
		t.Fatalf("%+v", r)
	}
	// at expiry + skew + F one readback that leaves slot 1 out allocates it:
	// the old credential is SUPERSEDED, never retired on one readback (R2-M1)
	e.clk.Set(issued.Add(reuseAfter))
	e.mustAdmit("u1", 6)
	g = e.gate(1)
	old := g.Credentials[g.credentialOf(AttemptID("u1", rid(1)))]
	if e.admission("u1", 6).Slot != 1 || old.RetiredAt != nil || old.SupersededAt == nil || !old.SupersededAt.Equal(issued.Add(reuseAfter)) ||
		g.activeCredentials("u1") != 2 {
		t.Fatalf("%+v", g.Credentials)
	}
	// retirement needs a second readback ConfirmInterval later; b (shown) is never retired
	e.clk.Add(DefaultConfirmInterval - time.Second)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	e.clk.Add(DefaultReadbackInterval) // the next readback (a cached one confirms nothing new)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if l, ok := e.logged("u1", 1); !ok || l.RetiredBy != retiredReadback || l.SupersededAt == nil {
		t.Fatal(l, ok)
	}
	if _, ok := e.logged("u1", 2); ok {
		t.Fatal("a connected credential retired")
	}
	// a recorded open connection: the slot is allocated on one readback, the
	// marker stays (safety set) until a second readback confirms it gone
	e2 := newEnv(t)
	e2.mustAdmit("u1", 1)
	g2 := e2.gate(1)
	joined := e2.clk.Now()
	alias := g2.Credentials[0].Alias
	e2.put(ConnectionsKey(loc, 1, alias), &ConnectionsRecord{Epoch: 1, Alias: alias, Sessions: []SessionFact{{SessionID: "s1", Slot: 1,
		SlotMax: 1, JoinAt: &joined, JoinAtMax: &joined, JoinReceivedAt: &joined, Joins: 1}}})
	g2.Connections = []ConnectionEntry{{SessionID: "s1", Alias: alias, Slot: 1, JoinedAt: joined}}
	e2.put(EpochKey(loc, 1), &g2)
	e2.clk.Add(reuseAfter)
	if n, err := e2.svc.RetireCredentials(e2.ctx, loc, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	e2.mustAdmit("u1", 2) // slot 2
	// R2-m1: the snapshot RetireCredentials took is reused, not a throttle
	calls := e2.tr.presences.Load()
	if r := e2.mustAdmit("u1", 3); e2.admission("u1", 3).Slot != 1 || r.Outcome != OutcomeAdmitted || e2.tr.presences.Load() != calls {
		t.Fatalf("%+v", r)
	}
	if g := e2.gate(1); len(g.Connections) != 1 || g.Credentials[0].SupersededAt == nil || g.Credentials[0].RetiredAt != nil {
		t.Fatalf("%+v %+v", g.Connections, g.Credentials)
	}
	e2.clk.Add(DefaultConfirmInterval)
	if n, err := e2.svc.RetireCredentials(e2.ctx, loc, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if g := e2.gate(1); len(g.Connections) != 0 {
		t.Fatalf("%+v", g.Connections)
	}
	// a failed readback retires nothing
	e2.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
	e2.clk.Add(reuseAfter)
	if n, err := e2.svc.RetireCredentials(e2.ctx, loc, 1); n != 0 || err == nil {
		t.Fatal(n, err)
	}
}

func TestRetireCredentialsInputs(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.RetireCredentials(e.ctx, Location{}, 1); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := e.svc.RetireCredentials(e.ctx, loc, 0); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := e.svc.RetireCredentials(e.ctx, loc, 1); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
	e.mustAdmit("u1", 1)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 0 || err != nil || e.tr.presences.Load() != 0 {
		t.Fatal("nothing is due, no readback", n, err)
	}
	// the gate disappears between the readback and the write
	e.clk.Add(2 * time.Minute)
	e.tr.presenceHook = func() { e.deleteDoc(EpochKey(loc, 1)) }
	if _, err := e.svc.RetireCredentials(e.ctx, loc, 1); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
}

func fixedNames(n int) *bytes.Reader { return bytes.NewReader(make([]byte, 30*n)) }

func TestProviderFaults(t *testing.T) {
	t.Run("conflict after apply reads back", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 409, Apply: true})
		e.mustAdmit("u1", 1)
		if e.fake.RoomCount() != 1 {
			t.Fatal("rooms")
		}
	})
	t.Run("lost response reads back", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Drop: true})
		e.mustAdmit("u1", 1)
		if e.fake.RoomCount() != 1 {
			t.Fatal("rooms")
		}
	})
	t.Run("429 is not applied, next entry creates under the same name", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 429, RetryAfter: 3})
		r := e.enter("u1", 1)
		g := e.gate(1)
		if r.Reason != c.ReasonProviderUnavailable || r.Class != c.ClassService || g.Provider.State != ProviderNone ||
			e.fake.RoomCount() != 0 || e.attempt("u1", 1).State != AttemptRefusedService || e.admission("u1", 1).State != AdmissionFailed {
			t.Fatalf("%+v %+v", r, g.Provider)
		}
		e.mustAdmit("u2", 2)
		if g2 := e.gate(1); g2.RoomName != g.RoomName || e.fake.RoomCount() != 1 || g2.Provider.Attempts != 2 {
			t.Fatal("second name or room", g2.Provider)
		}
	})
	t.Run("5xx unknown outcome, then readback under the same name", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 503}, dailyfake.Fault{Status: 503})
		r := e.enter("u1", 1)
		g := e.gate(1)
		if r.Reason != c.ReasonProviderUnavailable || g.Provider.State != ProviderUnknown || e.fake.RoomCount() != 0 {
			t.Fatalf("%+v %+v", r, g.Provider)
		}
		e.mustAdmit("u1", 2)
		if g2 := e.gate(1); g2.RoomName != g.RoomName || e.fake.RoomCount() != 1 {
			t.Fatal("second name")
		}
	})
	t.Run("a different room under the name fails the epoch closed", func(t *testing.T) {
		e := newEnv(t)
		e.svc.entropy = fixedNames(1)
		name, _ := p.GroupRoomName(p.ModeTest, fixedNames(1))
		if _, err := e.tr.Transport.EnsureRoom(context.Background(), name, p.GroupProfile(tStart.Add(2*time.Hour))); err != nil {
			t.Fatal(err)
		}
		if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || e.gate(1).Provider.State != ProviderFailed {
			t.Fatalf("%+v", r)
		}
		if r := e.enter("u2", 2); r.Reason != c.ReasonProviderUnavailable || e.tr.ensures.Load() != 1 {
			t.Fatalf("failed epoch re-ensured: %+v", r)
		}
	})
	t.Run("token 429 is definite: credential retired, slot free", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Status: 429})
		if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || r.Credential.Reveal() != "" {
			t.Fatalf("%+v", r)
		}
		if l, ok := e.logged("u1", 1); !ok || l.RetiredBy != retiredNotIssued || e.admission("u1", 1).State != AdmissionFailed ||
			len(e.gate(1).Credentials) != 0 {
			t.Fatal(l, e.gate(1).Credentials)
		}
		e.mustAdmit("u1", 2)
		if g := e.gate(1); g.Credentials[0].Slot != 1 {
			t.Fatal("slot not reused after a definite refusal")
		}
	})
	t.Run("token lost response: credential stays counted", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Drop: true})
		if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable {
			t.Fatalf("%+v", r)
		}
		if g := e.gate(1); g.Credentials[0].RetiredAt != nil {
			t.Fatal("possibly-minted credential retired")
		}
		e.mustAdmit("u1", 2)                                            // slot 2
		if r := e.enter("u1", 3); r.Reason != c.ReasonCheckingDevices { // nothing shown, nothing decidable yet
			t.Fatalf("%+v", r)
		}
	})
	t.Run("token 5xx is unknown", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Status: 503})
		e.enter("u1", 1)
		if g := e.gate(1); g.Credentials[0].RetiredAt != nil {
			t.Fatal("retired")
		}
	})
	t.Run("token expiry before not-before is refused locally", func(t *testing.T) {
		e := newEnv(t)
		e.svc.hooks.afterTx2 = func() { e.clk.Add(2 * time.Minute) }
		if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable {
			t.Fatalf("%+v", r)
		}
		if r, ok := e.logged("u1", 1); !ok || r.RetiredBy != retiredNotIssued {
			t.Fatalf("%+v", r)
		}
	})
}

func TestCredentialNeverLeaks(t *testing.T) {
	e := newEnv(t)
	res := e.mustAdmit("u1", 1)
	tok := res.Credential.Reveal()
	b, _ := json.Marshal(res)
	for _, s := range []string{fmt.Sprintf("%v", res), fmt.Sprintf("%+v", res), fmt.Sprintf("%#v", res), fmt.Sprint(res.Credential),
		string(b), e.db.writtenJSON(), logs.all()} {
		if strings.Contains(s, tok) {
			t.Fatalf("credential leaked: %s", s)
		}
	}
	// failing paths carry no credential either
	e.fake.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Drop: true})
	if r := e.enter("u1", 2); r.Credential.Reveal() != "" || strings.Contains(logs.all(), "fake-token") {
		t.Fatal(r)
	}
}

func TestIntentWriteFailure(t *testing.T) {
	e := newEnv(t)
	e.db.failRW = func(n int) error {
		if n == 1 {
			return errors.New("storage down")
		}
		return nil
	}
	_, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
	if !errors.Is(err, ErrServiceUnavailable) || len(e.rec.calls) != 1 || e.rec.calls[0].MeetingID != meetingID ||
		e.rec.calls[0].AttemptID != AttemptID("u1", rid(1)) || !e.rec.calls[0].At.Equal(e.clk.Now()) || len(e.auth.Queries()) != 0 {
		t.Fatal(err, e.rec.calls)
	}
	if !strings.Contains(logs.all(), "entry intent not persisted") || !strings.Contains(logs.all(), "session="+meetingID) {
		t.Fatal("no ERROR log with the session id")
	}
	e.assertNothingAllocated()
	// the recovery hook failing too is logged as the accepted residual risk
	e.rec.err = errors.New("queue down")
	e.db.failRW = func(int) error { return errors.New("storage down") }
	if _, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(2), Role: c.RoleParticipant}); !errors.Is(err, ErrServiceUnavailable) ||
		!strings.Contains(logs.all(), "intent recovery not enqueued") {
		t.Fatal(err)
	}
}

func TestStorageFailuresAfterTheIntent(t *testing.T) {
	// tx1 fails: the refusal is recorded on the intent
	e := newEnv(t)
	e.db.failRW = func(n int) error {
		if n == 2 {
			return errors.New("storage down")
		}
		return nil
	}
	if r := e.enter("u1", 1); r.Reason != c.ReasonStorageUnavailable || e.attempt("u1", 1).State != AttemptRefusedService {
		t.Fatalf("%+v", r)
	}
	// and if recording the refusal fails too, the intent stays `received` (forces review)
	e2 := newEnv(t)
	e2.db.failRW = func(n int) error {
		if n >= 2 {
			return errors.New("storage down")
		}
		return nil
	}
	if r := e2.enter("u1", 1); r.Reason != c.ReasonStorageUnavailable || e2.attempt("u1", 1).State != AttemptReceived ||
		!strings.Contains(logs.all(), "refusal not recorded") {
		t.Fatalf("%+v", r)
	}
	// abandon failing is logged; the attempt stays received
	e3 := newEnv(t)
	e3.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 429})
	e3.svc.hooks.afterTx1 = func() {
		e3.db.failRW = func(n int) error {
			if n >= 5 { // claim and ensure-result succeed, abandon fails
				return errors.New("storage down")
			}
			return nil
		}
	}
	if r := e3.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || e3.attempt("u1", 1).State != AttemptReceived ||
		!strings.Contains(logs.all(), "abandoned admission not recorded") {
		t.Fatalf("%+v", r)
	}
}

func (e *env) deleteDoc(key *record.Key) {
	e.t.Helper()
	if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, key)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) editGate(f func(g *GateRecord)) {
	g := e.gate(1)
	f(&g)
	e.put(EpochKey(loc, 1), &g)
}

func (e *env) editAdmission(uid string, n int, f func(a *AdmissionRecord)) {
	a := e.admission(uid, n)
	f(&a)
	e.put(AdmissionKey(loc, 1, a.ID), &a)
}

func TestInconsistentStorageFailsClosed(t *testing.T) {
	cases := map[string]struct {
		setup func(e *env)
		want  c.Reason
	}{
		"entropy failure": {func(e *env) { e.svc.entropy = bytes.NewReader(nil) }, c.ReasonProviderUnavailable},
		"locator collision": {func(e *env) {
			e.svc.entropy = fixedNames(1)
			name, _ := p.GroupRoomName(p.ModeTest, fixedNames(1))
			e.put(LocatorKey("acct1", "test", name), &LocatorRecord{RoomName: name})
		}, c.ReasonStorageUnavailable},
		"room without gate": {func(e *env) { e.put(RoomKey(loc), &RoomRecord{CurrentEpoch: 1}) }, c.ReasonStorageUnavailable},
		"gate deleted before the claim": {func(e *env) {
			e.svc.hooks.afterTx1 = func() { e.deleteDoc(EpochKey(loc, 1)) }
		}, c.ReasonStorageUnavailable},
		"gate deleted during ensure": {func(e *env) {
			e.tr.ensureHook = func() { e.deleteDoc(EpochKey(loc, 1)) }
		}, c.ReasonStorageUnavailable},
		"admission deleted before tx2": {func(e *env) {
			e.svc.hooks.afterProvider = func() { e.deleteDoc(AdmissionKey(loc, 1, AttemptID("u1", rid(1)))) }
		}, c.ReasonStorageUnavailable},
		"admission deleted before tx3": {func(e *env) {
			e.svc.hooks.afterMint = func() { e.deleteDoc(AdmissionKey(loc, 1, AttemptID("u1", rid(1)))) }
		}, c.ReasonStorageUnavailable},
		"alias collision": {func(e *env) {
			e.svc.hooks.afterProvider = func() {
				e.editGate(func(g *GateRecord) {
					a, _ := p.NewAlias(p.NewSecret(aliasKey), g.RoomName, "1:u1")
					g.Participants = append(g.Participants, ParticipantEntry{UserID: "intruder", Alias: a.String()})
				})
			}
		}, c.ReasonStorageUnavailable},
		"corrupt room name": {func(e *env) {
			e.svc.hooks.afterProvider = func() { e.editGate(func(g *GateRecord) { g.RoomName = "bad" }) }
		}, c.ReasonStorageUnavailable},
		"credential vanished before tx3": {func(e *env) {
			e.svc.hooks.afterMint = func() { e.editGate(func(g *GateRecord) { g.Credentials = nil }) }
		}, c.ReasonStorageUnavailable},
		"credential retired before tx3": {func(e *env) {
			e.svc.hooks.afterMint = func() {
				e.editGate(func(g *GateRecord) { t := e.clk.Now(); g.Credentials[0].RetiredAt = &t })
			}
		}, c.ReasonStorageUnavailable},
		"gate closed before tx2": {func(e *env) {
			e.svc.hooks.afterProvider = func() { e.editGate(func(g *GateRecord) { g.State = GateClosed }) }
		}, c.ReasonEnded},
		"provider failed before tx3": {func(e *env) {
			e.svc.hooks.afterMint = func() { e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed }) }
		}, c.ReasonProviderUnavailable},
		"provider failed during the wait": {func(e *env) {
			e.svc.hooks.afterTx1 = func() { e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed }) }
		}, c.ReasonProviderUnavailable},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			tc.setup(e)
			if r := e.enter("u1", 1); r.Outcome != OutcomeRefused || r.Reason != tc.want || r.Credential.Reveal() != "" {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestStateChangedUnderTheEntry(t *testing.T) {
	// admission no longer pending at tx2 / minting at tx3: reported, not advanced
	e := newEnv(t)
	e.svc.hooks.afterProvider = func() {
		e.editAdmission("u1", 1, func(a *AdmissionRecord) { a.State = AdmissionHeld })
	}
	if r := e.enter("u1", 1); r.Outcome != OutcomeInProgress || r.Admission != AdmissionHeld || e.tr.tokens.Load() != 0 {
		t.Fatalf("%+v", r)
	}
	e2 := newEnv(t)
	e2.svc.hooks.afterMint = func() {
		e2.editAdmission("u1", 1, func(a *AdmissionRecord) { a.State, a.Reason = AdmissionRevoked, c.ReasonRevokedMisconduct })
	}
	if r := e2.enter("u1", 1); r.Outcome != OutcomeRefused || r.Reason != c.ReasonRevokedMisconduct || r.Credential.Reveal() != "" {
		t.Fatalf("%+v", r)
	}
	// abandon on an admission someone else already settled only records the attempt
	e3 := newEnv(t)
	e3.svc.hooks.afterMint = func() {
		e3.editAdmission("u1", 1, func(a *AdmissionRecord) { a.State = AdmissionRevoked })
		e3.auth.Set(c.EntryDecision{}, errors.New("down"))
	}
	if r := e3.enter("u1", 1); r.Reason != c.ReasonAuthorityUnavailable || e3.admission("u1", 1).State != AdmissionRevoked ||
		e3.attempt("u1", 1).State != AttemptRefusedService {
		t.Fatalf("%+v", r)
	}
}

func TestJoinEpochRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(g *GateRecord, e *env)
		want c.Reason
	}{
		"closed epoch":         {func(g *GateRecord, _ *env) { g.State = GateClosed }, c.ReasonEnded},
		"failed provider room": {func(g *GateRecord, _ *env) { g.Provider.State = ProviderFailed }, c.ReasonProviderUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.mustAdmit("u1", 1)
			e.editGate(func(g *GateRecord) { tc.edit(g, e) })
			if r := e.enter("u2", 2); r.Reason != tc.want || e.attempt("u2", 2).State != attemptStateFor(tc.want) {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestProviderClaim(t *testing.T) {
	t.Run("an expired claim is taken over under the same name", func(t *testing.T) {
		e := newEnv(t)
		e.svc.hooks.afterTx1 = func() {
			e.editGate(func(g *GateRecord) {
				g.Provider = ProviderRecord{State: ProviderCreating, ClaimID: "gone", ClaimUntil: e.clk.Now()}
			})
		}
		e.mustAdmit("u1", 1)
	})
	t.Run("a live foreign claim is waited for until polls run out", func(t *testing.T) {
		e := newEnv(t, WithClaimTTL(5*time.Second), WithPollInterval(5*time.Second), WithSleep(func(context.Context, time.Duration) error { return nil }))
		e.svc.hooks.afterTx1 = func() {
			e.editGate(func(g *GateRecord) {
				g.Provider = ProviderRecord{State: ProviderCreating, ClaimID: "other", ClaimUntil: e.clk.Now().Add(time.Hour)}
			})
		}
		if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || e.tr.ensures.Load() != 0 {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("a cancelled wait gives up", func(t *testing.T) {
		e := newEnv(t, WithSleep(func(context.Context, time.Duration) error { return context.Canceled }))
		e.svc.hooks.afterTx1 = func() {
			e.editGate(func(g *GateRecord) {
				g.Provider = ProviderRecord{State: ProviderCreating, ClaimID: "other", ClaimUntil: e.clk.Now().Add(time.Hour)}
			})
		}
		if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("a failed ensure never overwrites a claim taken over meanwhile", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 429})
		e.tr.ensureHook = func() {
			e.editGate(func(g *GateRecord) { g.Provider.ClaimID = "other" })
		}
		if r := e.enter("u1", 1); r.Reason != c.ReasonProviderUnavailable || e.gate(1).Provider.ClaimID != "other" ||
			e.gate(1).Provider.State != ProviderCreating {
			t.Fatalf("%+v %+v", r, e.gate(1).Provider)
		}
	})
	t.Run("a ready room found by another entrant is used", func(t *testing.T) {
		e := newEnv(t)
		e.tr.ensureHook = func() {
			e.editGate(func(g *GateRecord) {
				g.Provider = ProviderRecord{State: ProviderReady, URL: "https://fake.daily.test/" + g.RoomName}
			})
		}
		e.mustAdmit("u1", 1)
	})
	t.Run("a successful ensure completes even after a takeover", func(t *testing.T) {
		e := newEnv(t)
		e.tr.ensureHook = func() { e.editGate(func(g *GateRecord) { g.Provider.ClaimID = "other" }) }
		e.mustAdmit("u1", 1)
	})
}

func TestProgressMapping(t *testing.T) {
	for st, want := range map[AdmissionState]Outcome{AdmissionPending: OutcomeInProgress, AdmissionMinting: OutcomeInProgress,
		AdmissionHeld: OutcomeInProgress, AdmissionMinted: OutcomeAlreadyIssued, AdmissionJoined: OutcomeAlreadyIssued,
		AdmissionExpired: OutcomeRefused, AdmissionRevoked: OutcomeRefused, AdmissionRefused: OutcomeRefused, AdmissionFailed: OutcomeRefused} {
		if r := progress(AdmissionRecord{State: st, Reason: c.ReasonNotFound}); r.Outcome != want || r.Admission != st {
			t.Error(st, r)
		}
	}
	for r, want := range map[c.Reason]AdmissionState{c.ReasonAdmissionExpired: AdmissionExpired, c.ReasonTooManyDevices: AdmissionRefused,
		c.ReasonMoved: AdmissionRevoked, c.ReasonStorageUnavailable: AdmissionFailed} {
		if got := admissionStateFor(r); got != want {
			t.Error(r, got)
		}
	}
	for err, want := range map[error]c.Reason{errAuthority: c.ReasonAuthorityUnavailable, errSchedule: c.ReasonScheduleUnavailable,
		errProvider: c.ReasonProviderUnavailable, errStorage: c.ReasonStorageUnavailable, errors.New("x"): c.ReasonStorageUnavailable} {
		if got := serviceReason(err); got != want {
			t.Error(err, got)
		}
	}
}
