// Package consentstore4meetingus is the Firestore (dalgo) store of the
// recording-consent streams of consent4meetingus (plan F24).
//
// Paths (all under the client-denied spaces/{s}/ext/meetingus/**):
//
//	spaces/{s}/ext/meetingus/recordingConsents/{digest(product, series, user)}  head
//	spaces/{s}/ext/meetingus/recordingConsents/{digest}/events/{seq}            events
//
// Every Append writes the head and its events in the caller's transaction,
// whole documents, never a field path. Every read comes before every write.
package consentstore4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	headsCollection  = "recordingConsents"
	eventsCollection = "events"
	// MaxEvents bounds a stream for every event that is not blocking: an
	// Append that would take the stream past it is ErrStreamFull. A
	// refusal or a withdrawal is stored up to HardMaxEvents.
	MaxEvents = 1000
	// HardMaxEvents bounds every stream (one Load reads at most this many
	// documents). Past it even a withdrawal fails (ErrStreamFull), which the
	// caller handles as ErrBlockingNotPersisted: consent unknown, no
	// recording.
	HardMaxEvents = 2000
)

var (
	// ErrStreamFull: the stream reached its bound (MaxEvents, HardMaxEvents).
	ErrStreamFull = errors.New("consentstore4meetingus: stream full")
	// ErrCorruptStream: a stored head or event does not match its stream
	// (a missing event, a foreign head, an undecodable annex). Fail closed:
	// the stream cannot be loaded, so nobody on it counts as consenting.
	ErrCorruptStream = errors.New("consentstore4meetingus: corrupt stream")
	// ErrInvalidKey: a stream key part is empty or malformed.
	ErrInvalidKey = errors.New("consentstore4meetingus: invalid stream key")
)

var (
	spacePattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	productPattern = regexp.MustCompile(`^[a-z][a-z0-9]{1,31}$`)
	partPattern    = regexp.MustCompile(`^[A-Za-z0-9_.:~-]{1,128}$`)
)

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p)) + ":" + p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func validKey(k consent.StreamKey) bool {
	return spacePattern.MatchString(k.Space) && productPattern.MatchString(k.Product) &&
		partPattern.MatchString(k.Series) && partPattern.MatchString(string(k.User))
}

// HeadKey is the head document of a stream.
func HeadKey(k consent.StreamKey) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(coretypes.SpaceID(k.Space), const4meetingus.ExtensionID, headsCollection,
		digest(k.Product, k.Series, string(k.User)))
}

// EventKey is the event document seq of a stream.
func EventKey(k consent.StreamKey, seq int) *record.Key {
	return record.NewKeyWithParentAndID(HeadKey(k), eventsCollection, strconv.Itoa(seq))
}

// HeadRecord is a stream's head: its last Seq and whose stream it is.
type HeadRecord struct {
	Product   string    `json:"product" firestore:"product"`
	Series    string    `json:"series" firestore:"series"`
	UserID    string    `json:"userID" firestore:"userID"`
	Seq       int       `json:"seq" firestore:"seq"`
	UpdatedAt time.Time `json:"updatedAt" firestore:"updatedAt"`
}

// Annex is what the room stores with an event beyond the domain's fields:
// the wording identity and the canonical facts the hash covers, the room's
// request, and for a refusal or withdrawal what the client sent.
type Annex struct {
	WordingID string `json:"wordingID,omitempty" firestore:"wordingID,omitempty"`
	Locale    string `json:"locale,omitempty" firestore:"locale,omitempty"`
	// Facts is the canonical JSON of the facts, exactly as hashed.
	Facts string `json:"facts,omitempty" firestore:"facts,omitempty"`
	// RequestID is the room's request the event asks or answers.
	RequestID string `json:"requestID,omitempty" firestore:"requestID,omitempty"`
	// Choice is the client's choice; RecordedAs what the room recorded when
	// it differs (a widened refusal or withdrawal).
	Choice     string `json:"choice,omitempty" firestore:"choice,omitempty"`
	RecordedAs string `json:"recordedAs,omitempty" firestore:"recordedAs,omitempty"`
	// Mismatch: a refusal or withdrawal whose client disclosure was not the
	// current one; Client is what the client sent.
	Mismatch bool       `json:"mismatch,omitempty" firestore:"mismatch,omitempty"`
	Client   *ClientRef `json:"client,omitempty" firestore:"client,omitempty"`
}

