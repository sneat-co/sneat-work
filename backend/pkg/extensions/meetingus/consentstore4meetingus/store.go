// Package consentstore4meetingus is the Firestore (dalgo) store of the
// recording-consent streams of consent4meetingus (plan F24).
//
// Paths (all under the client-denied spaces/{s}/ext/meetingus/**):
//
//	spaces/{s}/ext/meetingus/recordingConsents/{digest(product, series, user)}  head
//	spaces/{s}/ext/meetingus/recordingConsents/{digest}/events/{seq}            events (generation 0)
//	spaces/{s}/ext/meetingus/recordingConsents/{digest}/events/g{gen}.{seq}     events (generation gen > 0)
//	spaces/{s}/ext/meetingus/recordingConsents/{digest}/calls/{digest(occ)}     call summaries
//
// The head carries the stream's decisive series summary, its validity, its
// last event, its last "yes" and its recent command ids; a call summary
// document carries the decisive call event of one occurrence
// (consent4meetingus.SeriesDecisive, CallDecisive). A reader decides one
// person's consent for one call from these two small documents (Decisive)
// and a writer appends from them (PR 81 m5, round 2 M3): an Append reads
// the head and the call summaries it changes, never the whole stream, and
// keeps the summaries from the previous ones (both halves are closed under
// appending). Every Append writes the head, the call summaries it changes
// and its events in the caller's transaction, whole documents, never a
// field path. Every read comes before every write.
//
// A stream holds at most MaxEvents events per generation. The room starts
// a new generation (StartGeneration) instead of appending past it: the new
// generation starts with nothing in force (every earlier "yes" is void,
// fail closed) and the old generation's events stay for audit.
package consentstore4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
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
	// format is a corrupt stream (fail closed; PR 81 round 2 m4: heads of
	// the round-1 format are corrupt, no production stream exists).
	SummaryVersion = 2
	// MaxEvents bounds one generation of a stream: an Append that would
	// take it past MaxEvents is ErrStreamFull; the writer starts a new
	// generation (StartGeneration).
	MaxEvents = 1000
	// RecentIDs is how many of a generation's last command ids the head
	// keeps (a retry of a recent command replays from the head alone).
	RecentIDs = 32
)

var (
	// ErrStreamFull: the generation reached MaxEvents (start a new one).
	ErrStreamFull = errors.New("consentstore4meetingus: stream full")
	// ErrCorruptStream: a stored head or event does not match its stream
	// (a missing event, a foreign head, an undecodable annex). Fail closed:
	// the stream cannot be loaded, so nobody on it counts as consenting.
	ErrCorruptStream = errors.New("consentstore4meetingus: corrupt stream")
	// ErrInvalidKey: a stream key part is empty or malformed.
	ErrInvalidKey = errors.New("consentstore4meetingus: invalid stream key")
)

var (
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
// The space id must be one a space key can be built from
// (coretypes.ValidateSpaceID: building one from anything else panics).
func ValidKey(k consent.StreamKey) bool {
	return coretypes.ValidateSpaceID(coretypes.SpaceID(k.Space)) == nil && productPattern.MatchString(k.Product) &&
		partPattern.MatchString(k.Series) && partPattern.MatchString(string(k.User))
}

// HeadKey is the head document of a stream.
func HeadKey(k consent.StreamKey) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(coretypes.SpaceID(k.Space), const4meetingus.ExtensionID, headsCollection,
		digest(k.Product, k.Series, string(k.User)))
}

// EventKey is the event document seq of a stream's first generation.
func EventKey(k consent.StreamKey, seq int) *record.Key { return GenEventKey(k, 0, seq) }

// GenEventKey is the event document seq of generation gen of a stream.
func GenEventKey(k consent.StreamKey, gen, seq int) *record.Key {
	id := strconv.Itoa(seq)
	if gen > 0 {
		id = "g" + strconv.Itoa(gen) + "." + id
	}
	return record.NewKeyWithParentAndID(HeadKey(k), eventsCollection, id)
}

// CallKey is the call summary document of a stream for one occurrence.
func CallKey(k consent.StreamKey, occ consent.OccurrenceID) *record.Key {
	return record.NewKeyWithParentAndID(HeadKey(k), callsCollection, digest(string(occ)))
}

