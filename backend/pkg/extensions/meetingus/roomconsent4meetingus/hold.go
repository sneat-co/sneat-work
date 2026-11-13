package roomconsent4meetingus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// A hold is the room's minimal record of the refusals and withdrawals it
// could not store in a person's streams (the authority, the schedule or the
// store failed; PR 81 M2). There is one hold per person in a space and
// product (PR 81 round 2 M1), and every entry carries its scope:
//
//   - a series entry (a series "no" or withdrawal in a series the room could
//     read) blocks recording of the person in EVERY meeting of that series,
//     and their view of each;
//   - a call entry (a call "no" or withdrawal) blocks that call;
//   - an entry of unknown scope (the meeting's schedule, hence its series,
//     could not be read) blocks the person in every meeting of the space.
//
// The hold keeps at most one entry per series, per call and per meeting of
// unknown scope (the newest wins within a key); series entries and entries
// of unknown scope are never evicted; call entries beyond MaxCallHoldEntries
// evict the oldest call entry (PR 81 round 2 m3).
//
// A hold is written only for a meeting whose room exists and whose current
// gate knows the person (a credential, an open admission or a connection);
// otherwise the 503 says held=false (PR 81 round 2 m2). It needs neither
// the authority nor the schedule: an outage of those still holds.
//
// The next answer transaction of the person that succeeds in a meeting of a
// series stores that series' entries, the entries of that meeting and the
// entries of unknown scope of that meeting in the stream (in the order they
// were made, before its own answer), and removes them from the hold. An
// entry already in force appends nothing. An entry older than a "yes" the
// person gave later in the same scope does not revoke that "yes": it is
// kept as an audit record (recordingConsentHoldAudit) and changes nothing
// (PR 81 round 2 m1). "Later" needs both the stream's order and the server
// clock: the yes's (generation, Seq) is past the stream head the hold read
// when it was written, and the yes was claimed after the entry was made;
// when they disagree, or the head is unknown, the entry is applied (round 3
// m1, round 4 m1: fail closed).

const (
	holdsCollection     = "recordingConsentHolds"
	holdAuditCollection = "recordingConsentHoldAudit"
	// MaxCallHoldEntries bounds the call entries of a hold (the oldest is
	// evicted; series entries and entries of unknown scope never are).
	MaxCallHoldEntries = 16
	// MaxAppliedSeries bounds the series an unresolved entry of unknown
	// scope is stored in (past it, it keeps blocking: fail closed).
	MaxAppliedSeries = 32
	// maxResolve bounds the schedules one request reads to resolve entries
	// of unknown scope (the rest wait for the next request).
	maxResolve = 4
)

// HoldKey is the hold of user in loc's space and product:
// spaces/{s}/ext/meetingus/recordingConsentHolds/{digest(product, user)}.
func HoldKey(loc room4meetingus.Location, userID string) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(loc.SpaceID, const4meetingus.ExtensionID, holdsCollection, digest(string(loc.Product), userID))
}

// HoldAuditKey is the audit record of a held reduction that was not applied
// (a later "yes" in its scope came first).
func HoldAuditKey(loc room4meetingus.Location, userID, commandID string) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(loc.SpaceID, const4meetingus.ExtensionID, holdAuditCollection,
		digest(string(loc.Product), userID, commandID))
}

// HoldScope is what a held entry reduces.
type HoldScope string

// Hold scopes.
const (
	HoldSeries HoldScope = "series" // Series
	HoldCall   HoldScope = "call"   // the call MeetingID (of Series)
	// HoldUnknown: the series of MeetingID could not be read; it blocks
	// the person in every meeting of the space.
	HoldUnknown HoldScope = "unknown"
)

