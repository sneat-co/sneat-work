// Package feed4meetingus is the generic provider-event inbox of the meetingus
// group room: it verifies a provider webhook delivery, classifies it by room
// name, stores it durably and idempotently under the client-denied
// ext/meetingus/providerInbox, and then turns connection events into
// connection facts (room4meetingus.ApplyConnection). It also serves those
// facts to later tasks (Connections, FirstJoin).
//
// Provider specifics stay behind provider4meetingus.WebhookVerifier and
// EventParser (Daily: daily4meetingus/webhook.go). Time is read only through
// the injected clock. See README.md for the decisions taken where the design
// documents were silent or in conflict.
package feed4meetingus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// MaxBody is the largest webhook body accepted (64 KiB).
const MaxBody = 64 << 10

// DefaultLeaveGrace: an open connection of a room that closed longer ago
// than this is a known gap (its leave event is missing).
const DefaultLeaveGrace = 5 * time.Minute

// DefaultUnmatchedRetention: an unmatched event is retried (with backoff)
// until this long after its receipt, then it becomes expired_unmatched.
const DefaultUnmatchedRetention = 48 * time.Hour

// Retry backoff of a pending event: firstRetry, doubling up to maxRetryDelay.
const (
	firstRetry    = time.Minute
	maxRetryDelay = time.Hour
)

var (
	// ErrInvalidConfig is returned by New for a missing or invalid setting.
	ErrInvalidConfig = errors.New("feed4meetingus: invalid configuration")
	// ErrTooLarge: the body is over MaxBody (HTTP 413). Nothing is stored.
	ErrTooLarge = errors.New("feed4meetingus: body too large")
	// ErrUnauthenticated: the delivery did not verify (HTTP 401). Nothing is stored.
	ErrUnauthenticated = errors.New("feed4meetingus: not authenticated")
	// ErrStorage: the event could not be stored durably (HTTP 503, so the
	// provider retries).
	ErrStorage = errors.New("feed4meetingus: storage unavailable")
	// ErrUnknownEvent: Process was given an id with no stored event.
	ErrUnknownEvent = errors.New("feed4meetingus: unknown event")
	// ErrUnknownEpoch: the room or epoch has no gate.
	ErrUnknownEpoch = errors.New("feed4meetingus: unknown room epoch")
)

// Config configures a Feed. Now, a valid Mode, Verifier and Parser are required.
type Config struct {
	Now      func() time.Time
	Mode     p.Mode // the only mode this feed accepts group rooms of
	Verifier p.WebhookVerifier
	Parser   p.EventParser
	// LeaveGrace: zero means DefaultLeaveGrace; otherwise 1 min..1 h.
	LeaveGrace time.Duration
	// UnmatchedRetention: zero means DefaultUnmatchedRetention; otherwise 1 h..30 days.
	UnmatchedRetention time.Duration
	// Retry schedules a later Process of an event (see room4meetingus.EventRetry);
	// nil logs an ERROR for each retry it cannot schedule.
	Retry room4meetingus.EventRetry
	// OnPresenceChanged is an optional in-process hint after a verified
	// join or leave is newly committed. Subject and epoch identify the
	// recorded event; callers must obtain any current state separately.
	// The observer runs inline, may see a cancelled context, and must
	// return promptly and allow concurrent calls. Delivery is best effort.
	OnPresenceChanged func(context.Context, c.Subject, int)
}

// logRetry is the default Retry: nothing is scheduled; the ERROR asks for a
// binding (a sweeper over ListUnprocessed still finds the event).
type logRetry struct{}

func (logRetry) RetryEvent(ctx context.Context, eventID string, notBefore time.Time) error {
	logus.Errorf(ctx, "meetingus feed: no retry bound; event waits for a sweeper: event=%s notBefore=%s", eventID,
		notBefore.UTC().Format(time.RFC3339))
	return nil
}

// Feed is the provider-event inbox. It keeps no event state of its own.
type Feed struct{ cf Config }

func (f *Feed) notifyPresenceChanged(ctx context.Context, loc room4meetingus.Location, epoch int) {
	if f.cf.OnPresenceChanged == nil {
		return
	}
	defer func() {
		if recover() != nil {
			logus.Warningf(ctx, "meetingus feed: presence observer panicked")
		}
	}()
	f.cf.OnPresenceChanged(ctx, c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}, epoch)
}

// New validates cfg and builds a Feed.
func New(cfg Config) (*Feed, error) {
	if cfg.LeaveGrace == 0 {
		cfg.LeaveGrace = DefaultLeaveGrace
	}
	if cfg.UnmatchedRetention == 0 {
		cfg.UnmatchedRetention = DefaultUnmatchedRetention
	}
	if cfg.Retry == nil {
		cfg.Retry = logRetry{}
	}
	if cfg.Now == nil || (cfg.Mode != p.ModeLive && cfg.Mode != p.ModeTest) || cfg.Verifier == nil || cfg.Parser == nil ||
		cfg.LeaveGrace < time.Minute || cfg.LeaveGrace > time.Hour ||
		cfg.UnmatchedRetention < time.Hour || cfg.UnmatchedRetention > 30*24*time.Hour {
		return nil, ErrInvalidConfig
	}
	return &Feed{cf: cfg}, nil
}

