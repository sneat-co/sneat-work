package room4meetingus

import (
	"context"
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
	// A session fact is at most ~400 B encoded, so the document stays under
	// ~110 KB, far below the 1 MiB document limit.
	MaxSessionsPerAlias = 256
	// MaxOpenPerSlot caps the open markers of one device slot on the gate.
	// With unique provider user ids a slot has at most one real connection;
	// more open markers mean lost leave events.
	MaxOpenPerSlot = 4
	// MaxGateMarkers caps the open markers of the whole gate (unresolved
	// markers, at most one per alias, come on top).
	MaxGateMarkers = 200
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
)

// Gap codes reported by ConnectionsRecord.Gaps (besides the anomalies).
const (
	GapOverflow        = "overflow"
	GapJoinUnknown     = "join_unknown"
	GapDurationUnknown = "duration_unknown"
	GapConflict        = "conflict"
)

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
// locator, the gate, the alias's connections document and the credential's
// admission) and returns the documents to write; the caller writes them, after
// all of its own reads, in the same transaction. Writes are whole documents
// with distinct keys. A result other than ConnectionApplied returns no writes.
//
// It merges the event into the alias's SessionFact (order independent),
// keeps the gate's open-connection markers in step (written only when they
// change), and moves a minted admission to joined on its first join.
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
	reads := []record.Record{docRec}
	var adm *AdmissionRecord
	var admRec record.Record
	if i := gate.liveCredentialOf(alias.String(), slot); i >= 0 && attributable(in, gate.Credentials[i]) {
		adm = &AdmissionRecord{}
		admRec = record.NewRecordWithData(AdmissionKey(loc, lr.Epoch, gate.Credentials[i].AdmissionID), adm)
		reads = append(reads, admRec)
	}
	if err := tx.GetMulti(ctx, reads); err != nil {
		return ConnectionResult{}, nil, err
	}
	if !docRec.Exists() {
		*doc = ConnectionsRecord{Epoch: lr.Epoch, Alias: alias.String(), Sessions: []SessionFact{}}
	}
	fact, stored := doc.merge(in, slot)
	if !in.JoinedAt.IsZero() && !in.JoinedAt.Before(gate.ClosesAt) {
		doc.addAnomaly(AnomalyJoinAfterClose)
	}
	writes := []record.Record{docRec}
	if admRec != nil {
		if markJoined(adm, admRec.Exists(), in.JoinedAt, now) {
			writes = append(writes, admRec)
		} else if !admRec.Exists() || !joinedState(adm.State) {
			doc.addAnomaly(AnomalyJoinUnrevealed)
		}
	}
	if gate.updateMarker(alias.String(), slot, in, fact, stored) {
		w := &gateWrite{gate: gate, rec: gateRec}
		writes = append(writes, w.records(loc, now)...)
	}
	return res, writes, nil
}

// attributable: the join (when reported) is not older than the credential's
// not-before (less the token skew), so it cannot be a late event of an earlier
// credential of the same slot.
func attributable(in ConnectionInput, cr CredentialEntry) bool {
	return !in.JoinedAt.IsZero() && !in.JoinedAt.Before(wholeSecond(cr.PlannedAt).Add(-p.TokenSkew))
}

func joinedState(s AdmissionState) bool { return s == AdmissionMinted || s == AdmissionJoined }

