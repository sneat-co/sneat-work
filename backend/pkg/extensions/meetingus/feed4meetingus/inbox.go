package feed4meetingus

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

const inboxCollection = "providerInbox"

// InboxKey is ext/meetingus/providerInbox/{id}.
func InboxKey(id string) *record.Key {
	return record.NewKeyWithParentAndID(room4meetingus.ExtKey(), inboxCollection, id)
}

// EventState is the state of a stored provider event.
type EventState string

const (
	// StateReceived: stored, not yet processed (Pending).
	StateReceived EventState = "received"
	// StateProcessed: applied to the connection facts.
	StateProcessed EventState = "processed"
	// StateUnmatched: a connection event that could not be attributed (unknown
	// room, epoch or identity). Kept, retried by Process (Pending), and it
	// makes its room's facts incomplete.
	StateUnmatched EventState = "unmatched"
	// StateMalformed: signed but not fully parsable. Kept (its neutral fields
	// only), never applied; it makes its room's facts incomplete for good.
	StateMalformed EventState = "malformed"
	// StateDeferred: meeting and recording events, stored for the lifecycle
	// and recording-interlock tasks; no behaviour yet.
	StateDeferred EventState = "deferred"
	// StateIgnored: a provider type outside the allowlist; kept, never acted on.
	StateIgnored EventState = "ignored"
	// StateExpiredUnmatched: an unmatched event still unattributable
	// UnmatchedRetention after its receipt. Kept and flagged, no longer
	// retried; it keeps its room's facts incomplete (a manual gap).
	StateExpiredUnmatched EventState = "expired_unmatched"
)

// InboxRecord is ext/meetingus/providerInbox/{digest}: one provider event in
// neutral form. It never holds a display name, a token or the raw payload
// (only its SHA-256). ProviderAt and ReceivedAt are always set.
type InboxRecord struct {
	Account         string     `json:"account" firestore:"account"`
	Mode            string     `json:"mode" firestore:"mode"`
	RoomName        string     `json:"roomName" firestore:"roomName"`
	ProviderEventID string     `json:"providerEventID,omitempty" firestore:"providerEventID,omitempty"`
	PayloadDigest   string     `json:"payloadDigest" firestore:"payloadDigest"`
	Kind            string     `json:"kind" firestore:"kind"`
	Type            string     `json:"type,omitempty" firestore:"type,omitempty"`
	UserID          string     `json:"userID,omitempty" firestore:"userID,omitempty"` // provider user id "{alias}-{slot}"
	SessionID       string     `json:"sessionID,omitempty" firestore:"sessionID,omitempty"`
	MeetingID       string     `json:"meetingID,omitempty" firestore:"meetingID,omitempty"`
	RecordingID     string     `json:"recordingID,omitempty" firestore:"recordingID,omitempty"`
	ProviderAt      time.Time  `json:"providerAt" firestore:"providerAt"` // the provider's event time (zero only for a malformed one)
	JoinedAt        *time.Time `json:"joinedAt,omitempty" firestore:"joinedAt,omitempty"`
	LeftAt          *time.Time `json:"leftAt,omitempty" firestore:"leftAt,omitempty"`
	DurationKnown   bool       `json:"durationKnown,omitempty" firestore:"durationKnown,omitempty"`
	ReceivedAt      time.Time  `json:"receivedAt" firestore:"receivedAt"`
	State           EventState `json:"state" firestore:"state"`
	Problem         string     `json:"problem,omitempty" firestore:"problem,omitempty"`
	Unmatched       string     `json:"unmatched,omitempty" firestore:"unmatched,omitempty"` // why it is unmatched
	// Pending is true while Process should (re)try the event: received or unmatched.
	Pending bool `json:"pending" firestore:"pending"`
	// Queue orders the pending events by receipt ("{receivedAt}~{id}"); set
	// only while Pending (ListUnprocessed pages over it).
	Queue string `json:"queue,omitempty" firestore:"queue,omitempty"`
	// NextAttemptAt: an unmatched event is not retried before this (backoff).
	NextAttemptAt *time.Time `json:"nextAttemptAt,omitempty" firestore:"nextAttemptAt,omitempty"`
	// ScheduledFor is the due time of the last retry Process asked the Retry
	// port for (ruling R3-M1). While it is still ahead, no other retry at or
	// after it is scheduled, so sweeper passes and duplicate runs add nothing.
	ScheduledFor *time.Time `json:"scheduledFor,omitempty" firestore:"scheduledFor,omitempty"`
	// BlocksRoom is the room name while the event keeps that room's facts
	// incomplete (received, unmatched, malformed); empty otherwise.
	BlocksRoom string `json:"blocksRoom,omitempty" firestore:"blocksRoom,omitempty"`
	Attempts   int    `json:"attempts" firestore:"attempts"`
	// Where it was applied (processed connection events).
	Product     string     `json:"product,omitempty" firestore:"product,omitempty"`
	SpaceID     string     `json:"spaceID,omitempty" firestore:"spaceID,omitempty"`
	MeetingRef  string     `json:"meetingRef,omitempty" firestore:"meetingRef,omitempty"` // the product's meeting id
	Epoch       int        `json:"epoch,omitempty" firestore:"epoch,omitempty"`
	ProcessedAt *time.Time `json:"processedAt,omitempty" firestore:"processedAt,omitempty"`
	UpdatedAt   time.Time  `json:"updatedAt" firestore:"updatedAt"`
}

