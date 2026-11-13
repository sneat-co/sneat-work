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

// newInboxRecord builds the stored form of a verified group-room event.
func newInboxRecord(account string, ev p.Event, raw []byte, now time.Time) *InboxRecord {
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
		r.State, r.Pending, r.BlocksRoom = StateReceived, true, ev.Room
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

// Process applies one stored event, in one transaction (the event, then
// everything ApplyConnection reads, then all writes). It is retryable and
// idempotent: an event that is not Pending is left alone and its state
// returned. An unattributable connection event becomes (or stays) unmatched
// and is retried by the next call.
func (f *Feed) Process(ctx context.Context, id string) (EventState, error) {
	var state EventState
	err := rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := f.cf.Now()
		ev := &InboxRecord{}
		evRec := record.NewRecordWithData(InboxKey(id), ev)
		if err := tx.GetMulti(ctx, []record.Record{evRec}); err != nil {
			return err
		}
		if !evRec.Exists() {
			return ErrUnknownEvent
		}
		state = ev.State
		if !ev.Pending {
			return nil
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
			ev.State, ev.Pending, ev.BlocksRoom, ev.Unmatched = StateProcessed, false, "", ""
			ev.Product, ev.SpaceID, ev.MeetingRef, ev.Epoch = string(res.Location.Product), string(res.Location.SpaceID), res.Location.MeetingID, res.Epoch
			ev.ProcessedAt = &now
		} else {
			ev.State, ev.Unmatched = StateUnmatched, string(res.Outcome)
		}
		state = ev.State
		return tx.SetMulti(ctx, append(writes, evRec))
	})
	if err != nil && !errors.Is(err, ErrUnknownEvent) {
		return "", fmt.Errorf("%w: %w", ErrStorage, err)
	}
	return state, err
}

// ListUnprocessed returns the ids of up to limit (1..500) Pending events
// (received or unmatched), for a sweeper that calls Process on each.
func (f *Feed) ListUnprocessed(ctx context.Context, limit int) ([]string, error) {
	if limit < 1 || limit > 500 {
		return nil, ErrInvalidConfig
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	q := dal.From(dal.NewCollectionRef(inboxCollection, "", room4meetingus.ExtKey())).NewQuery().
		WhereField("pending", dal.Equal, true).Limit(limit).
		SelectIntoRecord(func() record.Record { return record.NewRecordWithData(InboxKey(""), &InboxRecord{}) })
	ids, err := queryIDs(ctx, db, q, limit)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorage, err)
	}
	return ids, nil
}

// queryIDs runs q and returns the ids of at most limit records.
func queryIDs(ctx context.Context, s dal.ReadSession, q dal.Query, limit int) ([]string, error) {
	reader, err := s.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	ids := []string{}
	for len(ids) < limit {
		r, err := reader.Next()
		if errors.Is(err, dal.ErrNoMoreRecords) {
			break
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, fmt.Sprint(r.Key().ID))
	}
	return ids, nil
}
