package room4meetingus

import (
	"context"
	"fmt"
	"slices"

	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.AttendanceSource = (*Service)(nil)

// Attendance implements c.AttendanceSource: the room's connection evidence
// of the subject, read only through tx (nothing is written). It reads the
// room record, every epoch gate 1..CurrentEpoch (at most MaxEpochs; beyond
// it, or a missing or mismatched gate or connections document, it fails
// closed with an error) and the connections document of every participant
// alias of each gate (the gate caps participants at MaxGateEntries).
//
// An unbound product or a malformed subject is ErrInvalidRequest. No room
// record: Entered and Final false, no intervals. Final needs every epoch
// closed and complete evidence (see complete and finalGate). Intervals are
// the closed, attributed sessions (unattributed ones never count), sorted by
// c.CompareIntervals. Revision is the sum of the gates' Seq plus, over every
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
	var docRecs []record.Record
	final := true
	for i, g := range gates {
		if !gateRecs[i].Exists() || g.Epoch != i+1 {
			return c.MeetingAttendance{}, fmt.Errorf("%w: gate of epoch %d", errStorage, i+1)
		}
		out.Revision += int64(g.Seq)
		final = final && finalGate(g)
		for _, pe := range g.Participants {
			d := aliasDoc{epoch: i + 1, pe: pe, doc: &ConnectionsRecord{}}
			d.rec = record.NewRecordWithData(ConnectionsKey(loc, i+1, pe.Alias), d.doc)
			docs, docRecs = append(docs, d), append(docRecs, d.rec)
		}
	}
	if len(docRecs) > 0 { // a gate is created by an admission, but never ask a backend for zero documents
		if err := tx.GetMulti(ctx, docRecs); err != nil {
			return c.MeetingAttendance{}, err
		}
	}
	for _, d := range docs {
		if !d.rec.Exists() { // the participant never connected
			continue
		}
		if d.doc.Epoch != d.epoch || d.doc.Alias != d.pe.Alias {
			return c.MeetingAttendance{}, fmt.Errorf("%w: connections of epoch %d", errStorage, d.epoch)
		}
		final = final && d.doc.complete()
		out.Revision += int64(d.doc.OverflowEvents)
		for _, sf := range d.doc.Sessions {
			out.Revision += int64(sf.Joins + sf.Leaves)
			if !sf.attended() || sf.LeaveAt == nil {
				continue
			}
			out.Intervals = append(out.Intervals, c.ConnectionInterval{Epoch: d.epoch, UserID: d.pe.UserID,
				ContactID: d.pe.ContactID, Kind: c.ParticipantKind(d.pe.Kind), SessionID: sf.SessionID,
				Start: *sf.JoinAt, End: *sf.LeaveAt})
		}
	}
	slices.SortFunc(out.Intervals, c.CompareIntervals)
	out.Entered, out.Final = true, final
	if err := out.Validate(); err != nil { // stored evidence that breaks the port's invariants
		return c.MeetingAttendance{}, fmt.Errorf("%w: %w", errStorage, err)
	}
	return out, nil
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
