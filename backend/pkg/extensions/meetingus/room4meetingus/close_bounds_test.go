package room4meetingus

import (
	"fmt"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
)

// Review minor 4: a close retires at most maxCloseRetires credentials per
// transaction (each is a credentialLog write; Firestore allows 500), then
// finishes on the next sweep.
func TestCloseRetiresInBoundedTransactions(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.editGate(func(g *GateRecord) {
		for i := range maxCloseRetires + 50 {
			g.Credentials = append(g.Credentials, CredentialEntry{AdmissionID: fmt.Sprintf("u9~bulk-%04d", i), UserID: "u9",
				Slot: 1, PlannedAt: tStart, PlannedExpiry: tStart.Add(time.Minute)})
		}
	})
	e.clk.Set(tStart.Add(30 * time.Minute))
	e.tick()
	g := e.gate(1)
	live := 0
	for _, cr := range g.Credentials {
		live += btoi(cr.RetiredAt == nil)
	}
	if g.State != GateClosing || live == 0 || live > 51 || g.Cleanup.GoneAt == nil {
		t.Fatalf("%s live=%d %+v", g.State, live, g.Cleanup)
	}
	// review 2 minor 5: the next batch makes no provider call again
	calls := e.tr.providerCalls()
	e.clk.Add(time.Second)
	e.tick()
	e.assertClosed(1, CloseEnded)
	if e.tr.providerCalls() != calls {
		t.Fatal("provider cleanup repeated", e.tr.providerCalls()-calls)
	}
}

// Review minor 6: a create with an unknown outcome keeps its claim; a
// closing epoch deletes only after it, as for a creation under way.
func TestCleanupWaitsForAnUnknownCreate(t *testing.T) {
	g := &GateRecord{State: GateClosing, Cleanup: &CleanupRecord{NextAt: tStart},
		Provider: ProviderRecord{State: ProviderUnknown, ClaimUntil: tStart.Add(20 * time.Second)}}
	cf := config{}
	if at := g.dueAt(tStart, &cf); !at.Equal(tStart.Add(20 * time.Second)) {
		t.Fatal(at)
	}
	e := newEnv(t)
	e.clk.Set(tStart)
	e.fake.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 503})
	e.fake.Inject("GET", "/v1/rooms/", dailyfake.Fault{Status: 503}, dailyfake.Fault{Status: 503})
	e.enter("u1", 1)
	if g := e.gate(1); g.Provider.State != ProviderUnknown || g.Provider.ClaimUntil.IsZero() {
		t.Fatalf("%+v", g.Provider)
	}
}

// Review minor 7: an epoch whose room belongs to another provider account
// or mode gets no provider step (a 404 from this account proves nothing):
// it stays closing, logged, until the configuration is fixed.
func TestCleanupRefusesAnotherAccount(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.editGate(func(g *GateRecord) { g.Account = "other" })
	calls := e.tr.providerCalls()
	e.clk.Set(tStart.Add(21 * time.Minute))
	if r := e.tick(); r.Failures != 1 || r.AccountMismatch != 1 || e.tr.providerCalls() != calls {
		t.Fatalf("%+v", r)
	}
	// review 2 minor 4: no entry mints a token for a room of another account
	tokens := e.tr.tokens.Load()
	if r := e.enter("u1", 7); r.Reason != c.ReasonProviderUnavailable || e.tr.tokens.Load() != tokens || e.tr.providerCalls() != calls {
		t.Fatalf("%+v", r)
	}
	e.clk.Set(tStart.Add(30 * time.Minute))
	e.tick()
	if r := e.tick(); r.AccountMismatch != 0 { // backing off: not swept again yet
		t.Fatalf("%+v", r)
	}
	if g := e.gate(1); g.State != GateClosing || g.Cleanup == nil || g.Cleanup.LastFailure != "account_mismatch" || e.tr.providerCalls() != calls {
		t.Fatalf("%+v", g.Cleanup)
	}
}

func TestFinishCloseSkipsRetired(t *testing.T) {
	at := tStart
	g := &GateRecord{State: GateClosing, Credentials: []CredentialEntry{{AdmissionID: "a", RetiredAt: &at, RetiredBy: "leave"}, {AdmissionID: "b"}}}
	if !g.finishClose(tStart) || g.State != GateClosed || g.Credentials[0].RetiredBy != "leave" || g.Credentials[1].RetiredBy != retiredRoomClosed {
		t.Fatalf("%+v", g)
	}
}

// The tx2/tx3 fence: a gate whose account changed after tx1 mints nothing.
func TestEntryFenceRefusesAnotherAccount(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	tokens := e.tr.tokens.Load()
	e.svc.hooks.afterTx1 = func() { e.editGate(func(g *GateRecord) { g.Mode = "live" }) }
	if r := e.enter("u2", 2); r.Reason != c.ReasonProviderUnavailable || e.tr.tokens.Load() != tokens {
		t.Fatalf("%+v", r)
	}
}