// HoldEntry is one held reduction: its scope, the answer's command id (a
// retry of the same body stores it once), its choice, when it was made and
// the stream state it was based on (BasedOnSeq -1: unknown).
type HoldEntry struct {
	Scope      HoldScope `json:"scope" firestore:"scope"`
	Series     string    `json:"series,omitempty" firestore:"series,omitempty"`
	MeetingID  string    `json:"meetingID" firestore:"meetingID"`
	CommandID  string    `json:"commandID" firestore:"commandID"`
	Choice     Choice    `json:"choice" firestore:"choice"`
	At         time.Time `json:"at" firestore:"at"`
	BasedOnGen int       `json:"basedOnGen" firestore:"basedOnGen"`
	BasedOnSeq int       `json:"basedOnSeq" firestore:"basedOnSeq"`
	// AppliedIn (an entry of unknown scope whose meeting the room cannot
	// resolve): the series it was stored in as a series withdrawal, by an
	// answer of the person there; it no longer blocks those series (their
	// streams do), and blocks every other one (at most MaxAppliedSeries).
	AppliedIn []string `json:"appliedIn,omitempty" firestore:"appliedIn,omitempty"`
}

func (e HoldEntry) seriesLevel() bool { return e.Choice == NoSeries || e.Choice == WithdrawSeries }

// key is what the newest entry wins within: a series, a call, or a meeting
// of unknown scope at the series or the call level.
func (e HoldEntry) key() string {
	switch {
	case e.Scope == HoldSeries:
		return "series:" + e.Series
	case e.Scope == HoldCall:
		return "call:" + e.MeetingID
	case e.seriesLevel():
		return "unknown-series:" + e.MeetingID
	}
	return "unknown-call:" + e.MeetingID
}

// relevant: the entry blocks meetingID of series (one of unknown scope
// blocks every meeting of the space, except in the series it was stored in
// already: AppliedIn).
func (e HoldEntry) relevant(series, meetingID string) bool {
	return e.Scope == HoldUnknown && (e.MeetingID == meetingID || !slices.Contains(e.AppliedIn, series)) ||
		e.Scope == HoldSeries && e.Series == series || e.Scope == HoldCall && e.MeetingID == meetingID
}

// elsewhere: an entry of unknown scope of another meeting than meetingID
// (its series could not be resolved; it is stored here as a series
// withdrawal).
func (e HoldEntry) elsewhere(meetingID string) bool {
	return e.Scope == HoldUnknown && e.MeetingID != meetingID
}

// storable: an answer transaction in meetingID of series stores the entry
// (one of unknown scope of another meeting: as a series withdrawal of
// series, while AppliedIn has room).
func (e HoldEntry) storable(series, meetingID string) bool {
	return e.Scope == HoldSeries && e.Series == series || e.Scope != HoldSeries && e.MeetingID == meetingID ||
		e.elsewhere(meetingID) && !slices.Contains(e.AppliedIn, series) && len(e.AppliedIn) < MaxAppliedSeries
}

// HoldRecord is a person's held reductions in a space and product.
type HoldRecord struct {
	Product string      `json:"product" firestore:"product"`
	UserID  string      `json:"userID" firestore:"userID"`
	Entries []HoldEntry `json:"entries" firestore:"entries"`
}

func (h *HoldRecord) of(loc room4meetingus.Location, userID string) bool {
	return h.Product == string(loc.Product) && h.UserID == userID
}

// blocks: the hold blocks meetingID of series (a hold naming someone else
// is corrupt and blocks too: fail closed).
func (h *HoldRecord) blocks(series, meetingID string) bool {
	for _, e := range h.Entries {
		if e.relevant(series, meetingID) {
			return true
		}
	}
	return false
}

// with is the hold with e added: the newest wins within its key; the
// oldest call entry is evicted past MaxCallHoldEntries.
func (h HoldRecord) with(e HoldEntry) HoldRecord {
	out := HoldRecord{Product: h.Product, UserID: h.UserID, Entries: make([]HoldEntry, 0, len(h.Entries)+1)}
	calls := 0
	for _, x := range h.Entries {
		if x.key() != e.key() {
			out.Entries = append(out.Entries, x)
			if x.Scope == HoldCall {
				calls++
			}
		}
	}
	out.Entries = append(out.Entries, e)
	if e.Scope == HoldCall && calls >= MaxCallHoldEntries {
		for i, x := range out.Entries {
			if x.Scope == HoldCall {
				out.Entries = append(out.Entries[:i], out.Entries[i+1:]...)
				break
			}
		}
	}
	return out
}