// HeadRecord is a stream's head: its generation and last Seq in it, whose
// stream it is, and its summaries. Invalid is sticky within a generation:
// an event of it is not one the domain accepts (nobody on it consents).
// Last is the generation's latest event, LastYes its latest "yes" (of any
// scope), Recent its last RecentIDs command ids with their Seq.
type HeadRecord struct {
	Product   string         `json:"product" firestore:"product"`
	Series    string         `json:"series" firestore:"series"`
	UserID    string         `json:"userID" firestore:"userID"`
	Gen       int            `json:"gen" firestore:"gen"`
	Seq       int            `json:"seq" firestore:"seq"`
	UpdatedAt time.Time      `json:"updatedAt" firestore:"updatedAt"`
	V         int            `json:"v" firestore:"v"`
	Invalid   bool           `json:"invalid,omitempty" firestore:"invalid,omitempty"`
	Decisive  []EventRecord  `json:"decisive" firestore:"decisive"`
	Last      *EventRecord   `json:"last,omitempty" firestore:"last,omitempty"`
	LastYes   *EventRecord   `json:"lastYes,omitempty" firestore:"lastYes,omitempty"`
	Recent    []RecentRecord `json:"recent,omitempty" firestore:"recent,omitempty"`
}

// RecentRecord is one recent command id and the Seq of its event.
type RecentRecord struct {
	CommandID string `json:"commandID" firestore:"commandID"`
	Seq       int    `json:"seq" firestore:"seq"`
}

// CallRecord is the decisive call summary of one occurrence of a stream's
// generation Gen (a call summary of another generation is ignored).
type CallRecord struct {
	Product    string        `json:"product" firestore:"product"`
	Series     string        `json:"series" firestore:"series"`
	UserID     string        `json:"userID" firestore:"userID"`
	Occurrence string        `json:"occurrence" firestore:"occurrence"`
	Gen        int           `json:"gen" firestore:"gen"`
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

// sameRecord compares two stored events, instants with Equal (an adapter
// may return another location; PR 81 round 2 m5); annexes are not compared.
func sameRecord(a, b EventRecord) bool {
	if !a.OccurrenceStart.Equal(b.OccurrenceStart) || !a.At.Equal(b.At) || !a.ClaimedAt.Equal(b.ClaimedAt) {
		return false
	}
	a.OccurrenceStart, a.At, a.ClaimedAt, a.Annex = time.Time{}, time.Time{}, time.Time{}, Annex{}
	b.OccurrenceStart, b.At, b.ClaimedAt, b.Annex = time.Time{}, time.Time{}, time.Time{}, Annex{}
	return a == b
}

func sameRecords(a, b []EventRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameRecord(a[i], b[i]) {
			return false
		}
	}
	return true
}

func samePtr(a, b *EventRecord) bool {
	return a == nil && b == nil || a != nil && b != nil && sameRecord(*a, *b)
}

func ptr(e *consent.Event) *EventRecord {
	r := toRecord(*e, Annex{})
	return &r
}

func unptr(r *EventRecord) *consent.Event {
	if r == nil {
		return nil
	}
	e := r.event()
	return &e
}

// Stored is one loaded event with its annex.
type Stored struct {
	Event consent.Event
	Annex Annex
}

// Summary is one stream's decisive state for one occurrence, read from its
// head and that occurrence's call summary (Decisive), or from the head
// alone (HeadSummary: Call is empty).
type Summary struct {
	Gen     int
	Seq     int
	Invalid bool
	Last    *consent.Event
	LastYes *consent.Event
	Recent  []RecentRecord
	Series  []consent.Event
	Call    []consent.Event
}

// Events is the summary as a stream for consent4meetingus.Effective (the
// caller checks Closed first: an invalid stream's summary decides nothing).
// Effective decides from it exactly as from the whole generation.
func (s Summary) Events() []consent.Event {
	return consent.Decisive(s.Series, s.Call)
}

// Base is the summary with the last event, renumbered 1..k: a stream
// consent4meetingus.Apply can append to (its decisions equal those of the
// whole generation; the last event clamps instants). The caller adds
// Seq-k to what Apply returns.
func (s Summary) Base() []consent.Event {
	series := s.Series
	if s.Last != nil {
		series = append(slices.Clone(series), *s.Last)
	}
	return consent.Decisive(series, s.Call)
}

// Seen is the Seq of a recent command id (false: not among the last
// RecentIDs commands of the generation).
func (s Summary) Seen(id string) (int, bool) {
	for _, r := range s.Recent {
		if r.CommandID == id {
			return r.Seq, true
		}
	}
	return 0, false
}

