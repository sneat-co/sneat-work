package feed4meetingus

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func TestPresenceHintAfterCommittedJoinAndLeave(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	room, user, now := e.roomName(), e.userID("u1", 1), e.clk.Now()
	want := c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}
	calls := 0
	var wantID string
	e.feed.cf.OnPresenceChanged = func(_ context.Context, got c.Subject, epoch int) {
		calls++
		if got != want || epoch != 1 {
			t.Fatalf("hint = %+v epoch %d, want %+v epoch 1", got, epoch, want)
		}
		if got := e.inbox(wantID); got.State != StateProcessed || got.Pending {
			t.Fatalf("observer ran before the inbox commit: %+v", got)
		}
	}

	joinEvent := join("presence-join", room, user, "session-1", now)
	if _, err := e.feed.Ingest(e.ctx, joinEvent.body(), http.Header{}); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("unsigned ingest: %v", err)
	}
	for _, ev := range []evSpec{joinEvent, leave("presence-leave", room, user, "session-1", now, time.Minute)} {
		body := ev.body()
		wantID = inboxID(account, ev.id, canonicalBody(body))
		before := calls
		if result := e.deliver(e.signed(body)); result.State != StateProcessed || calls != before+1 {
			t.Fatalf("delivery: %+v, hints=%d", result, calls-before)
		}
		if result := e.deliver(e.signed(body)); result.Outcome != OutcomeDuplicate || calls != before+1 {
			t.Fatalf("duplicate: %+v, hints=%d", result, calls-before)
		}
		if state, err := e.feed.Process(e.ctx, wantID); err != nil || state != StateProcessed || calls != before+1 {
			t.Fatalf("reprocessing: %s %v, hints=%d", state, err, calls-before)
		}
	}
	if result := e.deliver(e.signed(join("malformed", room, user, "", now).body())); result.State != StateMalformed || calls != 2 {
		t.Fatalf("malformed delivery: %+v, hints=%d", result, calls)
	}
}

var errDiscardedPresenceAttempt = errors.New("discarded presence transaction")

// presenceRetryDB rolls back a successful worker attempt, then optionally
// runs it again against the committed database, like a retried transaction.
type presenceRetryDB struct {
	dal.DB
	beforeRetry func()
}

func (d presenceRetryDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	err := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := worker(ctx, tx); err != nil {
			return err
		}
		return errDiscardedPresenceAttempt
	}, opts...)
	if !errors.Is(err, errDiscardedPresenceAttempt) || d.beforeRetry == nil {
		return err
	}
	d.beforeRetry()
	return d.DB.RunReadwriteTransaction(ctx, worker, opts...)
}

func TestPresenceHintUsesOnlyFinalCommittedAttempt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		retry    bool
		competed bool
	}{
		{name: "rollback without commit"},
		{name: "retry applies once", retry: true},
		{name: "retry finds another processing commit", retry: true, competed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.admitted("u1", 1)
			room, user := e.roomName(), e.userID("u1", 1)
			key := room4meetingus.LocatorKey(account, string(p.ModeTest), room)
			var locator room4meetingus.LocatorRecord
			if !e.get(key, &locator) {
				t.Fatal("missing fixture locator")
			}
			unmatched := locator
			unmatched.RoomName = ""
			e.put(key, &unmatched)

			calls := 0
			e.feed.cf.OnPresenceChanged = func(context.Context, c.Subject, int) { calls++ }
			result := e.deliver(e.signed(join("retry", room, user, "session-1", e.clk.Now()).body()))
			if result.State != StateUnmatched || calls != 0 {
				t.Fatalf("unmatched: %+v, hints=%d", result, calls)
			}
			e.put(key, &locator)
			e.clk.Add(firstRetry)
			retryLog := &recordingRetry{}
			e.feed.cf.Retry = retryLog
			db := presenceRetryDB{DB: e.db}
			if tc.retry {
				db.beforeRetry = func() {
					if calls != 0 || e.inbox(result.EventID).State != StateUnmatched {
						t.Fatalf("discarded attempt escaped: hints=%d", calls)
					}
					if tc.competed {
						if state, err := e.feed.Process(e.ctx, result.EventID); err != nil || state != StateProcessed || calls != 1 {
							t.Fatalf("competing process: %s %v, hints=%d", state, err, calls)
						}
					}
				}
			}
			state, err := e.feed.Process(facade.WithSneatDB(e.ctx, db), result.EventID)
			if !tc.retry {
				if !errors.Is(err, ErrStorage) || !errors.Is(err, errDiscardedPresenceAttempt) ||
					calls != 0 || e.inbox(result.EventID).State != StateUnmatched || len(retryLog.all()) != 1 {
					t.Fatalf("failed transaction: %s %v, hints=%d retries=%v", state, err, calls, retryLog.all())
				}
			} else if err != nil || state != StateProcessed || calls != 1 || len(retryLog.all()) != 0 {
				t.Fatalf("final transaction: %s %v, hints=%d retries=%v", state, err, calls, retryLog.all())
			}
		})
	}
}

func TestPresenceHintPanicKeepsIngestAcknowledgement(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	calls := 0
	const panicValue = "synthetic-private-panic-value"
	e.feed.cf.OnPresenceChanged = func(context.Context, c.Subject, int) {
		calls++
		panic(panicValue)
	}
	before := logs.all()
	w := e.signed(join("panic", e.roomName(), e.userID("u1", 1), "session-1", e.clk.Now()).body())
	result := e.deliver(w)
	if result.Outcome != OutcomeStored || result.State != StateProcessed || calls != 1 || e.inbox(result.EventID).Pending {
		t.Fatalf("commit/ack after observer panic: %+v, hints=%d", result, calls)
	}
	if again := e.deliver(w); again.Outcome != OutcomeDuplicate || calls != 1 {
		t.Fatalf("replay after observer panic: %+v, hints=%d", again, calls)
	}
	if got := strings.TrimPrefix(logs.all(), before); !strings.Contains(got, "presence observer panicked") || strings.Contains(got, panicValue) {
		t.Fatalf("observer log was absent or carried panic details")
	}
}