func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// queueKey orders pending events by receipt, then id (fixed-width UTC time).
func queueKey(receivedAt time.Time, id string) string {
	return receivedAt.UTC().Format("20060102T150405.000000000Z") + "~" + id
}

// newInboxRecord builds the stored form of a verified group-room event; raw
// is the canonical body (only its hash is stored).
func newInboxRecord(id, account string, ev p.Event, raw []byte, now time.Time) *InboxRecord {
	mode, _ := p.ParseGroupRoomName(ev.Room)
	r := &InboxRecord{Account: account, Mode: string(mode), RoomName: ev.Room, ProviderEventID: ev.ID, PayloadDigest: payloadDigest(raw),
		Kind: string(ev.Kind), Type: ev.Type, UserID: ev.UserID, SessionID: ev.SessionID, MeetingID: ev.MeetingID,
		RecordingID: ev.RecordingID, ProviderAt: ev.At, JoinedAt: optTime(ev.JoinedAt), LeftAt: optTime(ev.LeftAt),
		DurationKnown: ev.DurationKnown, ReceivedAt: now, Problem: ev.Problem, UpdatedAt: now}
	switch {
	case ev.Problem != "" && ev.Kind.Connection():
		r.State, r.BlocksRoom = StateMalformed, ev.Room // a connection the facts cannot include: incomplete for good
	case ev.Problem != "" && ev.Kind != p.EventUnknown:
		r.State = StateMalformed // kept for the lifecycle and recording tasks
	case ev.Kind.Connection():
		r.State, r.Pending, r.BlocksRoom, r.Queue = StateReceived, true, ev.Room, queueKey(now, id)
	case ev.Kind == p.EventUnknown:
		r.State = StateIgnored
	default:
		r.State = StateDeferred
	}
	return r
}

func rw(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error) error {
	return facade.RunReadwriteTransaction(ctx, f)
}

type storedEvent struct {
	State   EventState
	Pending bool
	dup     bool
}

// store writes rec under id unless an event is stored there already (then it
// reports that one). One transaction: read, then write.
func (f *Feed) store(ctx context.Context, id string, rec *InboxRecord) (storedEvent, error) {
	var out storedEvent
	err := rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		existing := &InboxRecord{}
		r := record.NewRecordWithData(InboxKey(id), existing)
		if err := tx.GetMulti(ctx, []record.Record{r}); err != nil {
			return err
		}
		if r.Exists() {
			out = storedEvent{State: existing.State, Pending: existing.Pending, dup: true}
			if existing.PayloadDigest != rec.PayloadDigest {
				logus.Errorf(ctx, "meetingus feed: provider event id reused with a different payload (first kept): event=%s", id)
			}
			return nil
		}
		out = storedEvent{State: rec.State, Pending: rec.Pending}
		return tx.Set(ctx, record.NewRecordWithData(InboxKey(id), rec))
	})
	return out, err
}