// HoldAuditRecord is a held reduction that was not applied: the person
// gave a "yes" in its scope after it (LaterYesSeq in generation Gen).
type HoldAuditRecord struct {
	Product     string    `json:"product" firestore:"product"`
	UserID      string    `json:"userID" firestore:"userID"`
	Series      string    `json:"series" firestore:"series"`
	Entry       HoldEntry `json:"entry" firestore:"entry"`
	Gen         int       `json:"gen" firestore:"gen"`
	LaterYesSeq int       `json:"laterYesSeq" firestore:"laterYesSeq"`
	DecidedAt   time.Time `json:"decidedAt" firestore:"decidedAt"`
}

// readHolds reads the holds of users in loc's space and product. A hold
// that names someone else is corrupt: it blocks everything (fail closed).
func readHolds(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, users []consent.UserID) (map[consent.UserID]HoldRecord, error) {
	data := make([]HoldRecord, len(users))
	recs := make([]record.Record, len(users))
	for i, u := range users {
		recs[i] = record.NewRecordWithData(HoldKey(loc, string(u)), &data[i])
	}
	if err := tx.GetMulti(ctx, recs); err != nil {
		return nil, err
	}
	out := make(map[consent.UserID]HoldRecord, len(users))
	for i, u := range users {
		switch {
		case !recs[i].Exists():
			out[u] = HoldRecord{}
		case !data[i].of(loc, string(u)):
			out[u] = HoldRecord{Entries: []HoldEntry{{Scope: HoldUnknown}}}
		default:
			out[u] = data[i]
		}
	}
	return out, nil
}

// reductionCommand is the domain command of a refusal or withdrawal in the
// room's meeting.
func reductionCommand(id string, choice Choice, user consent.UserID, occ consent.Occurrence, at time.Time, d consent.Disclosure) consent.Command {
	cmd := consent.Command{ID: id, User: user, At: at, Cause: consent.Cause{Kind: consent.CauseUser, By: user}, Disclosure: d}
	switch choice {
	case NoSeries:
		cmd.Type, cmd.Answer, cmd.Scope = consent.CmdAnswer, consent.AnswerNo, consent.Scope{Kind: consent.ScopeNone}
	case NoCall:
		cmd.Type, cmd.Answer, cmd.Scope, cmd.OccurrenceStart = consent.CmdAnswer, consent.AnswerNo, consent.Scope{Kind: consent.ScopeCall, Occurrence: occ.ID}, occ.Start
	case WithdrawSeries:
		cmd.Type, cmd.Scope = consent.CmdWithdraw, consent.Scope{Kind: consent.ScopeSeries}
	default: // WithdrawCall
		cmd.Type, cmd.Scope = consent.CmdWithdraw, consent.Scope{Kind: consent.ScopeCall, Occurrence: occ.ID}
	}
	return cmd
}

// NotPersistedError is a refusal or withdrawal the room could not store
// (it wraps consent4meetingus.ErrBlockingNotPersisted and
// room4meetingus.ErrServiceUnavailable). Held: the room holds it, so the
// meeting is not recorded with the person in it; either way the client
// must retry the same body until it is stored.
type NotPersistedError struct {
	Held bool
	Err  error
}

func (e *NotPersistedError) Error() string {
	return fmt.Sprintf("%v: %v (held: %v)", consent.ErrBlockingNotPersisted, e.Err, e.Held)
}

// Unwrap lets errors.Is find ErrBlockingNotPersisted, ErrServiceUnavailable
// and the cause.
func (e *NotPersistedError) Unwrap() []error {
	return []error{consent.ErrBlockingNotPersisted, room4meetingus.ErrServiceUnavailable, e.Err}
}

// attempt is what the failed answer attempts learnt: the series (when the
// schedule was read).
type attempt struct {
	series string
}

