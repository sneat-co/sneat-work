package feed4meetingus

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/meetingtime4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// Gap codes of the feed (besides room4meetingus's document gaps).
const (
	// GapPending: a connection event stored but not yet processed (self-healing).
	GapPending = "pending"
	// GapUnmatched: a connection event not yet attributable, still retried (self-healing).
	GapUnmatched = "unmatched"
	// GapExpiredUnmatched: never attributable within the retention (manual).
	GapExpiredUnmatched = "expired_unmatched"
	// GapMalformed: a signed connection event that could not be parsed (manual).
	GapMalformed = "malformed"
	// GapOpenSession: a connection still open before close + LeaveGrace (self-healing).
	GapOpenSession = "open_session"
	// GapBacklog: more blocking events than one read lists (self-healing).
	GapBacklog = "backlog"
	// GapStalled: a connection event still not processed (storage kept
	// failing) UnmatchedRetention after its receipt (manual).
	GapStalled = "stalled"
)

// maxBlockingRead bounds the blocking inbox events one facts read lists.
const maxBlockingRead = 100

// GapClassOf classifies any gap code of the feed or of room4meetingus.
func GapClassOf(code string) room4meetingus.GapClass {
	switch code {
	case GapPending, GapUnmatched, GapOpenSession, GapBacklog:
		return room4meetingus.GapSelfHealing
	case GapExpiredUnmatched, GapMalformed, GapStalled:
		return room4meetingus.GapManual
	}
	return room4meetingus.GapClassOf(code)
}

// Gap is one reason the facts are not complete. ContactID is the
// participant it concerns, or "" for the whole room (an event no
// participant can be identified from). EventID is the inbox event, for
// inbox gaps.
type Gap struct {
	Code      string
	Class     room4meetingus.GapClass
	ContactID string
	EventID   string
}

// Facts are an epoch's connection facts.
type Facts struct {
	// Intervals: per product contact id, the attributed provider connection
	// intervals (a participant without any is absent).
	Intervals map[string][]meetingtime4meetingus.Interval
	// Complete: no gap at all. It means "nothing known to be missing or
	// unsettled among the evidence so far", never "final": it stays false
	// while any session is open before close + LeaveGrace.
	Complete bool
	// Participants: per contact id of every participant, whether that
	// participant's facts are complete: no gap of theirs and no room-wide gap
	// (an unidentifiable event could be anyone's).
	Participants map[string]bool
	// Gaps: every gap, sorted by contact id, code, event id.
	Gaps []Gap
}

// snapshot is one consistent read of an epoch's connection facts.
type snapshot struct {
	gate     room4meetingus.GateRecord
	docs     map[string]room4meetingus.ConnectionsRecord // by alias; only aliases with documents
	blocking []inboxRow                                  // connection events that block the room (up to maxBlockingRead+1)
}

// read takes the snapshot in one read-only transaction.
func (f *Feed) read(ctx context.Context, loc room4meetingus.Location, epoch int) (snapshot, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return snapshot{}, err
	}
	var s snapshot
	err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		s, err = readSnapshot(ctx, tx, loc, epoch)
		return err
	})
	if err != nil {
		return snapshot{}, fmt.Errorf("feed4meetingus: read connection facts: %w", err)
	}
	return s, nil
}

// readSnapshot reads, through tx, the gate, every participant's connections
// document and the events that block the room. It only reads.
func readSnapshot(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, epoch int) (snapshot, error) {
	s := snapshot{docs: map[string]room4meetingus.ConnectionsRecord{}}
	gateRec := record.NewRecordWithData(room4meetingus.EpochKey(loc, epoch), &s.gate)
	if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
		return snapshot{}, err
	}
	if !gateRec.Exists() {
		return snapshot{}, ErrUnknownEpoch
	}
	return readSnapshotOf(ctx, tx, loc, epoch, s)
}

// readSnapshotOf reads the connections and the blocking inbox of an epoch
// whose gate s already holds.
func readSnapshotOf(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, epoch int, s snapshot) (snapshot, error) {
	recs := make([]record.Record, len(s.gate.Participants))
	docs := make([]room4meetingus.ConnectionsRecord, len(recs))
	for i, pe := range s.gate.Participants {
		recs[i] = record.NewRecordWithData(room4meetingus.ConnectionsKey(loc, epoch, pe.Alias), &docs[i])
	}
	if err := tx.GetMulti(ctx, recs); err != nil {
		return snapshot{}, err
	}
	for i, r := range recs {
		if r.Exists() {
			s.docs[s.gate.Participants[i].Alias] = docs[i]
		}
	}
	q := dal.From(dal.NewCollectionRef(inboxCollection, "", room4meetingus.ExtKey())).NewQuery().
		WhereField("blocksRoom", dal.Equal, s.gate.RoomName).Limit(maxBlockingRead + 1).
		SelectIntoRecord(func() record.Record { return record.NewRecordWithData(InboxKey(""), &InboxRecord{}) })
	var err error
	if s.blocking, err = queryInbox(ctx, tx, q, maxBlockingRead+1); err != nil {
		return snapshot{}, err
	}
	return s, nil
}