// markJoined moves a minted admission to joined with the earliest join
// instant; it reports whether the admission changed.
func markJoined(adm *AdmissionRecord, exists bool, joined time.Time, now time.Time) bool {
	if !exists || !joinedState(adm.State) || joined.IsZero() {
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

// liveCredentialOf is the index of the slot's unretired credential, or -1. A
// slot is never re-issued before its last credential is retired, so there is
// at most one.
func (g *GateRecord) liveCredentialOf(alias string, slot int) int {
	for i, cr := range g.Credentials {
		if cr.Alias == alias && cr.Slot == slot && cr.RetiredAt == nil {
			return i
		}
	}
	return -1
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

// differs reports two reports of one instant further apart than the tolerance.
func differs(cur *time.Time, t time.Time) bool {
	if cur == nil {
		return false
	}
	d := cur.Sub(t)
	return d > conflictTolerance || d < -conflictTolerance
}

// merge folds the event into the session's fact. It returns the fact and
// whether the session is stored (false: the document is full and the event
// only counted in OverflowEvents). Every step is commutative and idempotent
// over a set of events, so any delivery order gives the same document.
func (d *ConnectionsRecord) merge(in ConnectionInput, slot int) (SessionFact, bool) {
	i := sort.Search(len(d.Sessions), func(i int) bool { return d.Sessions[i].SessionID >= in.SessionID })
	if i == len(d.Sessions) || d.Sessions[i].SessionID != in.SessionID {
		if len(d.Sessions) >= MaxSessionsPerAlias {
			d.OverflowEvents++
			return SessionFact{}, false
		}
		d.Sessions = slices.Insert(d.Sessions, i, SessionFact{SessionID: in.SessionID, Slot: slot})
	}
	s := &d.Sessions[i]
	if s.Slot != slot {
		s.Conflict = true // one provider session reported for two slot ids
		s.Slot = min(s.Slot, slot)
	}
	if !in.JoinedAt.IsZero() {
		s.Conflict = s.Conflict || differs(s.JoinAt, in.JoinedAt)
		s.JoinAt, s.JoinReceivedAt = minTime(s.JoinAt, in.JoinedAt), minTime(s.JoinReceivedAt, in.ReceivedAt)
	}
	if in.Left {
		s.Leaves++
		s.Conflict = s.Conflict || differs(s.LeaveAt, in.LeftAt)
		s.LeaveAt, s.LeaveReceivedAt = maxTime(s.LeaveAt, in.LeftAt), minTime(s.LeaveReceivedAt, in.ReceivedAt)
		s.DurationUnknown = s.DurationUnknown || !in.DurationKnown
	} else {
		s.Joins++
	}
	return *s, true
}

func (d *ConnectionsRecord) addAnomaly(code string) {
	if i, found := slices.BinarySearch(d.Anomalies, code); !found {
		d.Anomalies = slices.Insert(d.Anomalies, i, code)
	}
}

// Gaps lists (sorted, without duplicates) why this alias's facts are not
// complete: overflow, sessions without a known join, leaves without a
// duration, conflicting reports, and the stored anomalies. Empty means none.
func (d ConnectionsRecord) Gaps() []string {
	gaps := slices.Clone(d.Anomalies)
	add := func(code string, cond bool) {
		if cond && !slices.Contains(gaps, code) {
			gaps = append(gaps, code)
		}
	}
	add(GapOverflow, d.OverflowEvents > 0)
	for _, s := range d.Sessions {
		add(GapJoinUnknown, s.JoinAt == nil)
		add(GapDurationUnknown, s.DurationUnknown)
		add(GapConflict, s.Conflict)
	}
	slices.Sort(gaps)
	return gaps
}

// Intervals returns one interval per session with a known join, in session-id
// order: provider join and leave instants plus when each was received (an
// open session has no End).
func (d ConnectionsRecord) Intervals() []meetingtime4meetingus.Interval {
	out := make([]meetingtime4meetingus.Interval, 0, len(d.Sessions))
	for _, s := range d.Sessions {
		if s.JoinAt == nil {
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

// updateMarker keeps the gate's open-connection markers in step with one
// event and reports whether the gate changed. For a stored session the marker
// exists exactly while the merged fact is open; for an overflowed session a
// join adds and a leave removes its marker. A marker that would pass
// MaxOpenPerSlot or MaxGateMarkers becomes one unresolved marker of the
// alias instead (never dropped: fail closed).
func (g *GateRecord) updateMarker(alias string, slot int, in ConnectionInput, fact SessionFact, stored bool) bool {
	idx := slices.IndexFunc(g.Connections, func(cn ConnectionEntry) bool {
		return !cn.Unresolved && cn.Alias == alias && cn.SessionID == in.SessionID
	})
	open := fact.Open()
	joinedAt := in.JoinedAt
	if stored && fact.JoinAt != nil {
		joinedAt = *fact.JoinAt
	}
	if !stored {
		open = !in.Left
	}
	switch {
	case !open && idx >= 0:
		g.Connections = slices.Delete(g.Connections, idx, idx+1)
		return true
	case !open:
		return false
	case idx >= 0:
		if g.Connections[idx].JoinedAt.Equal(joinedAt) {
			return false
		}
		g.Connections[idx].JoinedAt = joinedAt
		return true
	}
	perSlot := 0
	for _, cn := range g.Connections {
		if !cn.Unresolved && cn.Alias == alias && cn.Slot == slot {
			perSlot++
		}
	}
	if perSlot < MaxOpenPerSlot && len(g.Connections) < MaxGateMarkers {
		g.Connections = append(g.Connections, ConnectionEntry{SessionID: in.SessionID, Alias: alias, Slot: slot, JoinedAt: joinedAt})
		return true
	}
	if slices.ContainsFunc(g.Connections, func(cn ConnectionEntry) bool { return cn.Unresolved && cn.Alias == alias }) {
		return false
	}
	g.Connections = append(g.Connections, ConnectionEntry{Alias: alias, JoinedAt: joinedAt, Unresolved: true})
	return true
}