// retryDelay is the backoff before attempt n+1 (n >= 1 attempts made).
func retryDelay(n int) time.Duration {
	if n > 7 {
		return maxRetryDelay
	}
	return min(firstRetry<<(n-1), maxRetryDelay)
}

// Process applies one stored event, in one transaction (the event, then
// everything ApplyConnection reads, then all writes). It is retryable and
// idempotent: an event that is not Pending, or whose backoff has not passed
// (NextAttemptAt), is left alone and its state returned.
//
// An unattributable connection event becomes (or stays) unmatched: it is
// retried with backoff (1 min doubling to 1 h, each retry scheduled through
// the Retry port) until UnmatchedRetention after its receipt, then it
// becomes expired_unmatched (kept, flagged, no longer pending).
func (f *Feed) Process(ctx context.Context, id string) (EventState, error) {
	var state EventState
	var retryAt *time.Time
	var received time.Time // zero until the event was read
	var applied room4meetingus.ConnectionResult
	err := rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := f.cf.Now()
		retryAt = nil
		applied = room4meetingus.ConnectionResult{}
		ev := &InboxRecord{}
		evRec := record.NewRecordWithData(InboxKey(id), ev)
		if err := tx.GetMulti(ctx, []record.Record{evRec}); err != nil {
			return err
		}
		if !evRec.Exists() {
			return ErrUnknownEvent
		}
		state, received = ev.State, ev.ReceivedAt
		switch {
		case !ev.Pending:
			return nil
		case ev.State == StateUnmatched && !now.Before(ev.ReceivedAt.Add(f.cf.UnmatchedRetention)):
			ev.State, ev.Pending, ev.Queue, ev.NextAttemptAt, ev.ScheduledFor, ev.UpdatedAt = StateExpiredUnmatched, false, "", nil, nil, now
			state = ev.State
			return tx.Set(ctx, evRec)
		case ev.NextAttemptAt != nil && now.Before(ev.NextAttemptAt.Add(-p.TokenSkew)):
			// an early run (a sweeper pass, a duplicate task): the chain goes
			// on at the due time (R2-M3), scheduled once (R3-M1). A run
			// within TokenSkew of the due time is the scheduled retry itself
			// firing a little early (host clock skew): it is due (carry-over
			// m1), so it never ends the chain by finding its own key recorded
			if retryAt = ev.schedule(*ev.NextAttemptAt, now); retryAt == nil {
				return nil
			}
			ev.UpdatedAt = now
			return tx.Set(ctx, evRec)
		}
		in := room4meetingus.ConnectionInput{Account: ev.Account, Mode: ev.Mode, RoomName: ev.RoomName, Left: ev.Kind == string(p.EventLeft),
			ProviderUserID: ev.UserID, SessionID: ev.SessionID, DurationKnown: ev.DurationKnown, ReceivedAt: ev.ReceivedAt}
		if ev.JoinedAt != nil {
			in.JoinedAt = *ev.JoinedAt
		}
		if ev.LeftAt != nil {
			in.LeftAt = *ev.LeftAt
		}
		res, writes, err := room4meetingus.ApplyConnection(ctx, tx, in, now)
		if err != nil {
			return err
		}
		ev.Attempts++
		ev.UpdatedAt = now
		if res.Outcome == room4meetingus.ConnectionApplied {
			applied = res
			ev.State, ev.Pending, ev.Queue, ev.NextAttemptAt, ev.ScheduledFor, ev.BlocksRoom, ev.Unmatched = StateProcessed, false, "", nil, nil, "", ""
			ev.Product, ev.SpaceID, ev.MeetingRef, ev.Epoch = string(res.Location.Product), string(res.Location.SpaceID), res.Location.MeetingID, res.Epoch
			ev.ProcessedAt = &now
		} else {
			next := now.Add(retryDelay(ev.Attempts))
			if horizon := ev.ReceivedAt.Add(f.cf.UnmatchedRetention); next.After(horizon) {
				next = horizon
			}
			ev.State, ev.Unmatched, ev.NextAttemptAt = StateUnmatched, string(res.Outcome), &next
			retryAt = ev.schedule(next, now)
		}
		state = ev.State
		return tx.SetMulti(ctx, append(writes, evRec))
	})
	switch {
	case errors.Is(err, ErrUnknownEvent):
		return state, err
	case err != nil:
		// every failure reschedules itself, so no retry chain ends on a
		// storage error (R2-M3); nothing can be recorded, so the due time is
		// on a fixed grid instead (R3-M1): every failing run in one window
		// asks for the same (event, due time) key, which the host collapses
		now := f.cf.Now()
		f.scheduleRetry(ctx, id, failureRetryAt(now, received))
		return "", fmt.Errorf("%w: %w", ErrStorage, err)
	case retryAt != nil:
		f.scheduleRetry(ctx, id, *retryAt)
	}
	if applied.Outcome == room4meetingus.ConnectionApplied {
		f.notifyPresenceChanged(ctx, applied.Location, applied.Epoch)
	}
	return state, nil
}