// ClientRef is a disclosure reference as a client sent it.
type ClientRef struct {
	WordingID string `json:"wordingID" firestore:"wordingID"`
	Locale    string `json:"locale" firestore:"locale"`
	Version   int    `json:"version" firestore:"version"`
	Hash      string `json:"hash" firestore:"hash"`
	Kind      string `json:"kind" firestore:"kind"`
}

// EventRecord is one stored event: the domain's fields, flat, and the annex.
type EventRecord struct {
	Seq               int       `json:"seq" firestore:"seq"`
	CommandID         string    `json:"commandID" firestore:"commandID"`
	Purpose           string    `json:"purpose" firestore:"purpose"`
	Type              string    `json:"type" firestore:"type"`
	UserID            string    `json:"userID" firestore:"userID"`
	ScopeKind         string    `json:"scopeKind" firestore:"scopeKind"`
	Occurrence        string    `json:"occurrence" firestore:"occurrence"`
	Answer            string    `json:"answer" firestore:"answer"`
	DisclosureVersion int       `json:"disclosureVersion" firestore:"disclosureVersion"`
	DisclosureHash    string    `json:"disclosureHash" firestore:"disclosureHash"`
	DisclosureKind    string    `json:"disclosureKind" firestore:"disclosureKind"`
	OccurrenceStart   time.Time `json:"occurrenceStart" firestore:"occurrenceStart"`
	At                time.Time `json:"at" firestore:"at"`
	ClaimedAt         time.Time `json:"claimedAt" firestore:"claimedAt"`
	CauseKind         string    `json:"causeKind" firestore:"causeKind"`
	CauseBy           string    `json:"causeBy" firestore:"causeBy"`
	CauseCode         string    `json:"causeCode" firestore:"causeCode"`
	Annex             Annex     `json:"annex" firestore:"annex"`
}

func toRecord(e consent.Event, a Annex) EventRecord {
	return EventRecord{
		Seq: e.Seq, CommandID: e.CommandID, Purpose: string(e.Purpose), Type: string(e.Type), UserID: string(e.User),
		ScopeKind: string(e.Scope.Kind), Occurrence: string(e.Scope.Occurrence), Answer: string(e.Answer),
		DisclosureVersion: e.Disclosure.Version, DisclosureHash: e.Disclosure.Hash, DisclosureKind: string(e.Disclosure.Kind),
		OccurrenceStart: consent.Normalize(e.OccurrenceStart), At: consent.Normalize(e.At), ClaimedAt: consent.Normalize(e.ClaimedAt),
		CauseKind: string(e.Cause.Kind), CauseBy: string(e.Cause.By), CauseCode: string(e.Cause.Code), Annex: a,
	}
}

func (r EventRecord) event() consent.Event {
	return consent.Event{
		Seq: r.Seq, CommandID: r.CommandID, Purpose: consent.Purpose(r.Purpose), Type: consent.EventType(r.Type), User: consent.UserID(r.UserID),
		Scope:  consent.Scope{Kind: consent.ScopeKind(r.ScopeKind), Occurrence: consent.OccurrenceID(r.Occurrence)},
		Answer: consent.Answer(r.Answer), Disclosure: consent.Disclosure{Version: r.DisclosureVersion, Hash: r.DisclosureHash, Kind: consent.Kind(r.DisclosureKind)},
		OccurrenceStart: consent.Normalize(r.OccurrenceStart), At: consent.Normalize(r.At), ClaimedAt: consent.Normalize(r.ClaimedAt),
		Cause: consent.Cause{Kind: consent.CauseKind(r.CauseKind), By: consent.UserID(r.CauseBy), Code: consent.CauseCode(r.CauseCode)},
	}
}

