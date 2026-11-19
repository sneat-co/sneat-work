package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/meetingtime4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Bounds of the connection facts (see feed4meetingus README, "Bounds").
const (
	// MaxSessionsPerAlias caps the sessions one connections document holds.
	// A session fact is at most ~500 B encoded, so the document stays under
	// ~130 KB, far below the 1 MiB document limit.
	MaxSessionsPerAlias = 256
	// maxCredentialLogScan bounds the retired credentials of one slot read to
	// attribute a join (a slot gets a new credential per entry, so a handful).
	maxCredentialLogScan = 100
	// conflictTolerance: two reports of one instant may differ this much.
	conflictTolerance = time.Second
)

// Anomaly codes stored on a ConnectionsRecord; each makes the facts incomplete.
const (
	// AnomalyJoinAfterClose: a join instant at or after the room close.
	AnomalyJoinAfterClose = "join_after_close"
	// AnomalyJoinUnrevealed: a join with a credential whose admission was
	// never revealed (or is missing).
	AnomalyJoinUnrevealed = "join_unrevealed"
	// AnomalyJoinUnattributed: a join no credential of the slot explains
	// (none covers its instant, or the one that does was retired as not
	// issued). Such a session is never attendance.
	AnomalyJoinUnattributed = "join_unattributed"
	// AnomalySupersededLive: a device whose slot was given to a newer
	// credential on one readback is shown still connected: the person had more
	// live devices than allowed (ruling R2-M1). Derived from the document
	// (and stored once the supersession is dropped); while unresolved the
	// gate's LiveSuperseded makes the room unsafe to record.
	AnomalySupersededLive = "superseded_live"
	// AnomalyRetiredLive: a device whose absence two readbacks confirmed (so
	// its credential could retire and its slot be reused) is shown still
	// connected: the same contradiction as superseded_live (ruling R3-m1).
	AnomalyRetiredLive = "retired_live"
)

// Gap codes reported by ConnectionsRecord.Gaps (besides the anomalies).
const (
	GapOverflow        = "overflow"
	GapJoinUnknown     = "join_unknown"
	GapDurationUnknown = "duration_unknown"
	GapConflict        = "conflict"
	// GapLostLeave: an open session whose leave never arrived although a
	// readback (or the room close plus the grace) shows it ended.
	GapLostLeave = "lost_leave"
)

// GapClass says who can resolve a gap (plan ruling M3, 2026-11-13).
type GapClass string

const (
	// GapSelfHealing: resolves without anyone acting (an event still to be
	// processed or retried, a session still open before close+grace).
	GapSelfHealing GapClass = "self_healing"
	// GapSettleable: a later provider readback or the analytics
	// reconciliation can settle it (a lost leave, an unknown duration,
	// overflowed sessions).
	GapSettleable GapClass = "settleable"
	// GapManual: only a person (site administration review) can settle it
	// (conflicting reports, a malformed connection event, a join no
	// credential explains, a join after close, an unrevealed admission).
	GapManual GapClass = "manual"
)

// GapClassOf classifies a gap code of this package; an unknown code is manual.
func GapClassOf(code string) GapClass {
	switch code {
	case GapOverflow, GapJoinUnknown, GapDurationUnknown, GapLostLeave:
		return GapSettleable
	}
	return GapManual
}

// ConnectionInput is one verified provider connection event of a group room
// (a join, or a leave). Times are provider times except ReceivedAt.
type ConnectionInput struct {
	Account, Mode, RoomName string
	Left                    bool
	ProviderUserID          string
	SessionID               string
	JoinedAt                time.Time // zero when the event did not report it
	LeftAt                  time.Time // leave events only
	DurationKnown           bool
	ReceivedAt              time.Time
}

// ConnectionOutcome is what ApplyConnection did with an event.
type ConnectionOutcome string

const (
	ConnectionApplied         ConnectionOutcome = "applied"
	ConnectionUnknownRoom     ConnectionOutcome = "unknown_room"     // no locator for (account, mode, room)
	ConnectionUnknownEpoch    ConnectionOutcome = "unknown_epoch"    // the locator's epoch gate is missing or names another room
	ConnectionUnknownIdentity ConnectionOutcome = "unknown_identity" // the provider user id is no alias-slot of this epoch
)