// FactsIn returns the epoch's connection facts at now, read through the
// CALLER's transaction tx (read-only or read-write; it only reads), so a
// caller's later writes are fenced by the transaction's conflict detection
// on everything read (the agenda adjustment transaction). An unknown epoch is
// ErrUnknownEpoch; other read errors are returned as they are.
func (f *Feed) FactsIn(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, epoch int, now time.Time) (Facts, error) {
	s, err := readSnapshot(ctx, tx, loc, epoch)
	if err != nil {
		return Facts{}, err
	}
	return s.facts(now, f.cf.LeaveGrace, f.cf.UnmatchedRetention), nil
}

// ContactIntervals reads, through tx, only the connections documents of the
// participant entries of contactID on the epoch's gate (already read in tx)
// and returns that contact's intervals exactly as Facts.Intervals would
// (PR 79 R2-m2: the agenda adjustment transaction checks the actor's own
// connection at commit and contends only with the actor's own webhooks).
func ContactIntervals(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, epoch int, gate room4meetingus.GateRecord,
	contactID string) ([]meetingtime4meetingus.Interval, error) {
	var recs []record.Record
	var docs []*room4meetingus.ConnectionsRecord
	for _, pe := range gate.Participants {
		if pe.ContactID == contactID {
			d := &room4meetingus.ConnectionsRecord{}
			docs = append(docs, d)
			recs = append(recs, record.NewRecordWithData(room4meetingus.ConnectionsKey(loc, epoch, pe.Alias), d))
		}
	}
	if err := tx.GetMulti(ctx, recs); err != nil {
		return nil, err
	}
	var out []meetingtime4meetingus.Interval
	for i, r := range recs {
		if r.Exists() {
			out = append(out, docs[i].Intervals()...)
		}
	}
	return out, nil
}

// FactsOf is FactsIn for a caller that has already read the epoch's gate
// in tx (PR 79 m6: the agenda reads the gate once). gate must be the
// epoch's gate as read in tx; it is not read again.
func (f *Feed) FactsOf(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, epoch int, gate room4meetingus.GateRecord, now time.Time) (Facts, error) {
	s, err := readSnapshotOf(ctx, tx, loc, epoch, snapshot{gate: gate, docs: map[string]room4meetingus.ConnectionsRecord{}})
	if err != nil {
		return Facts{}, err
	}
	return s.facts(now, f.cf.LeaveGrace, f.cf.UnmatchedRetention), nil
}

// facts derives Facts from a snapshot at now. A pending event past the
// retention horizon is reported by what it has become in effect (computed
// on read, ruling R2-M3): unmatched as expired_unmatched, received as
// stalled, both manual, so F19b never waits on a self-healing gap forever.
func (s snapshot) facts(now time.Time, grace, retention time.Duration) Facts {
	out := Facts{Intervals: map[string][]meetingtime4meetingus.Interval{}, Participants: map[string]bool{}}
	add := func(code, contact, event string) {
		out.Gaps = append(out.Gaps, Gap{Code: code, Class: GapClassOf(code), ContactID: contact, EventID: event})
	}
	closed := !now.Before(s.gate.ClosesAt.Add(grace))
	for _, pe := range s.gate.Participants {
		if !pe.Pending { // admitted: a credential of theirs was revealed (like AdmittedPeople)
			out.Participants[pe.ContactID] = true
		}
		d := s.docs[pe.Alias]
		if iv := d.Intervals(); len(iv) > 0 {
			out.Intervals[pe.ContactID] = append(out.Intervals[pe.ContactID], iv...)
		}
		for _, g := range d.Gaps() {
			add(g, pe.ContactID, "")
		}
		for _, ss := range d.Sessions {
			switch {
			case !d.Connected(ss):
			case closed:
				add(room4meetingus.GapLostLeave, pe.ContactID, "") // the leave never came
			default:
				add(GapOpenSession, pe.ContactID, "")
			}
		}
	}
	for i, b := range s.blocking {
		if i == maxBlockingRead {
			add(GapBacklog, "", "")
			break
		}
		code := map[EventState]string{StateReceived: GapPending, StateUnmatched: GapUnmatched, StateExpiredUnmatched: GapExpiredUnmatched,
			StateMalformed: GapMalformed}[b.Rec.State]
		if b.Rec.Pending && !now.Before(b.Rec.ReceivedAt.Add(retention)) {
			code = map[EventState]string{StateReceived: GapStalled, StateUnmatched: GapExpiredUnmatched}[b.Rec.State]
		}
		if code == "" {
			code = GapMalformed // an unexpected state never reads as complete
		}
		add(code, s.contactOf(b.Rec.UserID), b.ID)
	}
	out.Gaps = dedupGaps(out.Gaps)
	roomWide := slices.ContainsFunc(out.Gaps, func(g Gap) bool { return g.ContactID == "" })
	for _, g := range out.Gaps {
		if _, ok := out.Participants[g.ContactID]; ok {
			out.Participants[g.ContactID] = false
		}
	}
	if roomWide {
		for k := range out.Participants {
			out.Participants[k] = false
		}
	}
	out.Complete = len(out.Gaps) == 0
	return out
}