// Closed: the generation is invalid; the person counts as not consenting
// to anything until a new generation starts.
func (s Summary) Closed() bool { return s.Invalid }

func summaryOf(h *HeadRecord, call []EventRecord) Summary {
	return Summary{Gen: h.Gen, Seq: h.Seq, Invalid: h.Invalid, Last: unptr(h.Last), LastYes: unptr(h.LastYes), Recent: h.Recent,
		Series: events(h.Decisive), Call: events(call)}
}

// ReadWriter is the store's consent4meetingus.ReadWriter over one dalgo
// read-write transaction. It is not safe for concurrent use (neither is a
// transaction). Every read must come before every write: it refuses a read
// after its own writes (ErrReadAfterWrite) and dalgo (Firestore) refuses
// one after the caller's.
type ReadWriter struct {
	r       dal.ReadTransaction
	tx      dal.ReadwriteTransaction // nil: read only
	heads   map[consent.StreamKey]HeadRecord
	calls   map[consent.StreamKey]map[consent.OccurrenceID][]EventRecord
	written map[consent.StreamKey]bool
}

var _ consent.ReadWriter = (*ReadWriter)(nil)

// On is the ReadWriter over the caller's transaction (plan r4 b-2: a
// withdrawal and the caller's own writes commit together).
func On(tx dal.ReadwriteTransaction) *ReadWriter {
	return &ReadWriter{r: tx, tx: tx, heads: map[consent.StreamKey]HeadRecord{}, calls: map[consent.StreamKey]map[consent.OccurrenceID][]EventRecord{},
		written: map[consent.StreamKey]bool{}}
}

