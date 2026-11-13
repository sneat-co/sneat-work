// Package consentstore4meetingus is the Firestore (dalgo) store of the
// recording-consent streams of consent4meetingus (plan F24).
//
// Paths (all under the client-denied spaces/{s}/ext/meetingus/**):
//
//	spaces/{s}/ext/meetingus/recordingConsents/{digest(product, series, user)}  head
//	spaces/{s}/ext/meetingus/recordingConsents/{digest}/events/{seq}            events
//	spaces/{s}/ext/meetingus/recordingConsents/{digest}/calls/{digest(occ)}     call summaries
//
// The head carries the stream's decisive series summary and its validity,
// a call summary document the decisive call events of one occurrence
// (consent4meetingus.SeriesDecisive, CallDecisive), so a reader decides
// one person's consent for one call from two small documents (Decisive)
// instead of the whole stream (PR 81 m5). Every Append writes the head,
// the call summaries it changes and its events in the caller's
// transaction, whole documents, never a field path, recomputing the
// summaries from the whole stream it read. Every read comes before every
// write.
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
	callsCollection  = "calls"
	// SummaryVersion is the head's summary format; a head of another
	// format is a corrupt stream (fail closed).
	SummaryVersion = 1
	// MaxEvents bounds a stream for every event that is not blocking: an
	// Append that would take the stream past it is ErrStreamFull. A
	// refusal or a withdrawal is stored up to HardMaxEvents.
	MaxEvents = 1000
	// HardMaxEvents bounds every stream (one Load reads at most this many
	// documents). Past it even a withdrawal fails (ErrStreamFull).
	HardMaxEvents = 2000
	// YesCap is the last head a "yes" (an ask and its answer) may still be
	// appended to: MaxEvents leaves it room. A stream past YesCap is Closed:
	// nobody on it consents, so a reduction it can no longer take (past
	// HardMaxEvents) changes nothing (PR 81 M2).
	YesCap = MaxEvents - 2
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