// StopsRecording is the recording interlock's rule for an answer's error
// (F25; see "Obligations of the recording interlock" in the README): any
// refusal or withdrawal that was not persisted, held or not, must stop an
// ongoing recording of the person and block starting one until a retry of
// the same body is stored. Held tells only whether the room's own gate
// already blocks; with held=false nothing on the server does.
func StopsRecording(err error) bool { return errors.Is(err, consent.ErrBlockingNotPersisted) }

// hold writes a held reduction in a transaction of its own. It reads the
// room, its current gate and the person's hold, and writes the hold only
// when the room exists and its gate knows the person (else
// errNotHoldable: held=false). When the series is known it also reads,
// best effort, the person's stream head in the same transaction and records
// it as the entry's BasedOnGen/BasedOnSeq (PR 81 round 4 m1): a "yes"
// committed before the hold is written is then never counted as later than
// the entry, and one committed after it conflicts with this transaction or
// passes held() first. An unreadable head records -1 (always applied).
func (s *Service) hold(ctx context.Context, req AnswerRequest, id string, at attempt) error {
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var h HoldRecord
		room := &room4meetingus.RoomRecord{}
		roomRec := record.NewRecordWithData(room4meetingus.RoomKey(req.Location), room)
		rec := record.NewRecordWithData(HoldKey(req.Location, req.UserID), &h)
		if err := tx.GetMulti(ctx, []record.Record{roomRec, rec}); err != nil {
			return err
		}
		if !roomRec.Exists() || room.CurrentEpoch < 1 {
			return errNotHoldable
		}
		gate := &room4meetingus.GateRecord{}
		gateRec := record.NewRecordWithData(room4meetingus.EpochKey(req.Location, room.CurrentEpoch), gate)
		if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
			return err
		}
		if users, _ := population(gate); !gateRec.Exists() || !slices.Contains(users, consent.UserID(req.UserID)) {
			return errNotHoldable
		}
		if !rec.Exists() {
			h = HoldRecord{Product: string(req.Product), UserID: req.UserID}
		} else if !h.of(req.Location, req.UserID) {
			return errors.New("roomconsent4meetingus: a hold of someone else")
		}
		for _, e := range h.Entries {
			if e.CommandID == id {
				return nil
			}
		}
		e := HoldEntry{Scope: HoldUnknown, MeetingID: req.MeetingID, CommandID: id, Choice: req.Choice, At: consent.Normalize(s.room.Now()), BasedOnSeq: -1}
		if at.series != "" {
			e.Series, e.Scope = at.series, HoldCall
			if e.seriesLevel() {
				e.Scope = HoldSeries
			}
			if sum, err := consentstore4meetingus.OnRead(tx).HeadSummary(ctx, streamKey(req.Location, at.series, req.UserID)); err == nil {
				e.BasedOnGen, e.BasedOnSeq = sum.Gen, sum.Seq
			}
		}
		h = h.with(e)
		return tx.SetMulti(ctx, []record.Record{record.NewRecordWithData(rec.Key(), &h)})
	})
}

// unresolved: the hold has an entry of unknown scope of another meeting
// than meetingID (resolveUnknown may re-scope it).
func (h *HoldRecord) unresolved(meetingID string) bool {
	for _, e := range h.Entries {
		if e.elsewhere(meetingID) {
			return true
		}
	}
	return false
}

// held: an entry of unknown scope of another meeting blocks meetingID of
// series: the person's choice there could not be resolved to its series
// (the view's mineHeld: the UI asks the person to confirm their choice;
// their next answer here stores it as a series withdrawal first).
func (h *HoldRecord) held(series, meetingID string) bool {
	for _, e := range h.Entries {
		if e.elsewhere(meetingID) && e.relevant(series, meetingID) {
			return true
		}
	}
	return false
}