// contactOf maps a provider user id to the participant's contact id ("" when
// it is no alias-slot of a participant).
func (s snapshot) contactOf(userID string) string {
	alias, _, ok := p.SplitUserID(userID)
	if !ok {
		return ""
	}
	pe, _ := participantByAlias(s.gate, alias.String())
	return pe.ContactID
}

func participantByAlias(g room4meetingus.GateRecord, alias string) (room4meetingus.ParticipantEntry, bool) {
	for _, pe := range g.Participants {
		if pe.Alias == alias {
			return pe, true
		}
	}
	return room4meetingus.ParticipantEntry{}, false
}

// dedupGaps sorts gaps and removes repeats.
func dedupGaps(gs []Gap) []Gap {
	slices.SortFunc(gs, func(a, b Gap) int {
		if c := strings.Compare(a.ContactID, b.ContactID); c != 0 {
			return c
		}
		if c := strings.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		return strings.Compare(a.EventID, b.EventID)
	})
	return slices.Compact(gs)
}

// ConnectionFacts returns the epoch's connection facts with every gap
// classified (self-healing, settleable by a later readback or the analytics
// reconciliation, or manual) and per-participant completeness. An unknown
// epoch is ErrUnknownEpoch.
func (f *Feed) ConnectionFacts(ctx context.Context, loc room4meetingus.Location, epoch int) (Facts, error) {
	s, err := f.read(ctx, loc, epoch)
	if err != nil {
		return Facts{}, err
	}
	return s.facts(f.cf.Now(), f.cf.LeaveGrace, f.cf.UnmatchedRetention), nil
}

// Connections returns the attributed provider connection intervals of one
// epoch keyed by the PRODUCT's contact id (through the participant entry of
// each alias), exactly the evidence attendance4meetingus and agenda4meetingus
// take, and complete = ConnectionFacts(...).Complete (false while any gap
// exists, including a session still open). A participant without any
// connection is absent from the map. An unknown epoch is ErrUnknownEpoch.
func (f *Feed) Connections(ctx context.Context, loc room4meetingus.Location, epoch int) (map[string][]meetingtime4meetingus.Interval, bool, error) {
	fs, err := f.ConnectionFacts(ctx, loc, epoch)
	if err != nil {
		return nil, false, err
	}
	return fs.Intervals, fs.Complete, nil
}

// JoinFact is the first provider join of a kind of participant.
type JoinFact struct {
	ContactID  string
	SessionID  string
	At         time.Time // provider join instant
	ReceivedAt time.Time // when that join evidence first reached us
}

// FirstJoin returns the earliest attributed provider join (by provider
// time, then receipt, then contact id) of any participant of the given kind
// in the epoch: for c.KindMentor, the mentor-presence fact (only a signed
// provider join that a credential explains establishes it; entering the room
// or holding a token does not). found is false when nobody of that kind has
// joined; complete is as for Connections.
func (f *Feed) FirstJoin(ctx context.Context, loc room4meetingus.Location, epoch int, kind c.ParticipantKind) (JoinFact, bool, bool, error) {
	s, err := f.read(ctx, loc, epoch)
	if err != nil {
		return JoinFact{}, false, false, err
	}
	var best JoinFact
	found := false
	for _, pe := range s.gate.Participants {
		if pe.Kind != string(kind) {
			continue
		}
		for _, ss := range s.docs[pe.Alias].Sessions {
			if ss.JoinAt == nil || ss.Unattributed {
				continue
			}
			j := JoinFact{ContactID: pe.ContactID, SessionID: ss.SessionID, At: *ss.JoinAt, ReceivedAt: *ss.JoinReceivedAt}
			if !found || earlierJoin(j, best) {
				best, found = j, true
			}
		}
	}
	return best, found, s.facts(f.cf.Now(), f.cf.LeaveGrace, f.cf.UnmatchedRetention).Complete, nil
}

func earlierJoin(a, b JoinFact) bool {
	switch {
	case !a.At.Equal(b.At):
		return a.At.Before(b.At)
	case !a.ReceivedAt.Equal(b.ReceivedAt):
		return a.ReceivedAt.Before(b.ReceivedAt)
	}
	return a.ContactID < b.ContactID
}
