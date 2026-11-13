package feed4meetingus

// Regression tests for the feed-review carry-overs of F16b (2026-11-13).

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// m1: a scheduled retry that fires within TokenSkew before its due time is
// the retry itself: it processes (the chain never ends on it) and asks for
// the NEXT due time, never again for its own key. A run earlier than that is
// still an early no-op.
func TestReview4RetryFiringWithinSkewIsDue(t *testing.T) {
	for _, early := range []time.Duration{time.Second, provider4meetingus.TokenSkew} {
		e := newEnv(t)
		retry := &recordingRetry{}
		e.feed.cf.Retry = retry
		e.admitted("u1", 1)
		r := e.deliver(e.signed(join("x", "grpt-"+strings.Repeat("Q", 40), e.userID("u1", 1), "s", e.clk.Now()).body()))
		due := *e.inbox(r.EventID).NextAttemptAt
		e.clk.Add(due.Sub(e.clk.Now()) - provider4meetingus.TokenSkew - time.Second) // outside the skew: early, nothing happens
		if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateUnmatched || e.inbox(r.EventID).Attempts != 1 {
			t.Fatal(st, err)
		}
		e.clk.Add(provider4meetingus.TokenSkew + time.Second - early) // now due - early
		if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateUnmatched {
			t.Fatal(st, err)
		}
		ev := e.inbox(r.EventID)
		calls := retry.all()
		if ev.Attempts != 2 || !ev.NextAttemptAt.After(due) || !ev.ScheduledFor.Equal(*ev.NextAttemptAt) || len(calls) != 2 ||
			calls[0] == calls[1] || calls[1] != r.EventID+"@"+ev.NextAttemptAt.UTC().Format(time.RFC3339) {
			t.Fatalf("early %v: attempts %d next %v sched %v calls %v", early, ev.Attempts, ev.NextAttemptAt, ev.ScheduledFor, calls)
		}
	}
}

// m1: the schedule record treats a retry recorded within TokenSkew of now as
// fired (this very run), so the next due time is asked for.
func TestReview4ScheduleRecordWithinSkew(t *testing.T) {
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	due := now.Add(time.Hour)
	for _, tc := range []struct {
		rec   time.Time
		sched bool
	}{{now.Add(provider4meetingus.TokenSkew), true}, {now.Add(provider4meetingus.TokenSkew + time.Nanosecond), false}} {
		rec := tc.rec
		ev := &InboxRecord{ScheduledFor: &rec}
		if got := ev.schedule(due, now); (got != nil) != tc.sched {
			t.Fatal(tc.rec, got)
		}
	}
}

// FactsIn reads through the caller's transaction and gives the facts
// ConnectionFacts gives at the same instant; an unknown epoch is
// ErrUnknownEpoch.
func TestReview4FactsInCallerTx(t *testing.T) {
	e := newEnv(t)
	res := e.admitted("u1", 1)
	if _, err := e.fake.Join(e.roomName(), res.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	e.deliverAll()
	want, err := e.feed.ConnectionFacts(e.ctx, loc, 1)
	if err != nil {
		t.Fatal(err)
	}
	db, _ := facade.GetSneatDB(e.ctx)
	err = db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		got, err := e.feed.FactsIn(ctx, tx, loc, 1, e.clk.Now())
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v %v\nwant %+v", got, err, want)
		}
		if _, err := e.feed.FactsIn(ctx, tx, loc, 2, e.clk.Now()); !errors.Is(err, ErrUnknownEpoch) {
			t.Fatal(err)
		}
		gate := room4meetingus.GateRecord{}
		if err := tx.Get(ctx, record.NewRecordWithData(room4meetingus.EpochKey(loc, 1), &gate)); err != nil {
			t.Fatal(err)
		}
		if got, err := e.feed.FactsOf(ctx, tx, loc, 1, gate, e.clk.Now()); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("FactsOf: %+v %v", got, err) // the gate is passed in (PR 79 m6)
		}
		if _, err := e.feed.FactsOf(ctx, failGetTx{tx}, loc, 1, gate, e.clk.Now()); !errors.Is(err, errFault) {
			t.Fatal(err)
		}
		for contact, want := range want.Intervals { // R2-m2: one contact's documents only
			got, err := ContactIntervals(ctx, tx, loc, 1, gate, contact)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("ContactIntervals(%s) = %+v %v, want %+v", contact, got, err, want)
			}
		}
		if got, err := ContactIntervals(ctx, tx, loc, 1, gate, "c-nobody"); err != nil || got != nil {
			t.Fatal(got, err)
		}
		if _, err := ContactIntervals(ctx, failGetTx{tx}, loc, 1, gate, "c-u1"); !errors.Is(err, errFault) {
			t.Fatal(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type failGetTx struct{ dal.ReadTransaction }

func (failGetTx) GetMulti(context.Context, []record.Record) error { return errFault }