// ConnectionResult reports the room an event was applied to.
type ConnectionResult struct {
	Outcome  ConnectionOutcome
	Location Location
	Epoch    int
}

// ApplyConnection records one connection event. It only READS through tx (the
// locator, the gate, the alias's connections document, the slot's retired
// credentials when no live one explains the join, and the credential's
// admission) and returns the documents to write; the caller writes them,
// after all of its own reads, in the same transaction. Writes are whole
// documents with distinct keys. A result other than ConnectionApplied returns
// no writes.
//
// It merges the event into the alias's SessionFact (order independent),
// re-derives the alias's gate markers from the merged document (written only
// when they change), and moves a minted admission to joined on its first
// attributed join.
func ApplyConnection(ctx context.Context, tx dal.ReadTransaction, in ConnectionInput, now time.Time) (ConnectionResult, []record.Record, error) {
	lr := &LocatorRecord{}
	locRec := record.NewRecordWithData(LocatorKey(in.Account, in.Mode, in.RoomName), lr)
	if err := tx.GetMulti(ctx, []record.Record{locRec}); err != nil {
		return ConnectionResult{}, nil, err
	}
	if !locRec.Exists() || lr.RoomName != in.RoomName || lr.Account != in.Account || lr.Mode != in.Mode {
		return ConnectionResult{Outcome: ConnectionUnknownRoom}, nil, nil
	}
	loc := Location{Product: coretypes.ExtID(lr.Product), SpaceID: coretypes.SpaceID(lr.SpaceID), MeetingID: lr.MeetingID}
	res := ConnectionResult{Outcome: ConnectionUnknownEpoch, Location: loc, Epoch: lr.Epoch}
	gate := &GateRecord{}
	gateRec := record.NewRecordWithData(EpochKey(loc, lr.Epoch), gate)
	if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
		return ConnectionResult{}, nil, err
	}
	if !gateRec.Exists() || gate.RoomName != in.RoomName {
		return res, nil, nil
	}
	res.Outcome = ConnectionUnknownIdentity
	alias, slot, ok := p.SplitUserID(in.ProviderUserID)
	if !ok || !p.ValidOpaqueID(in.SessionID) {
		return res, nil, nil
	}
	if _, known := gate.participantByAlias(alias.String()); !known {
		return res, nil, nil
	}
	res.Outcome = ConnectionApplied
	doc := &ConnectionsRecord{}
	docRec := record.NewRecordWithData(ConnectionsKey(loc, lr.Epoch, alias.String()), doc)
	if err := tx.GetMulti(ctx, []record.Record{docRec}); err != nil {
		return ConnectionResult{}, nil, err
	}
	if !docRec.Exists() {
		*doc = ConnectionsRecord{Epoch: lr.Epoch, Alias: alias.String(), Sessions: []SessionFact{}}
	}
	cred, attributed, err := attribute(ctx, tx, loc, lr.Epoch, gate, alias.String(), slot, in.JoinedAt)
	if err != nil {
		return ConnectionResult{}, nil, err
	}
	var adm *AdmissionRecord
	var admRec record.Record
	if attributed {
		adm = &AdmissionRecord{}
		admRec = record.NewRecordWithData(AdmissionKey(loc, lr.Epoch, cred.AdmissionID), adm)
		if err := tx.GetMulti(ctx, []record.Record{admRec}); err != nil {
			return ConnectionResult{}, nil, err
		}
	}
	unattributed := !in.JoinedAt.IsZero() && !attributed
	doc.merge(in, slot, unattributed)
	if !in.JoinedAt.IsZero() && !in.JoinedAt.Before(gate.ClosesAt) {
		doc.addAnomaly(AnomalyJoinAfterClose)
	}
	if unattributed {
		doc.addAnomaly(AnomalyJoinUnattributed)
	}
	writes := []record.Record{docRec}
	if admRec != nil {
		if markJoined(adm, admRec.Exists(), in.JoinedAt, now) {
			writes = append(writes, admRec)
		} else if !admRec.Exists() || !joinedState(adm.State) {
			doc.addAnomaly(AnomalyJoinUnrevealed)
		}
	}
	markers := gate.setMarkers(alias.String(), doc.Markers())
	markers = gate.noteLeaves(alias.String(), doc) || markers
	if live := gate.setLiveSuperseded(alias.String(), doc.UnresolvedLive()); markers || live {
		w := &gateWrite{gate: gate, rec: gateRec}
		writes = append(writes, w.records(loc, now)...)
	}
	return res, writes, nil
}

