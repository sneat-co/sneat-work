package roomconsent4meetingus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// A hold is the room's minimal record of a refusal or withdrawal it could
// not store in the person's stream (the authority, the schedule or the
// store failed; PR 81 M2). It is written through a path that needs none of
// them: the room's product binding, the authenticated user and the
// meeting named by the request. While a person has a hold for a meeting,
// that meeting is never recorded with them in it (MayRecordNow) and their
// view shows the reduction. The next answer transaction of the person in
// that meeting that succeeds stores the held reductions in the stream (in
// order, before its own answer) and deletes the hold.
//
// A hold covers its meeting only: a held series withdrawal stops recording
// of this call at once, and reaches the series' other calls once stored
// (the client keeps retrying a not_persisted answer until it is). When the
// database itself is down nothing can be written: the 503 says held=false
// and the client must keep retrying.

const (
	holdsCollection = "recordingConsentHolds"
	// MaxHoldEntries bounds a hold (the newest are kept; any entry blocks).
	MaxHoldEntries = 16
)

// HoldKey is the hold of user in a meeting:
// spaces/{s}/ext/meetingus/recordingConsentHolds/{digest(product, meeting, user)}.
func HoldKey(loc room4meetingus.Location, userID string) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(loc.SpaceID, const4meetingus.ExtensionID, holdsCollection, digest(string(loc.Product), loc.MeetingID, userID))
}

// HoldEntry is one held reduction: the answer's command id (a retry of the
// same body stores it once), its choice and when it was made.
type HoldEntry struct {
	CommandID string    `json:"commandID" firestore:"commandID"`
	Choice    Choice    `json:"choice" firestore:"choice"`
	At        time.Time `json:"at" firestore:"at"`
}

// HoldRecord is a person's held reductions in one meeting.
type HoldRecord struct {
	Product   string      `json:"product" firestore:"product"`
	MeetingID string      `json:"meetingID" firestore:"meetingID"`
	UserID    string      `json:"userID" firestore:"userID"`
	Entries   []HoldEntry `json:"entries" firestore:"entries"`
}

func (h *HoldRecord) of(loc room4meetingus.Location, userID string) bool {
	return h.Product == string(loc.Product) && h.MeetingID == loc.MeetingID && h.UserID == userID
}

// readHolds reports, per user, whether they have a hold for loc's meeting.
// A hold that names someone else is a corrupt one: it blocks (fail closed).
func readHolds(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, users []consent.UserID) (map[consent.UserID]bool, error) {
	data := make([]HoldRecord, len(users))
	recs := make([]record.Record, len(users))
	for i, u := range users {
		recs[i] = record.NewRecordWithData(HoldKey(loc, string(u)), &data[i])
	}
	if err := tx.GetMulti(ctx, recs); err != nil {
		return nil, err
	}
	out := make(map[consent.UserID]bool, len(users))
	for i, u := range users {
		out[u] = recs[i].Exists()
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

// withHolds applies the held reductions to events (a valid stream: the
// viewer's summary, or their whole stream) and returns the stream with
// them and the events they added (a held reduction already stored adds
// nothing). An error is an invalid stream: fail closed.
func withHolds(events []consent.Event, hold HoldRecord, user consent.UserID, occ consent.Occurrence) (all, added []consent.Event, err error) {
	all = events[:len(events):len(events)]
	for _, h := range hold.Entries {
		out, err := consent.Apply(all, reductionCommand(h.CommandID, h.Choice, user, occ, h.At, consent.Disclosure{}))
		if err != nil {
			return nil, nil, err
		}
		if !consent.Replayed(all, out) {
			all, added = append(all, out...), append(added, out...)
		}
	}
	return all, added, nil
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

// hold writes a held reduction in a transaction of its own that reads and
// writes the hold document alone.
func (s *Service) hold(ctx context.Context, req AnswerRequest, id string) error {
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var h HoldRecord
		rec := record.NewRecordWithData(HoldKey(req.Location, req.UserID), &h)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if !rec.Exists() {
			h = HoldRecord{Product: string(req.Product), MeetingID: req.MeetingID, UserID: req.UserID}
		} else if !h.of(req.Location, req.UserID) {
			return errors.New("roomconsent4meetingus: a hold of someone else")
		}
		for _, e := range h.Entries {
			if e.CommandID == id {
				return nil
			}
		}
		h.Entries = append(h.Entries, HoldEntry{CommandID: id, Choice: req.Choice, At: consent.Normalize(s.room.Now())})
		if n := len(h.Entries); n > MaxHoldEntries {
			h.Entries = h.Entries[n-MaxHoldEntries:]
		}
		return tx.SetMulti(ctx, []record.Record{record.NewRecordWithData(rec.Key(), &h)})
	})
}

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