// schedule records a retry due at `due` and returns it, unless one is already
// scheduled at or before `due` and still ahead of now (then nil: that one
// will run Process at or before the due time). A recorded retry at or before
// now + TokenSkew has fired, or is firing in this very run (carry-over m1: a
// task that fires up to TokenSkew early is that retry, never a reason to
// skip asking for the next one).
func (ev *InboxRecord) schedule(due, now time.Time) *time.Time {
	if s := ev.ScheduledFor; s != nil && s.After(now.Add(p.TokenSkew)) && !s.After(due) {
		return nil
	}
	ev.ScheduledFor = &due
	return &due
}

// failureRetryAt is the retry after a failed Process: the end of the grid
// window holding now. The window is firstRetry doubled while that stays
// within the event's age and maxRetryDelay (firstRetry when the event could
// not be read). Every failure in one window asks for the same due time.
func failureRetryAt(now, received time.Time) time.Time {
	step := firstRetry
	if !received.IsZero() {
		for age := now.Sub(received); step*2 <= age && step*2 <= maxRetryDelay; {
			step *= 2
		}
	}
	return now.Truncate(step).Add(step)
}

// inboxRow is one inbox record read by a query.
type inboxRow struct {
	ID  string
	Rec InboxRecord
}

// ListUnprocessed pages over the Pending events (received or unmatched) in
// order of receipt: up to limit (1..500) ids after the cursor `after` ("" for
// the start), and the cursor of the next page ("" when this is the last).
// A sweeper calls Process on each: Process skips (and reschedules) those not
// yet due, and stores expired_unmatched for an unmatched event past the
// retention horizon. Until it runs, ConnectionFacts already REPORTS such an
// event as expired_unmatched (computed on read, ruling R2-M3), so expiry
// never depends on a retry or sweeper running.
func (f *Feed) ListUnprocessed(ctx context.Context, after string, limit int) ([]string, string, error) {
	if limit < 1 || limit > 500 {
		return nil, "", ErrInvalidConfig
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, "", err
	}
	q := dal.From(dal.NewCollectionRef(inboxCollection, "", room4meetingus.ExtKey())).NewQuery().
		WhereField("queue", dal.GreaterThen, after).OrderBy(dal.AscendingField("queue")).Limit(limit).
		SelectIntoRecord(func() record.Record { return record.NewRecordWithData(InboxKey(""), &InboxRecord{}) })
	rows, err := queryInbox(ctx, db, q, limit)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrStorage, err)
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	next := ""
	if len(rows) == limit {
		next = rows[len(rows)-1].Rec.Queue
	}
	return ids, next, nil
}

// queryInbox runs q and returns at most limit inbox rows.
func queryInbox(ctx context.Context, s dal.ReadSession, q dal.Query, limit int) ([]inboxRow, error) {
	reader, err := s.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	rows := []inboxRow{}
	for len(rows) < limit {
		r, err := reader.Next()
		if errors.Is(err, dal.ErrNoMoreRecords) {
			break
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, inboxRow{ID: fmt.Sprint(r.Key().ID), Rec: *r.Data().(*InboxRecord)})
	}
	return rows, nil
}