// covers: the join instant lies in the credential's validity (its
// not-before less the token skew up to its expiry plus the skew).
func covers(cr CredentialEntry, joined time.Time) bool {
	return !joined.Before(wholeSecond(cr.PlannedAt).Add(-p.TokenSkew)) && !joined.After(cr.expiry().Add(p.TokenSkew))
}

// attribute finds the credential of the slot whose validity covers the join
// instant: a live one on the gate, else a retired one in the credential log.
// A credential retired as not issued explains nothing (no token can exist).
// A zero instant is never attributed (and is not flagged by the caller).
func attribute(ctx context.Context, tx dal.ReadTransaction, loc Location, epoch int, gate *GateRecord, alias string, slot int,
	joined time.Time) (CredentialEntry, bool, error) {
	if joined.IsZero() {
		return CredentialEntry{}, false, nil
	}
	// an active credential first: after a kind switch the replaced and the
	// new credential of slot 1 can both cover a join, and the join is the new one's
	found, ok := CredentialEntry{}, false
	for _, cr := range gate.Credentials {
		if cr.Alias == alias && cr.Slot == slot && covers(cr, joined) && (!ok || cr.active() && !found.active()) {
			found, ok = cr, true
		}
	}
	if ok {
		return found, found.RetiredBy != retiredNotIssued, nil
	}
	q := dal.From(dal.NewCollectionRef(credentialLogCollection, "", EpochKey(loc, epoch))).NewQuery().
		WhereField("alias", dal.Equal, alias).WhereField("slot", dal.Equal, slot).Limit(maxCredentialLogScan).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(CredentialLogKey(loc, epoch, ""), &CredentialEntry{})
		})
	reader, err := tx.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		return CredentialEntry{}, false, err
	}
	defer func() { _ = reader.Close() }()
	for {
		r, err := reader.Next()
		if errors.Is(err, dal.ErrNoMoreRecords) {
			return CredentialEntry{}, false, nil
		}
		if err != nil {
			return CredentialEntry{}, false, err
		}
		if cr := *r.Data().(*CredentialEntry); covers(cr, joined) {
			return cr, cr.RetiredBy != retiredNotIssued, nil
		}
	}
}

func joinedState(s AdmissionState) bool { return s == AdmissionMinted || s == AdmissionJoined }

// markJoined moves a minted admission to joined with the earliest join
// instant; it reports whether the admission changed.
func markJoined(adm *AdmissionRecord, exists bool, joined time.Time, now time.Time) bool {
	if !exists || !joinedState(adm.State) {
		return false
	}
	if adm.State == AdmissionJoined && adm.JoinedAt != nil && !joined.Before(*adm.JoinedAt) {
		return false
	}
	at := joined
	adm.State, adm.JoinedAt, adm.UpdatedAt = AdmissionJoined, &at, now
	return true
}

func (g *GateRecord) participantByAlias(alias string) (ParticipantEntry, bool) {
	for _, pe := range g.Participants {
		if pe.Alias == alias {
			return pe, true
		}
	}
	return ParticipantEntry{}, false
}

func minTime(cur *time.Time, t time.Time) *time.Time {
	if cur == nil || t.Before(*cur) {
		return &t
	}
	return cur
}

func maxTime(cur *time.Time, t time.Time) *time.Time {
	if cur == nil || t.After(*cur) {
		return &t
	}
	return cur
}

// spread reports a range of reports wider than the tolerance.
func spread(lo, hi *time.Time) bool {
	return lo != nil && hi != nil && hi.Sub(*lo) > conflictTolerance
}