// OnRead is a read-only ReadWriter over tx (the recording interlock's and
// the room's read side): Append is ErrInvalidAppend.
func OnRead(tx dal.ReadTransaction) *ReadWriter {
	return &ReadWriter{r: tx, heads: map[consent.StreamKey]HeadRecord{}, calls: map[consent.StreamKey]map[consent.OccurrenceID][]EventRecord{},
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

func inRange(r EventRecord, h *HeadRecord) bool {
	return r.UserID == h.UserID && r.Seq >= 1 && r.Seq <= h.Seq
}

// checkHead validates a read head (exists: the document exists).
func checkHead(k consent.StreamKey, h *HeadRecord, exists bool) error {
	if !exists {
		*h = HeadRecord{}
		return nil
	}
	ok := h.Product == k.Product && h.Series == k.Series && h.UserID == string(k.User) && h.Gen >= 0 && h.Seq >= 0 && h.Seq <= MaxEvents &&
		(h.Seq == 0 && h.Gen == 0 || h.V == SummaryVersion && h.Last != nil && h.Last.Seq == h.Seq && h.Last.UserID == h.UserID) &&
		(h.LastYes == nil || inRange(*h.LastYes, h) && h.LastYes.Type == string(consent.EventAnswered) && h.LastYes.Answer == string(consent.AnswerYes)) &&
		len(h.Recent) <= RecentIDs
	for _, d := range h.Decisive {
		ok = ok && inRange(d, h)
	}
	for _, r := range h.Recent {
		ok = ok && r.Seq >= 1 && r.Seq <= h.Seq
	}
	if !ok {
		return fmt.Errorf("%w: head of %+v", ErrCorruptStream, k)
	}
	return nil
}

// checkCall validates a read call summary of occ against its head (nil:
// none for the head's generation).
func checkCall(k consent.StreamKey, h *HeadRecord, cr *CallRecord, exists bool, occ consent.OccurrenceID) ([]EventRecord, error) {
	if !exists {
		return nil, nil
	}
	ok := cr.Product == k.Product && cr.Series == k.Series && cr.UserID == string(k.User) && cr.Occurrence == string(occ) && cr.Gen >= 0
	if !ok {
		return nil, fmt.Errorf("%w: call summary %s of %+v", ErrCorruptStream, occ, k)
	}
	if cr.Gen != h.Gen {
		return nil, nil // an earlier generation's: nothing in force
	}
	for _, d := range cr.Decisive {
		ok = ok && inRange(d, h)
	}
	if !ok || len(cr.Decisive) > 1 {
		return nil, fmt.Errorf("%w: call summary %s of %+v", ErrCorruptStream, occ, k)
	}
	return cr.Decisive, nil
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
	rw.heads[k] = h
	return h, nil
}

// Head implements consent4meetingus.ReadWriter.
func (rw *ReadWriter) Head(ctx context.Context, k consent.StreamKey) (int, error) {
	h, err := rw.head(ctx, k)
	return h.Seq, err
}

// HeadSummary is the stream's summary from its head alone (no call
// summary): what a series-scoped writer needs.
func (rw *ReadWriter) HeadSummary(ctx context.Context, k consent.StreamKey) (Summary, error) {
	h, err := rw.head(ctx, k)
	if err != nil {
		return Summary{}, err
	}
	return summaryOf(&h, nil), nil
}

func (rw *ReadWriter) keepCall(k consent.StreamKey, occ consent.OccurrenceID, call []EventRecord) {
	if rw.calls[k] == nil {
		rw.calls[k] = map[consent.OccurrenceID][]EventRecord{}
	}
	rw.calls[k][occ] = call
}

// Decisive reads the summaries of the streams of users (base with each
// user) for occurrence occ: two small documents per stream, one GetMulti,
// whatever a stream's length (the recording gate's, the views' and the
// writers' read side). Each stream's head counts as read (an Append to it
// is checked against it).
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
		h := &heads[i]
		if err := checkHead(k, h, recs[2*i].Exists()); err != nil {
			return nil, err
		}
		call, err := checkCall(k, h, &calls[i], recs[2*i+1].Exists(), occ)
		if err != nil {
			return nil, err
		}
		rw.heads[k] = *h
		rw.keepCall(k, occ, call)
		out[k.User] = summaryOf(h, call)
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

// LoadStored is Load (of the current generation) with every event's annex:
// the audit and repair read, never a request's (it reads up to MaxEvents
// documents).
//
// It checks the head's summaries against the events it loaded (a summary
// that does not match its stream is a corrupt stream: fail closed).
func (rw *ReadWriter) LoadStored(ctx context.Context, k consent.StreamKey) ([]Stored, error) {
	h, err := rw.head(ctx, k)
	n := h.Seq
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	data := make([]EventRecord, n)
	recs := make([]record.Record, n)
	for i := range recs {
		recs[i] = record.NewRecordWithData(GenEventKey(k, h.Gen, i+1), &data[i])
	}
	if err := rw.r.GetMulti(ctx, recs); err != nil {
		return nil, err
	}
	out := make([]Stored, n)
	all := make([]consent.Event, n)
	for i, rec := range recs {
		if !rec.Exists() || data[i].Seq != i+1 || data[i].UserID != string(k.User) {
			return nil, fmt.Errorf("%w: event %d of %+v", ErrCorruptStream, i+1, k)
		}
		out[i] = Stored{Event: data[i].event(), Annex: data[i].Annex}
		all[i] = out[i].Event
	}
	want := summarise(HeadRecord{UserID: string(k.User)}, all)
	if !sameRecords(want.Decisive, h.Decisive) || want.Invalid != h.Invalid || !samePtr(want.Last, h.Last) || !samePtr(want.LastYes, h.LastYes) ||
		!slices.Equal(want.Recent, h.Recent) {
		return nil, fmt.Errorf("%w: the head's summary does not match %+v", ErrCorruptStream, k)
	}
	return out, nil
}

// summarise is the head after events following prev (prev's summaries,
// not its whole stream: both halves are closed under appending).
func summarise(prev HeadRecord, evs []consent.Event) HeadRecord {
	h := prev
	user := consent.UserID(prev.UserID)
	for i := range evs {
		e := evs[i]
		h.Invalid = h.Invalid || !consent.ValidEvent(e, user)
		if e.Type == consent.EventAnswered && e.Answer == consent.AnswerYes {
			h.LastYes = ptr(&e)
		}
		h.Recent = append(h.Recent, RecentRecord{CommandID: e.CommandID, Seq: e.Seq})
	}
	if n := len(h.Recent); n > RecentIDs {
		h.Recent = slices.Clone(h.Recent[n-RecentIDs:])
	}
	h.Decisive = records(consent.SeriesDecisive(append(events(prev.Decisive), evs...)))
	h.Last = ptr(&evs[len(evs)-1])
	return h
}

// Append implements consent4meetingus.ReadWriter (no annex).
func (rw *ReadWriter) Append(ctx context.Context, k consent.StreamKey, expectedSeq int, events []consent.Event) error {
	return rw.AppendStored(ctx, k, expectedSeq, events, nil, time.Time{})
}

// AppendStored is Append with an annex per event (annexes may be shorter
// than events: the rest have none) and the head's update instant (zero:
// the last event's At). It reads the head (unless read) and the call
// summaries it changes (unless read), never the whole stream.
func (rw *ReadWriter) AppendStored(ctx context.Context, k consent.StreamKey, expectedSeq int, events []consent.Event, annexes []Annex, at time.Time) error {
	return rw.write(ctx, k, expectedSeq, events, annexes, at, false)
}

// StartGeneration ends the stream's current generation (whose head is
// expectedSeq) and starts the next with events (Seq 1..n): nothing of the
// earlier generation is in force in it (every "yes" is void: fail closed);
// the earlier events stay for audit. The room starts one instead of
// appending past MaxEvents or to an invalid generation (PR 81 round 2 M3).
func (rw *ReadWriter) StartGeneration(ctx context.Context, k consent.StreamKey, expectedSeq int, events []consent.Event, annexes []Annex, at time.Time) error {
	return rw.write(ctx, k, expectedSeq, events, annexes, at, true)
}

func (rw *ReadWriter) write(ctx context.Context, k consent.StreamKey, expectedSeq int, evs []consent.Event, annexes []Annex, at time.Time, next bool) error {
	if rw.tx == nil || rw.written[k] || len(evs) == 0 || expectedSeq < 0 || len(annexes) > len(evs) {
		return consent.ErrInvalidAppend
	}
	h, read := rw.heads[k]
	if !read {
		var err error // the head read an Append does first
		if h, err = rw.head(ctx, k); err != nil {
			return err
		}
	}
	if h.Seq != expectedSeq {
		return consent.ErrSequenceConflict
	}
	first := expectedSeq + 1
	prev := h
	prev.UserID = string(k.User) // an empty stream's head is the zero head
	if next {
		first, prev = 1, HeadRecord{Product: k.Product, Series: k.Series, UserID: string(k.User), Gen: h.Gen + 1}
	}
	for i, e := range evs {
		if e.Seq != first+i {
			return consent.ErrSequenceGap
		}
	}
	n := first - 1 + len(evs)
	if n > MaxEvents {
		return fmt.Errorf("%w: %d events", ErrStreamFull, n)
	}
	// the previous call summaries of the occurrences these events touch
	var touched, missingOcc []consent.OccurrenceID
	var missing []record.Record
	var missingData []*CallRecord
	for _, e := range evs {
		o := e.Scope.Occurrence
		if !consent.CallLevel(e, o) || slices.Contains(touched, o) {
			continue
		}
		touched = append(touched, o)
		if _, ok := rw.calls[k][o]; !ok && !next {
			cr := &CallRecord{}
			missing, missingData = append(missing, record.NewRecordWithData(CallKey(k, o), cr)), append(missingData, cr)
			missingOcc = append(missingOcc, o)
		}
	}
	if len(missing) > 0 {
		if err := rw.readable(k); err != nil { // another stream written in this transaction
			return err
		}
		if err := rw.r.GetMulti(ctx, missing); err != nil {
			return err
		}
		for i, rec := range missing {
			call, err := checkCall(k, &h, missingData[i], rec.Exists(), missingOcc[i])
			if err != nil {
				return err
			}
			rw.keepCall(k, missingOcc[i], call)
		}
	}
	if at.IsZero() {
		at = evs[len(evs)-1].At
	}
	nh := summarise(prev, evs)
	nh.Product, nh.Series, nh.UserID = k.Product, k.Series, string(k.User)
	nh.Seq, nh.UpdatedAt, nh.V = n, consent.Normalize(at), SummaryVersion
	recs := make([]record.Record, 0, len(evs)+len(touched)+1)
	recs = append(recs, record.NewRecordWithData(HeadKey(k), &nh))
	for _, o := range touched {
		var prevCall []consent.Event
		if !next {
			prevCall = events(rw.calls[k][o])
		}
		recs = append(recs, record.NewRecordWithData(CallKey(k, o), &CallRecord{Product: k.Product, Series: k.Series, UserID: string(k.User),
			Occurrence: string(o), Gen: nh.Gen, Decisive: records(consent.CallDecisive(append(prevCall, evs...), o))}))
	}
	for i, e := range evs {
		var a Annex
		if i < len(annexes) {
			a = annexes[i]
		}
		r := toRecord(e, a)
		recs = append(recs, record.NewRecordWithData(GenEventKey(k, nh.Gen, e.Seq), &r))
	}
	rw.written[k] = true // from here on the transaction writes: no more reads
	rw.heads[k] = nh
	return rw.tx.SetMulti(ctx, recs)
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