// Stored is one loaded event with its annex.
type Stored struct {
	Event consent.Event
	Annex Annex
}

// ReadWriter is the store's consent4meetingus.ReadWriter over one dalgo
// read-write transaction. It is not safe for concurrent use (neither is a
// transaction). Every read must come before every write: it refuses a read
// after its own writes (ErrReadAfterWrite) and dalgo (Firestore) refuses
// one after the caller's.
type ReadWriter struct {
	r       dal.ReadTransaction
	tx      dal.ReadwriteTransaction // nil: read only
	reads   map[consent.StreamKey]int
	written map[consent.StreamKey]bool
}

var _ consent.ReadWriter = (*ReadWriter)(nil)

// On is the ReadWriter over the caller's transaction (plan r4 b-2: a
// withdrawal and the caller's own writes commit together).
func On(tx dal.ReadwriteTransaction) *ReadWriter {
	return &ReadWriter{r: tx, tx: tx, reads: map[consent.StreamKey]int{}, written: map[consent.StreamKey]bool{}}
}

// OnRead is a read-only ReadWriter over tx (the recording interlock's and
// the room's read side): Append is ErrInvalidAppend.
func OnRead(tx dal.ReadTransaction) *ReadWriter {
	return &ReadWriter{r: tx, reads: map[consent.StreamKey]int{}, written: map[consent.StreamKey]bool{}}
}

func (rw *ReadWriter) head(ctx context.Context, k consent.StreamKey) (int, error) {
	if len(rw.written) > 0 {
		return 0, consent.ErrReadAfterWrite
	}
	if !validKey(k) {
		return 0, fmt.Errorf("%w: %+v", ErrInvalidKey, k)
	}
	var h HeadRecord
	rec := record.NewRecordWithData(HeadKey(k), &h)
	if err := rw.r.GetMulti(ctx, []record.Record{rec}); err != nil { // GetMulti: a missing head is no error
		return 0, err
	}
	if rec.Exists() && (h.Product != k.Product || h.Series != k.Series || h.UserID != string(k.User) || h.Seq < 0 || h.Seq > HardMaxEvents) {
		return 0, fmt.Errorf("%w: head %+v of %+v", ErrCorruptStream, h, k)
	}
	if !rec.Exists() {
		h.Seq = 0
	}
	rw.reads[k] = h.Seq
	return h.Seq, nil
}

// Head implements consent4meetingus.ReadWriter.
func (rw *ReadWriter) Head(ctx context.Context, k consent.StreamKey) (int, error) {
	return rw.head(ctx, k)
}

// Load implements consent4meetingus.ReadWriter.
func (rw *ReadWriter) Load(ctx context.Context, k consent.StreamKey) ([]consent.Event, error) {
	st, err := rw.LoadStored(ctx, k)
	if err != nil {
		return nil, err
	}
	out := make([]consent.Event, len(st))
	for i, s := range st {
		out[i] = s.Event
	}
	return out, nil
}

// LoadStored is Load with every event's annex.
func (rw *ReadWriter) LoadStored(ctx context.Context, k consent.StreamKey) ([]Stored, error) {
	n, err := rw.head(ctx, k)
	if err != nil || n == 0 {
		return nil, err
	}
	data := make([]EventRecord, n)
	recs := make([]record.Record, n)
	for i := range recs {
		recs[i] = record.NewRecordWithData(EventKey(k, i+1), &data[i])
	}
	if err := rw.r.GetMulti(ctx, recs); err != nil {
		return nil, err
	}
	out := make([]Stored, n)
	for i, rec := range recs {
		if !rec.Exists() || data[i].Seq != i+1 || data[i].UserID != string(k.User) {
			return nil, fmt.Errorf("%w: event %d of %+v", ErrCorruptStream, i+1, k)
		}
		out[i] = Stored{Event: data[i].event(), Annex: data[i].Annex}
	}
	return out, nil
}

