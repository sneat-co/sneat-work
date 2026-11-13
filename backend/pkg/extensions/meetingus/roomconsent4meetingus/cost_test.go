package roomconsent4meetingus

// Firestore cost of recording consent on today's storage layout, measured
// through dbcount (see feed4meetingus/cost_test.go for the room itself).
// Six people are in the call; the product's authority, schedule and
// disclosure are in-memory fakes, so their own reads are NOT included.

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dbcount"
)

func checkCost(t *testing.T, name string, got dbcount.Counts, want string) {
	t.Helper()
	t.Logf("%-36s %s", name, got)
	if got.String() != want {
		t.Errorf("%s:\n got  %s\n want %s", name, got, want)
	}
}

func TestConsentCosts(t *testing.T) {
	for _, sc := range []struct {
		scope            Scope
		yes, withdraw    Choice
		ask, one, all    string
		may, wd, mayStop string
	}{
		{ScopeCall, YesCall, WithdrawCall,
			"reads 30 {recordingConsentHolds:8 recordingConsentRequests:2 recordingConsents:8 recordingConsents/calls:8 rooms:2 rooms/epochs:2} writes 1 {recordingConsentRequests:1} tx 1/1",
			"reads 54 {recordingConsentHolds:15 recordingConsentRequests:3 recordingConsents:15 recordingConsents/calls:15 rooms:3 rooms/epochs:3} writes 4 {recordingConsents:1 recordingConsents/calls:1 recordingConsents/events:2} tx 1/1",
			"reads 270 {recordingConsentHolds:75 recordingConsentRequests:15 recordingConsents:75 recordingConsents/calls:75 rooms:15 rooms/epochs:15} writes 20 {recordingConsents:5 recordingConsents/calls:5 recordingConsents/events:10} tx 5/5",
			"reads 20 {recordingConsentHolds:6 recordingConsents:6 recordingConsents/calls:6 rooms:1 rooms/epochs:1} writes 0 {} tx 0/0",
			"reads 54 {recordingConsentHolds:15 recordingConsentRequests:3 recordingConsents:15 recordingConsents/calls:15 rooms:3 rooms/epochs:3} writes 3 {recordingConsents:1 recordingConsents/calls:1 recordingConsents/events:1} tx 1/1",
			"reads 20 {recordingConsentHolds:6 recordingConsents:6 recordingConsents/calls:6 rooms:1 rooms/epochs:1} writes 0 {} tx 0/0",
		},
		{ScopeSeries, YesSeries, WithdrawSeries,
			"reads 30 {recordingConsentHolds:8 recordingConsentRequests:2 recordingConsents:8 recordingConsents/calls:8 rooms:2 rooms/epochs:2} writes 1 {recordingConsentRequests:1} tx 1/1",
			"reads 54 {recordingConsentHolds:15 recordingConsentRequests:3 recordingConsents:15 recordingConsents/calls:15 rooms:3 rooms/epochs:3} writes 3 {recordingConsents:1 recordingConsents/events:2} tx 1/1",
			"reads 270 {recordingConsentHolds:75 recordingConsentRequests:15 recordingConsents:75 recordingConsents/calls:75 rooms:15 rooms/epochs:15} writes 15 {recordingConsents:5 recordingConsents/events:10} tx 5/5",
			"reads 20 {recordingConsentHolds:6 recordingConsents:6 recordingConsents/calls:6 rooms:1 rooms/epochs:1} writes 0 {} tx 0/0",
			"reads 54 {recordingConsentHolds:15 recordingConsentRequests:3 recordingConsents:15 recordingConsents/calls:15 rooms:3 rooms/epochs:3} writes 2 {recordingConsents:1 recordingConsents/events:1} tx 1/1",
			"reads 20 {recordingConsentHolds:6 recordingConsents:6 recordingConsents/calls:6 rooms:1 rooms/epochs:1} writes 0 {} tx 0/0",
		},
	} {
		t.Run(string(sc.scope), func(t *testing.T) {
			users := []string{"u1", "u2", "u3", "u4", "u5", "u6"}
			e := newEnv(t)
			e.inRoom(gateWith(users...))
			db := dbcount.New(e.db)
			e.ctx = facade.WithSneatDB(e.ctx, db)
			mayRecord := func() bool {
				var ok bool
				if err := db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
					var err error
					ok, _, _, err = e.cs.MayRecordNow(ctx, tx, loc, 1)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return ok
			}
			checkCost(t, "ask everyone", db.Measure(func() {
				if res := e.ask("u1", sc.scope); res.Outcome != OutcomeRequested {
					t.Fatal(res)
				}
			}), sc.ask)
			checkCost(t, "one answers yes (view + answer)", db.Measure(func() { e.answered("u2", sc.yes) }), sc.one)
			checkCost(t, "five more answer yes", db.Measure(func() {
				for _, u := range []string{"u1", "u3", "u4", "u5", "u6"} {
					e.answered(u, sc.yes)
				}
			}), sc.all)
			checkCost(t, "may record now (start check)", db.Measure(func() {
				if !mayRecord() {
					t.Fatal("everyone agreed, yet no recording")
				}
			}), sc.may)
			checkCost(t, "one withdraws mid-call", db.Measure(func() { e.answered("u4", sc.withdraw) }), sc.wd)
			checkCost(t, "may record now (after withdrawal)", db.Measure(func() {
				if mayRecord() {
					t.Fatal("recording allowed after a withdrawal")
				}
			}), sc.mayStop)
		})
	}
}