// Outcome is what Ingest did with a delivery.
type Outcome string

const (
	// OutcomeNotOurs: the body names no generic group room (another product's
	// room, no room, or not JSON). Nothing is stored; the caller may forward
	// the original bytes and headers to another handler (the legacy
	// mentorship webhook). Result.Verified tells whether it carried a valid
	// signature of a configured secret.
	OutcomeNotOurs Outcome = "not_ours"
	// OutcomeVerification: the provider's signed account-level verification
	// envelope; a no-op.
	OutcomeVerification Outcome = "verification"
	// OutcomeStored: a new event was stored (and processed when it could be).
	OutcomeStored Outcome = "stored"
	// OutcomeDuplicate: the event was stored before; nothing new was stored.
	OutcomeDuplicate Outcome = "duplicate"
	// OutcomeRefused: a signed event of a group room of the OTHER mode (test
	// vs live). Nothing is stored or processed; an ERROR is logged.
	OutcomeRefused Outcome = "refused"
)

// Result is the outcome of Ingest.
type Result struct {
	Outcome  Outcome
	Verified bool
	EventID  string     // the inbox id (stored and duplicate events)
	State    EventState // the event's state after this call (stored and duplicate events)
}

// Ingest verifies, classifies, stores and (best effort) processes one
// webhook delivery: raw is the exact body, header the request headers.
//
// Order: size cap -> parse -> the verification envelope (verified, no-op) ->
// not a generic group room: NotOurs (verified or not, nothing stored) ->
// verify (ErrUnauthenticated) -> other mode: Refused -> durable idempotent
// store (ErrStorage on failure) -> Process. A processing failure is logged and
// leaves the event received for a retry (Process, ListUnprocessed): the
// delivery is acknowledged once the event is stored.
func (f *Feed) Ingest(ctx context.Context, raw []byte, header http.Header) (Result, error) {
	if len(raw) > MaxBody {
		return Result{}, ErrTooLarge
	}
	now := f.cf.Now()
	ev := f.cf.Parser.ParseEvent(raw)
	account, verr := f.cf.Verifier.Verify(raw, header, now)
	if ev.Kind == p.EventVerification {
		if verr != nil {
			return Result{}, ErrUnauthenticated
		}
		return Result{Outcome: OutcomeVerification, Verified: true}, nil
	}
	mode, generic := p.ParseGroupRoomName(ev.Room)
	switch {
	case !generic:
		return Result{Outcome: OutcomeNotOurs, Verified: verr == nil}, nil
	case verr != nil:
		return Result{}, ErrUnauthenticated
	case mode != f.cf.Mode:
		logus.Errorf(ctx, "meetingus feed: refused a signed event of a %s group room on the %s feed: account=%s room=%s type=%s",
			mode, f.cf.Mode, account, ev.Room, ev.Type)
		return Result{Outcome: OutcomeRefused, Verified: true}, nil
	}
	canonical := canonicalBody(raw)
	id := inboxID(account, ev.ID, canonical)
	rec := newInboxRecord(id, account, ev, canonical, now)
	stored, err := f.store(ctx, id, rec)
	if err != nil {
		logus.Errorf(ctx, "meetingus feed: event not stored (provider will retry): room=%s event=%s", ev.Room, id)
		return Result{}, fmt.Errorf("%w: %w", ErrStorage, err)
	}
	res := Result{Outcome: OutcomeStored, Verified: true, EventID: id, State: stored.State}
	if stored.dup {
		res.Outcome = OutcomeDuplicate
	}
	if stored.Pending {
		st, err := f.Process(ctx, id)
		if err != nil {
			// acknowledged anyway (the event is durable); Process scheduled a retry
			logus.Errorf(ctx, "meetingus feed: event stored, processing deferred: room=%s event=%s", ev.Room, id)
		} else {
			res.State = st
		}
	}
	return res, nil
}

// scheduleRetry asks the Retry port for a later Process; a failure is logged
// (a sweeper over ListUnprocessed still finds the event).
func (f *Feed) scheduleRetry(ctx context.Context, id string, at time.Time) {
	if err := f.cf.Retry.RetryEvent(ctx, id, at); err != nil {
		logus.Errorf(ctx, "meetingus feed: retry not scheduled: event=%s: %v", id, err)
	}
}

// canonicalBody is the compact form of a JSON body (the form the signature
// covers), so re-spaced copies of one delivery share a digest; a body that is
// not JSON stays as it is.
func canonicalBody(raw []byte) []byte {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}

// inboxID is digest(account, provider event id), or digest(account, hash of
// the canonical body) for an event without a usable id.
func inboxID(account, eventID string, raw []byte) string {
	if eventID != "" {
		return digest("event", account, eventID)
	}
	return digest("payload", account, payloadDigest(raw))
}

func payloadDigest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// digest is SHA-256 (hex) over length-prefixed parts, so no two part lists collide.
func digest(parts ...string) string {
	h := sha256.New()
	for _, s := range parts {
		h.Write([]byte(strconv.Itoa(len(s)) + ":" + s))
	}
	return hex.EncodeToString(h.Sum(nil))
}