// Append implements consent4meetingus.ReadWriter (no annex).
func (rw *ReadWriter) Append(ctx context.Context, k consent.StreamKey, expectedSeq int, events []consent.Event) error {
	return rw.AppendStored(ctx, k, expectedSeq, events, nil, time.Time{})
}

// AppendStored is Append with an annex per event (annexes may be shorter
// than events: the rest have none) and the head's update instant (zero:
// the last event's At).
func (rw *ReadWriter) AppendStored(ctx context.Context, k consent.StreamKey, expectedSeq int, events []consent.Event, annexes []Annex, at time.Time) error {
	if rw.tx == nil || rw.written[k] || len(events) == 0 || expectedSeq < 0 || len(annexes) > len(events) {
		return consent.ErrInvalidAppend
	}
	h, read := rw.reads[k]
	if !read {
		var err error // the head read an Append does first
		if h, err = rw.head(ctx, k); err != nil {
			return err
		}
	}
	if h != expectedSeq {
		return consent.ErrSequenceConflict
	}
	blocking := true
	for i, e := range events {
		if e.Seq != expectedSeq+1+i {
			return consent.ErrSequenceGap
		}
		blocking = blocking && isBlocking(e)
	}
	n := expectedSeq + len(events)
	if n > HardMaxEvents || !blocking && n > MaxEvents {
		return fmt.Errorf("%w: %d events", ErrStreamFull, n)
	}
	if at.IsZero() {
		at = events[len(events)-1].At
	}
	recs := make([]record.Record, 0, len(events)+1)
	recs = append(recs, record.NewRecordWithData(HeadKey(k), &HeadRecord{Product: k.Product, Series: k.Series, UserID: string(k.User), Seq: n,
		UpdatedAt: consent.Normalize(at)}))
	for i, e := range events {
		var a Annex
		if i < len(annexes) {
			a = annexes[i]
		}
		r := toRecord(e, a)
		recs = append(recs, record.NewRecordWithData(EventKey(k, e.Seq), &r))
	}
	rw.written[k] = true // from here on the transaction writes: no more reads
	return rw.tx.SetMulti(ctx, recs)
}

// isBlocking: a refusal or a withdrawal (never bounded by MaxEvents).
func isBlocking(e consent.Event) bool {
	return e.Type == consent.EventWithdrawn || e.Type == consent.EventAnswered && e.Answer == consent.AnswerNo
}

// Store is the consent4meetingus.Store over the Sneat database
// (facade.GetSneatDB).
type Store struct {
	conflict func(error) bool
}

var _ consent.Store = (*Store)(nil)

// Option configures a Store.
type Option func(*Store)

// WithConflict adds a contention classifier (a test's in-memory database
// reports contention with its own error).
func WithConflict(f func(error) bool) Option {
	return func(s *Store) {
		prev := s.conflict
		s.conflict = func(err error) bool { return prev(err) || f(err) }
	}
}

// New returns the store.
func New(opts ...Option) *Store {
	s := &Store{conflict: transient}
	for _, o := range opts {
		o(s)
	}
	return s
}

// transient: Firestore contention (ABORTED) or a transient unavailability.
// Neither committed what this transaction wrote, or (after an ambiguous
// commit) it did and a retry with the same command id replays.
func transient(err error) bool {
	code := status.Code(err) // unwraps a wrapped status error
	return code == codes.Aborted || code == codes.Unavailable
}

// RunTx implements consent4meetingus.Store: one attempt (no silent retry,
// the contract's "it does not retry"); contention and a transient
// unavailability are ErrSequenceConflict, so Submit retries a blocking
// command.
func (s *Store) RunTx(ctx context.Context, fn func(ctx context.Context, rw consent.ReadWriter) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return fn(ctx, On(tx))
	}, dal.TxWithAttempts(1))
	if err != nil && !errors.Is(err, consent.ErrSequenceConflict) && s.conflict(err) {
		return fmt.Errorf("%w: %w", consent.ErrSequenceConflict, err)
	}
	return err
}
