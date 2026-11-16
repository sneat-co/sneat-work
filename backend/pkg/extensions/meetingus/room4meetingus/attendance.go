package room4meetingus

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.AttendanceSource = (*Service)(nil)

// Attendance implements c.AttendanceSource: the room's connection evidence
// of the subject, read only through tx (nothing is written). It reads the
// room record, every epoch gate 1..CurrentEpoch (at most MaxEpochs), its
// provider locator, and the connections document of every participant alias
// of each gate (the gate caps participants at MaxGateEntries). Mismatched
// identity or duplicate session evidence within an epoch is a storage error.
//
// An unbound product or a malformed subject is ErrInvalidRequest. No room
// record: Entered and Final false, no intervals. Final needs every epoch
// closed and complete evidence (see complete and finalGate). Intervals are
// the closed, attributed sessions (unattributed ones never count), sorted by
// c.CompareIntervals. Open evidence uses only the current epoch and never
// adds an interval or infers a leave. Revision is the sum of the gates' Seq plus, over every
// connections document, its sessions' Joins+Leaves and its OverflowEvents:
// every stored event delivery and every gate write raises it.
func (s *Service) Attendance(ctx context.Context, tx c.ReadTx, sub c.Subject) (c.MeetingAttendance, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return c.MeetingAttendance{}, err
	}
	out := c.MeetingAttendance{Subject: sub}
	room := &RoomRecord{}
	roomRec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{roomRec}); err != nil {
		return c.MeetingAttendance{}, err
	}
	if !roomRec.Exists() {
		return out, nil
	}
	if room.CurrentEpoch < 1 || room.CurrentEpoch > MaxEpochs {
		return c.MeetingAttendance{}, fmt.Errorf("%w: room epoch %d", errStorage, room.CurrentEpoch)
	}
	if room.Product != string(loc.Product) || room.SpaceID != string(loc.SpaceID) || room.MeetingID != loc.MeetingID {
		return c.MeetingAttendance{}, fmt.Errorf("%w: room subject", errStorage)
	}
	gates := make([]*GateRecord, room.CurrentEpoch)
	gateRecs := make([]record.Record, room.CurrentEpoch)
	for i := range gates {
		gates[i] = &GateRecord{}
		gateRecs[i] = record.NewRecordWithData(EpochKey(loc, i+1), gates[i])
	}
	if err := tx.GetMulti(ctx, gateRecs); err != nil {
		return c.MeetingAttendance{}, err
	}
	type aliasDoc struct {
		epoch int
		pe    ParticipantEntry
		doc   *ConnectionsRecord
		rec   record.Record
	}
	var docs []aliasDoc
	var evidenceRecs []record.Record
	type epochEvidence struct {
		locator        LocatorRecord
		locatorRec     record.Record
		sessions       map[string]struct{}
		pendingMarkers map[string][]ConnectionEntry
	}
	evidence := make([]epochEvidence, len(gates))
	final := true
	for i, g := range gates {
		if !gateRecs[i].Exists() || g.Epoch != i+1 || g.Product != room.Product || g.SpaceID != room.SpaceID || g.MeetingID != room.MeetingID {
			return c.MeetingAttendance{}, fmt.Errorf("%w: gate of epoch %d", errStorage, i+1)
		}
		epoch := &evidence[i]
		// The locator binds the subject and epoch to the provider scope that
		// created them, which may differ from the current configuration.
		epoch.locatorRec = record.NewRecordWithData(LocatorKey(g.Account, g.Mode, g.RoomName), &epoch.locator)
		evidenceRecs = append(evidenceRecs, epoch.locatorRec)
		epoch.sessions = make(map[string]struct{})
		epoch.pendingMarkers = make(map[string][]ConnectionEntry)
		for _, marker := range g.Connections {
			if !marker.Unresolved {
				epoch.pendingMarkers[marker.Alias] = append(epoch.pendingMarkers[marker.Alias], marker)
			}
		}
		out.Revision += int64(g.Seq)
		final = final && finalGate(g)
		for _, pe := range g.Participants {
			d := aliasDoc{epoch: i + 1, pe: pe, doc: &ConnectionsRecord{}}
			d.rec = record.NewRecordWithData(ConnectionsKey(loc, i+1, pe.Alias), d.doc)
			docs, evidenceRecs = append(docs, d), append(evidenceRecs, d.rec)
		}
	}
	if err := tx.GetMulti(ctx, evidenceRecs); err != nil {
		return c.MeetingAttendance{}, err
	}
	for i, g := range gates {
		epoch := &evidence[i]
		lr := &epoch.locator
		if !epoch.locatorRec.Exists() || lr.Account != g.Account || lr.Mode != g.Mode || lr.RoomName != g.RoomName ||
			lr.Epoch != g.Epoch || lr.Product != g.Product || lr.SpaceID != g.SpaceID || lr.MeetingID != g.MeetingID {
			return c.MeetingAttendance{}, fmt.Errorf("%w: provider locator of epoch %d", errStorage, i+1)
		}
	}
	current := gates[len(gates)-1]
	openKnown := current.State == GateOpen && current.ClosingAt == nil && current.ClosedAt == nil &&
		current.Account == s.cf.account && current.Mode == string(s.cf.mode) &&
		!current.HasUnresolvedConnections() && len(current.LiveSuperseded) == 0 && len(current.Ejections) == 0
	var open []c.OpenConnection
	for _, d := range docs {
		if !d.rec.Exists() { // any stored marker for this alias remains pending
			continue
		}
		if d.doc.Epoch != d.epoch || d.doc.Alias != d.pe.Alias {
			return c.MeetingAttendance{}, fmt.Errorf("%w: connections of epoch %d", errStorage, d.epoch)
		}
		final = final && d.doc.complete()
		epoch := &evidence[d.epoch-1]
		if markers := epoch.pendingMarkers[d.pe.Alias]; len(markers) != 0 && d.doc.matchesAttendanceMarkers(markers) {
			delete(epoch.pendingMarkers, d.pe.Alias)
		}
		if openKnown && d.epoch == current.Epoch {
			open, openKnown = d.doc.appendOpenConnections(open, d.pe)
		}
		out.Revision += int64(d.doc.OverflowEvents)
		for _, sf := range d.doc.Sessions {
			if _, duplicate := epoch.sessions[sf.SessionID]; duplicate {
				return c.MeetingAttendance{}, fmt.Errorf("%w: duplicate session in epoch %d", errStorage, d.epoch)
			}
			epoch.sessions[sf.SessionID] = struct{}{}
			out.Revision += int64(sf.Joins + sf.Leaves)
			if !sf.attended() || sf.LeaveAt == nil {
				continue
			}
			out.Intervals = append(out.Intervals, c.ConnectionInterval{Epoch: d.epoch, UserID: d.pe.UserID,
				ContactID: d.pe.ContactID, Kind: c.ParticipantKind(d.pe.Kind), SessionID: sf.SessionID,
				Start: *sf.JoinAt, End: *sf.LeaveAt})
		}
	}
	for _, epoch := range evidence {
		final = final && len(epoch.pendingMarkers) == 0
	}
	slices.SortFunc(out.Intervals, c.CompareIntervals)
	out.Entered, out.Final = true, final
	if openKnown && len(evidence[current.Epoch-1].pendingMarkers) == 0 {
		slices.SortFunc(open, func(a, b c.OpenConnection) int { return strings.Compare(a.SessionID, b.SessionID) })
		out.OpenConnectionsKnown, out.OpenConnections = true, open
	}
	if err := out.Validate(); err != nil { // stored evidence that breaks the port's invariants
		return c.MeetingAttendance{}, fmt.Errorf("%w: %w", errStorage, err)
	}
	return out, nil
}