// resolveUnknown is the repair path of entries of unknown scope (follow-up
// A3, 2026-11-13): for at most maxResolve entries of unknown scope of other
// meetings than loc's it reads that meeting's schedule through tx (reads
// only). A schedule that names the meeting re-scopes the entry to the series
// (or call) it now determines; a cancelled meeting's entry becomes the
// widest reduction it could have meant, a series withdrawal (a series
// refusal stays one). Either is then stored by the person's next answer in
// that series (or call), BasedOnSeq -1: always applied. An entry whose
// schedule fails or names another meeting stays unknown: it keeps blocking,
// the view says mineHeld, and an answer in a meeting stores it there as a
// series withdrawal (AppliedIn). Nothing is ever dropped, except an older
// entry a newer one of the same scope supersedes (the hold's newest-wins
// rule). changed: the hold differs.
func (s *Service) resolveUnknown(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	h HoldRecord) (HoldRecord, bool) {
	out := HoldRecord{Product: h.Product, UserID: h.UserID, Entries: []HoldEntry{}}
	var resolved []HoldEntry
	tries := 0
	for _, e := range h.Entries {
		if !e.elsewhere(loc.MeetingID) || tries >= maxResolve {
			out.Entries = append(out.Entries, e)
			continue
		}
		tries++
		if r, ok := s.resolve(ctx, tx, b, loc, e); ok {
			resolved = append(resolved, r)
			continue
		}
		out.Entries = append(out.Entries, e)
	}
	for _, r := range resolved {
		out = out.newest(r)
	}
	return out, len(resolved) > 0
}

// resolve re-scopes one entry of unknown scope from its meeting's schedule
// (ok false: it stays unknown).
func (s *Service) resolve(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	e HoldEntry) (HoldEntry, bool) {
	if !room4meetingus.ValidID(e.MeetingID) {
		return e, false
	}
	sched, err := b.Schedule.Schedule(ctx, room4meetingus.ReadOnly(tx), c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: e.MeetingID})
	if err != nil || sched.MeetingID != e.MeetingID || sched.StartsAt.IsZero() {
		return e, false // gone, or unreadable now: it stays unknown (blocking)
	}
	series := seriesOf(sched, e.MeetingID)
	if !consentstore4meetingus.ValidKey(streamKey(loc, series, "u")) {
		return e, false
	}
	r := e
	r.Series, r.AppliedIn, r.BasedOnGen, r.BasedOnSeq = series, nil, 0, -1
	switch {
	case sched.Cancelled && !e.seriesLevel():
		r.Scope, r.Choice = HoldSeries, WithdrawSeries // the widest reduction it could have meant
	case e.seriesLevel():
		r.Scope = HoldSeries
	default:
		r.Scope = HoldCall
	}
	return r, true
}

// newest is the hold with e added unless an entry of its key was made after
// it (the newest wins within a key; see with).
func (h HoldRecord) newest(e HoldEntry) HoldRecord {
	for _, x := range h.Entries {
		if x.key() == e.key() && x.At.After(e.At) {
			return h
		}
	}
	return h.with(e)
}

// errNotHoldable: the room is unknown or its gate does not know the person.
var errNotHoldable = errors.New("roomconsent4meetingus: no room that knows the person to hold for")

// LogInterval: a room's disclosure failure is logged at most this often.
const LogInterval = time.Minute

// maxLogRooms bounds the log limiter's memory.
const maxLogRooms = 4096

// logLimiter lets one message per room through per LogInterval and counts
// the ones it holds back (per process).
type logLimiter struct {
	mu    sync.Mutex
	rooms map[room4meetingus.Location]*logRoom
}

type logRoom struct {
	at      time.Time
	skipped int
}

func newLogLimiter() *logLimiter { return &logLimiter{rooms: map[room4meetingus.Location]*logRoom{}} }

// allow reports whether room's message may be logged at now, and how many
// were held back since the last one that was.
func (l *logLimiter) allow(room room4meetingus.Location, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.rooms[room]
	if ok && now.Sub(r.at) < LogInterval {
		r.skipped++
		return false, 0
	}
	if !ok && len(l.rooms) >= maxLogRooms {
		for k, v := range l.rooms {
			if now.Sub(v.at) >= LogInterval {
				delete(l.rooms, k)
			}
		}
	}
	skipped := 0
	if ok {
		skipped = r.skipped
	}
	l.rooms[room] = &logRoom{at: now}
	return true, skipped
}