// slotTime returns the instant of slot in list, if any.
func slotTime(list []SlotTime, slot int) (time.Time, bool) {
	for _, st := range list {
		if st.Slot == slot {
			return st.At, true
		}
	}
	return time.Time{}, false
}

// laterSlotTime keeps, per slot, the latest instant (sorted by slot); it
// reports whether the list changed.
func laterSlotTime(list *[]SlotTime, slot int, t time.Time) bool {
	i := sort.Search(len(*list), func(i int) bool { return (*list)[i].Slot >= slot })
	if i < len(*list) && (*list)[i].Slot == slot {
		if !t.After((*list)[i].At) {
			return false
		}
		(*list)[i].At = t
		return true
	}
	*list = slices.Insert(*list, i, SlotTime{Slot: slot, At: t})
	return true
}

// merge folds the event into the session's fact. A session beyond
// MaxSessionsPerAlias is not stored: the event is counted in OverflowEvents
// and a join instant raises the slot's OverflowJoins. Every step is a
// commutative, idempotent set operation (min, max, OR, count of distinct
// deliveries), so any delivery order of a set of events gives the same document.
func (d *ConnectionsRecord) merge(in ConnectionInput, slot int, unattributed bool) {
	i := sort.Search(len(d.Sessions), func(i int) bool { return d.Sessions[i].SessionID >= in.SessionID })
	if i == len(d.Sessions) || d.Sessions[i].SessionID != in.SessionID {
		if len(d.Sessions) >= MaxSessionsPerAlias {
			d.OverflowEvents++
			if !in.JoinedAt.IsZero() {
				laterSlotTime(&d.OverflowJoins, slot, in.JoinedAt)
			}
			return
		}
		d.Sessions = slices.Insert(d.Sessions, i, SessionFact{SessionID: in.SessionID, Slot: slot, SlotMax: slot})
	}
	s := &d.Sessions[i]
	s.Slot, s.SlotMax = min(s.Slot, slot), max(s.SlotMax, slot)
	s.Unattributed = s.Unattributed || unattributed
	if !in.JoinedAt.IsZero() {
		s.JoinAt, s.JoinAtMax = minTime(s.JoinAt, in.JoinedAt), maxTime(s.JoinAtMax, in.JoinedAt)
		s.JoinReceivedAt = minTime(s.JoinReceivedAt, in.ReceivedAt)
	}
	if in.Left {
		s.Leaves++
		s.LeaveAt, s.LeaveAtMin = maxTime(s.LeaveAt, in.LeftAt), minTime(s.LeaveAtMin, in.LeftAt)
		s.LeaveReceivedAt = minTime(s.LeaveReceivedAt, in.ReceivedAt)
		s.DurationUnknown = s.DurationUnknown || !in.DurationKnown
	} else {
		s.Joins++
	}
}

// addAnomaly stores code; it reports whether it was new.
func (d *ConnectionsRecord) addAnomaly(code string) bool {
	i, found := slices.BinarySearch(d.Anomalies, code)
	if !found {
		d.Anomalies = slices.Insert(d.Anomalies, i, code)
	}
	return !found
}

// gone reports a session that a readback shows ended (every session of its
// slot that joined at or before the slot's Absent instant has ended).
func (d ConnectionsRecord) gone(s SessionFact) bool {
	through, ok := slotTime(d.Absent, s.Slot)
	return ok && s.JoinAtMax != nil && !s.JoinAtMax.After(through)
}

// Connected reports a session that is open and not shown ended by a readback.
func (d ConnectionsRecord) Connected(s SessionFact) bool { return s.Open() && !d.gone(s) }