// matchesAttendanceMarkers checks that each stored resolved marker describes
// a distinct connection the writer would derive from this alias's facts.
func (d ConnectionsRecord) matchesAttendanceMarkers(stored []ConnectionEntry) bool {
	derived := d.Markers()
	for _, marker := range stored {
		i := slices.IndexFunc(derived, func(candidate ConnectionEntry) bool { return sameMarker(marker, candidate) })
		if i < 0 {
			return false
		}
		derived = slices.Delete(derived, i, i+1)
	}
	return true
}

// appendOpenConnections extends the current epoch's observation list.
// Gaps includes readback-confirmed absence without a leave. A supersession
// may also cover an open session before any newer receipt proves a
// contradiction, so check the stored window directly.
func (d ConnectionsRecord) appendOpenConnections(open []c.OpenConnection, pe ParticipantEntry) ([]c.OpenConnection, bool) {
	if len(d.Gaps()) != 0 || len(d.OverflowJoins) != 0 {
		return nil, false
	}
	kind := c.ParticipantKind(pe.Kind)
	for _, fact := range d.Sessions {
		if fact.Unattributed {
			return nil, false
		}
		if !fact.Open() {
			continue
		}
		if pe.UserID == "" || kind.Validate() != nil || fact.SessionID == "" || fact.JoinAt.IsZero() ||
			fact.JoinReceivedAt == nil || fact.JoinReceivedAt.IsZero() ||
			fact.Leaves != 0 || fact.LeaveAtMin != nil || fact.LeaveReceivedAt != nil ||
			slices.ContainsFunc(d.Supersessions, func(sp Supersession) bool {
				return sp.applies(fact.Slot) && !fact.JoinAt.After(sp.Through)
			}) {
			return nil, false
		}
		open = append(open, c.OpenConnection{
			Epoch: d.Epoch, UserID: pe.UserID, ContactID: pe.ContactID, Kind: kind, SessionID: fact.SessionID,
			JoinedAt: *fact.JoinAt, JoinReceivedAt: *fact.JoinReceivedAt,
		})
	}
	return open, true
}

// finalGate: the epoch is closed and its gate holds no unresolved
// connection marker (overflowed sessions) and no unresolved live
// contradiction (a device the room took for gone shown connected).
func finalGate(g *GateRecord) bool {
	return g.ClosedAt != nil && !g.HasUnresolvedConnections() && len(g.LiveSuperseded) == 0
}

// complete: the alias's connection facts are complete enough to settle on:
// no gap (overflow, unknown join, unknown duration, conflict, lost leave,
// contradiction, anomaly), no overflowed join, and no open or unattributed
// session.
func (d ConnectionsRecord) complete() bool {
	return len(d.Gaps()) == 0 && len(d.OverflowJoins) == 0 &&
		!slices.ContainsFunc(d.Sessions, func(s SessionFact) bool { return s.Open() || s.Unattributed })
}