// ValidKey reports whether k is a stream key the store accepts (every
// writer of a stream, the room and the membership-end withdrawer, checks
// its keys with this one rule; PR 81 M3).
func ValidKey(k consent.StreamKey) bool {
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

// CallKey is the call summary document of a stream for one occurrence.
func CallKey(k consent.StreamKey, occ consent.OccurrenceID) *record.Key {
	return record.NewKeyWithParentAndID(HeadKey(k), callsCollection, digest(string(occ)))
}

// HeadRecord is a stream's head: its last Seq, whose stream it is, and its
// decisive series summary. Invalid is sticky: the whole stream was not a
// valid consent4meetingus stream when last written (nobody on it consents).
// Last is the stream's latest event (a reduction identical to it is a
// no-op the room answers from the head alone).
type HeadRecord struct {
	Product   string        `json:"product" firestore:"product"`
	Series    string        `json:"series" firestore:"series"`
	UserID    string        `json:"userID" firestore:"userID"`
	Seq       int           `json:"seq" firestore:"seq"`
	UpdatedAt time.Time     `json:"updatedAt" firestore:"updatedAt"`
	V         int           `json:"v" firestore:"v"`
	Invalid   bool          `json:"invalid,omitempty" firestore:"invalid,omitempty"`
	Decisive  []EventRecord `json:"decisive" firestore:"decisive"`
	Last      *EventRecord  `json:"last,omitempty" firestore:"last,omitempty"`
}

// CallRecord is the decisive call summary of one occurrence of a stream.
type CallRecord struct {
	Product    string        `json:"product" firestore:"product"`
	Series     string        `json:"series" firestore:"series"`
	UserID     string        `json:"userID" firestore:"userID"`
	Occurrence string        `json:"occurrence" firestore:"occurrence"`
	Decisive   []EventRecord `json:"decisive" firestore:"decisive"`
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
	// AskedAt is when the request an ask event records was made (the
	// event's At is when it was answered; its OccurrenceStart is the call
	// the request showed).
	AskedAt *time.Time `json:"askedAt,omitempty" firestore:"askedAt,omitempty"`
	// Held: a refusal or withdrawal the room held first (it could not be
	// stored when made) and stored later; the event's ClaimedAt is when it
	// was made.
	Held bool `json:"held,omitempty" firestore:"held,omitempty"`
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

func records(evs []consent.Event) []EventRecord {
	out := make([]EventRecord, len(evs))
	for i, e := range evs {
		out[i] = toRecord(e, Annex{})
	}
	return out
}

func events(recs []EventRecord) []consent.Event {
	out := make([]consent.Event, len(recs))
	for i, r := range recs {
		out[i] = r.event()
	}
	return out
}

// Stored is one loaded event with its annex.
type Stored struct {
	Event consent.Event
	Annex Annex
}

// Summary is one stream's decisive state for one occurrence, read from its
// head and that occurrence's call summary (Decisive).
type Summary struct {
	Seq     int
	Invalid bool
	Last    *consent.Event
	Series  []consent.Event
	Call    []consent.Event
}

// Events is the summary as a stream for consent4meetingus.Effective (the
// caller checks Closed first: an invalid stream's summary decides nothing).
func (s Summary) Events() []consent.Event {
	return consent.Decisive(s.Series, s.Call)
}

// Closed: the stream takes no more "yes" (YesCap) or is invalid; the
// person counts as not consenting to anything (PR 81 M2).
func (s Summary) Closed() bool { return s.Invalid || s.Seq > YesCap }

// ReadWriter is the store's consent4meetingus.ReadWriter over one dalgo
// read-write transaction. It is not safe for concurrent use (neither is a
// transaction). Every read must come before every write: it refuses a read
// after its own writes (ErrReadAfterWrite) and dalgo (Firestore) refuses
// one after the caller's.
type ReadWriter struct {
	r       dal.ReadTransaction
	tx      dal.ReadwriteTransaction // nil: read only
	reads   map[consent.StreamKey]int
	loaded  map[consent.StreamKey][]consent.Event
	written map[consent.StreamKey]bool
}

var _ consent.ReadWriter = (*ReadWriter)(nil)

// On is the ReadWriter over the caller's transaction (plan r4 b-2: a
// withdrawal and the caller's own writes commit together).
func On(tx dal.ReadwriteTransaction) *ReadWriter {
	return &ReadWriter{r: tx, tx: tx, reads: map[consent.StreamKey]int{}, loaded: map[consent.StreamKey][]consent.Event{},
		written: map[consent.StreamKey]bool{}}
}

// OnRead is a read-only ReadWriter over tx (the recording interlock's and
// the room's read side): Append is ErrInvalidAppend.
func OnRead(tx dal.ReadTransaction) *ReadWriter {
	return &ReadWriter{r: tx, reads: map[consent.StreamKey]int{}, loaded: map[consent.StreamKey][]consent.Event{},
		written: map[consent.StreamKey]bool{}}
}

func (rw *ReadWriter) readable(k consent.StreamKey) error {
	if len(rw.written) > 0 {
		return consent.ErrReadAfterWrite
	}
	if !ValidKey(k) {
		return fmt.Errorf("%w: %+v", ErrInvalidKey, k)
	}
	return nil
}

// checkHead validates a read head (exists: the document exists).
func checkHead(k consent.StreamKey, h *HeadRecord, exists bool) error {
	if !exists {
		*h = HeadRecord{}
		return nil
	}
	ok := h.Product == k.Product && h.Series == k.Series && h.UserID == string(k.User) && h.Seq >= 0 && h.Seq <= HardMaxEvents &&
		(h.Seq == 0 || h.V == SummaryVersion && h.Last != nil && h.Last.Seq == h.Seq && h.Last.UserID == h.UserID)
	for _, d := range h.Decisive {
		ok = ok && d.UserID == h.UserID && d.Seq >= 1 && d.Seq <= h.Seq
	}
	if !ok {
		return fmt.Errorf("%w: head of %+v", ErrCorruptStream, k)
	}
	return nil
}

func (rw *ReadWriter) head(ctx context.Context, k consent.StreamKey) (HeadRecord, error) {
	if err := rw.readable(k); err != nil {
		return HeadRecord{}, err
	}
	var h HeadRecord
	rec := record.NewRecordWithData(HeadKey(k), &h)
	if err := rw.r.GetMulti(ctx, []record.Record{rec}); err != nil { // GetMulti: a missing head is no error
		return HeadRecord{}, err
	}
	if err := checkHead(k, &h, rec.Exists()); err != nil {
		return HeadRecord{}, err
	}
	rw.reads[k] = h.Seq
	return h, nil
}

// Head implements consent4meetingus.ReadWriter.
func (rw *ReadWriter) Head(ctx context.Context, k consent.StreamKey) (int, error) {
	h, err := rw.head(ctx, k)
	return h.Seq, err
}

// Decisive reads the summaries of the streams of users (base with each
// user) for occurrence occ: two small documents per stream, one GetMulti,
// whatever a stream's length (the recording gate's and the views' read
// side). Each stream's head counts as read (an Append to it is checked
// against it).
func (rw *ReadWriter) Decisive(ctx context.Context, base consent.StreamKey, users []consent.UserID, occ consent.OccurrenceID) (map[consent.UserID]Summary, error) {
	heads := make([]HeadRecord, len(users))
	calls := make([]CallRecord, len(users))
	recs := make([]record.Record, 0, 2*len(users))
	keys := make([]consent.StreamKey, len(users))
	for i, u := range users {
		keys[i] = base
		keys[i].User = u
		if err := rw.readable(keys[i]); err != nil {
			return nil, err
		}
		recs = append(recs, record.NewRecordWithData(HeadKey(keys[i]), &heads[i]), record.NewRecordWithData(CallKey(keys[i], occ), &calls[i]))
	}
	if err := rw.r.GetMulti(ctx, recs); err != nil {
		return nil, err
	}
	out := make(map[consent.UserID]Summary, len(users))
	for i, k := range keys {
		h, cr := &heads[i], &calls[i]
		if err := checkHead(k, h, recs[2*i].Exists()); err != nil {
			return nil, err
		}
		call := []EventRecord(nil)
		if recs[2*i+1].Exists() {
			ok := cr.Product == k.Product && cr.Series == k.Series && cr.UserID == string(k.User) && cr.Occurrence == string(occ)
			for _, d := range cr.Decisive {
				ok = ok && d.UserID == h.UserID && d.Seq >= 1 && d.Seq <= h.Seq
			}
			if !ok {
				return nil, fmt.Errorf("%w: call summary %s of %+v", ErrCorruptStream, occ, k)
			}
			call = cr.Decisive
		}
		sum := Summary{Seq: h.Seq, Invalid: h.Invalid, Series: events(h.Decisive), Call: events(call)}
		if h.Last != nil {
			last := h.Last.event()
			sum.Last = &last
		}
		rw.reads[k] = h.Seq
		out[k.User] = sum
	}
	return out, nil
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
//
// It checks the head's summary against the events it loaded (a summary
// that does not match its stream is a corrupt stream: fail closed).
func (rw *ReadWriter) LoadStored(ctx context.Context, k consent.StreamKey) ([]Stored, error) {
	h, err := rw.head(ctx, k)
	n := h.Seq
	if err != nil {
		return nil, err
	}
	if n == 0 {
		rw.loaded[k] = nil
		return nil, nil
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
	all := make([]consent.Event, n)
	for i, st := range out {
		all[i] = st.Event
	}
	want := records(consent.SeriesDecisive(all))
	same := len(want) == len(h.Decisive) && h.Invalid == !consent.ValidStream(all, k.User) && *h.Last == toRecord(all[n-1], Annex{})
	for i := 0; same && i < len(want); i++ {
		same = want[i] == h.Decisive[i]
	}
	if !same {
		return nil, fmt.Errorf("%w: the head's summary does not match %+v", ErrCorruptStream, k)
	}
	rw.loaded[k] = all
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
		var hr HeadRecord
		if hr, err = rw.head(ctx, k); err != nil {
			return err
		}
		h = hr.Seq
	}
	if h != expectedSeq {
		return consent.ErrSequenceConflict
	}
	prev, loaded := rw.loaded[k]
	if !loaded { // the summaries are recomputed from the whole stream
		if _, err := rw.LoadStored(ctx, k); err != nil {
			return err
		}
		prev = rw.loaded[k]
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
	all := append(append([]consent.Event{}, prev...), events...)
	last := toRecord(all[n-1], Annex{})
	recs := make([]record.Record, 0, 2*len(events)+1)
	recs = append(recs, record.NewRecordWithData(HeadKey(k), &HeadRecord{Product: k.Product, Series: k.Series, UserID: string(k.User), Seq: n,
		UpdatedAt: consent.Normalize(at), V: SummaryVersion, Invalid: !consent.ValidStream(all, k.User),
		Decisive: records(consent.SeriesDecisive(all)), Last: &last}))
	touched := map[consent.OccurrenceID]bool{}
	for _, e := range events {
		if o := e.Scope.Occurrence; (e.Type == consent.EventAnswered || e.Type == consent.EventWithdrawn) && e.Scope.Kind == consent.ScopeCall && !touched[o] {
			touched[o] = true
			recs = append(recs, record.NewRecordWithData(CallKey(k, o), &CallRecord{Product: k.Product, Series: k.Series, UserID: string(k.User),
				Occurrence: string(o), Decisive: records(consent.CallDecisive(all, o))}))
		}
	}
	for i, e := range events {
		var a Annex
		if i < len(annexes) {
			a = annexes[i]
		}
		r := toRecord(e, a)
		recs = append(recs, record.NewRecordWithData(EventKey(k, e.Seq), &r))
	}
	rw.written[k] = true // from here on the transaction writes: no more reads
	rw.loaded[k], rw.reads[k] = all, n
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