// Markers derives the alias's gate markers from the document alone: per
// slot, one marker for its earliest connected session, else an Unresolved
// one when overflowed sessions of the slot joined after its Absent instant.
// Sorted by slot.
func (d ConnectionsRecord) Markers() []ConnectionEntry {
	bySlot := map[int]ConnectionEntry{}
	for _, s := range d.Sessions {
		if !d.Connected(s) {
			continue
		}
		cur, ok := bySlot[s.Slot]
		if !ok || s.JoinAt.Before(cur.JoinedAt) || (s.JoinAt.Equal(cur.JoinedAt) && s.SessionID < cur.SessionID) {
			bySlot[s.Slot] = ConnectionEntry{SessionID: s.SessionID, Alias: d.Alias, Slot: s.Slot, JoinedAt: *s.JoinAt}
		}
	}
	for _, oj := range d.OverflowJoins {
		if _, ok := bySlot[oj.Slot]; ok {
			continue
		}
		if through, ok := slotTime(d.Absent, oj.Slot); ok && !oj.At.After(through) {
			continue
		}
		bySlot[oj.Slot] = ConnectionEntry{Alias: d.Alias, Slot: oj.Slot, JoinedAt: oj.At, Unresolved: true}
	}
	out := make([]ConnectionEntry, 0, len(bySlot))
	for _, m := range bySlot {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b ConnectionEntry) int { return a.Slot - b.Slot })
	return out
}

// Gaps lists (sorted, without duplicates) why this alias's facts are not
// complete: overflow, sessions without a known join, leaves without a
// duration, conflicting reports, sessions a readback shows ended without a
// leave, and the stored anomalies. Empty means none. Classify each with
// GapClassOf.
func (d ConnectionsRecord) Gaps() []string {
	gaps := slices.Clone(d.Anomalies)
	add := func(code string, cond bool) {
		if cond && !slices.Contains(gaps, code) {
			gaps = append(gaps, code)
		}
	}
	add(GapOverflow, d.OverflowEvents > 0)
	ever, _ := d.contradictions()
	for _, code := range ever {
		add(code, true)
	}
	for _, s := range d.Sessions {
		add(GapJoinUnknown, s.JoinAt == nil)
		add(GapDurationUnknown, s.DurationUnknown)
		add(GapConflict, s.Conflict())
		add(GapLostLeave, s.Open() && d.gone(s))
	}
	slices.Sort(gaps)
	return gaps
}

// Intervals returns one interval per attributed session with a known join,
// in session-id order: provider join and leave instants plus when each was
// received (an open session has no End). Unattributed sessions are never
// attendance and are left out.
func (d ConnectionsRecord) Intervals() []meetingtime4meetingus.Interval {
	out := make([]meetingtime4meetingus.Interval, 0, len(d.Sessions))
	for _, s := range d.Sessions {
		if s.JoinAt == nil || s.Unattributed {
			continue
		}
		out = append(out, meetingtime4meetingus.Interval{Start: *s.JoinAt, End: s.LeaveAt, StartReceivedAt: s.JoinReceivedAt,
			EndReceivedAt: s.LeaveReceivedAt})
	}
	return out
}

// HasUnresolvedConnections reports an unresolved marker on the gate.
func (g *GateRecord) HasUnresolvedConnections() bool {
	return slices.ContainsFunc(g.Connections, func(cn ConnectionEntry) bool { return cn.Unresolved })
}

func sameMarker(a, b ConnectionEntry) bool {
	return a.SessionID == b.SessionID && a.Alias == b.Alias && a.Slot == b.Slot && a.JoinedAt.Equal(b.JoinedAt) &&
		a.Unresolved == b.Unresolved && a.LeftAt == nil && b.LeftAt == nil
}

// setMarkers replaces the alias's markers with ms and keeps all markers
// sorted by (alias, slot); it reports whether the gate changed.
func (g *GateRecord) setMarkers(alias string, ms []ConnectionEntry) bool {
	var cur []ConnectionEntry
	kept := make([]ConnectionEntry, 0, len(g.Connections)+len(ms))
	for _, cn := range g.Connections {
		if cn.Alias == alias {
			cur = append(cur, cn)
		} else {
			kept = append(kept, cn)
		}
	}
	if slices.EqualFunc(cur, ms, sameMarker) {
		return false
	}
	kept = append(kept, ms...)
	slices.SortStableFunc(kept, func(a, b ConnectionEntry) int {
		if a.Alias != b.Alias {
			if a.Alias < b.Alias {
				return -1
			}
			return 1
		}
		return a.Slot - b.Slot
	})
	g.Connections = kept
	return true
}
