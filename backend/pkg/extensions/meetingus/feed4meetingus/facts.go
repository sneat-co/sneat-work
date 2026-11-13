package feed4meetingus

import (
	"context"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/meetingtime4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// snapshot is one consistent read of an epoch's connection facts.
type snapshot struct {
	gate     room4meetingus.GateRecord
	docs     map[string]room4meetingus.ConnectionsRecord // by alias; only aliases with facts
	complete bool
}

// read takes the snapshot in one read-only transaction: the gate, every
// participant's connections document, and whether any stored event still
// blocks the room (received, unmatched or malformed connection events).
func (f *Feed) read(ctx context.Context, loc room4meetingus.Location, epoch int) (snapshot, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return snapshot{}, err
	}
	var s snapshot
	err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		s = snapshot{docs: map[string]room4meetingus.ConnectionsRecord{}}
		gateRec := record.NewRecordWithData(room4meetingus.EpochKey(loc, epoch), &s.gate)
		if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
			return err
		}
		if !gateRec.Exists() {
			return ErrUnknownEpoch
		}
		recs := make([]record.Record, len(s.gate.Participants))
		docs := make([]room4meetingus.ConnectionsRecord, len(recs))
		for i, pe := range s.gate.Participants {
			recs[i] = record.NewRecordWithData(room4meetingus.ConnectionsKey(loc, epoch, pe.Alias), &docs[i])
		}
		if err := tx.GetMulti(ctx, recs); err != nil {
			return err
		}
		for i, r := range recs {
			if r.Exists() {
				s.docs[s.gate.Participants[i].Alias] = docs[i]
			}
		}
		q := dal.From(dal.NewCollectionRef(inboxCollection, "", room4meetingus.ExtKey())).NewQuery().
			WhereField("blocksRoom", dal.Equal, s.gate.RoomName).Limit(1).
			SelectIntoRecord(func() record.Record { return record.NewRecordWithData(InboxKey(""), &InboxRecord{}) })
		blocking, err := queryIDs(ctx, tx, q, 1)
		if err != nil {
			return err
		}
		s.complete = len(blocking) == 0 && !s.gate.HasUnresolvedConnections() && s.gapless(f.cf.Now(), f.cf.LeaveGrace)
		return nil
	})
	if err != nil {
		return snapshot{}, fmt.Errorf("feed4meetingus: read connection facts: %w", err)
	}
	return s, nil
}

// gapless: no alias has a gap, and no connection is still open longer than
// the leave grace after the room closed (its leave event is missing).
func (s snapshot) gapless(now time.Time, grace time.Duration) bool {
	lostLeave := !now.Before(s.gate.ClosesAt.Add(grace))
	for _, d := range s.docs {
		if len(d.Gaps()) > 0 {
			return false
		}
		for _, ss := range d.Sessions {
			if lostLeave && ss.Open() {
				return false
			}
		}
	}
	return true
}

// Connections returns the provider connection intervals of one epoch keyed
// by the PRODUCT's contact id (through the admission the alias was first
// admitted with), exactly the evidence attendance4meetingus and
// agenda4meetingus take, and complete=false whenever any connection event of
// the epoch's room is unprocessed, unmatched or malformed, the gate holds an
// unresolved marker, an alias's facts have a gap (overflow, unknown join,
// unknown duration, conflicting reports, an anomaly), or a connection is
// still open DefaultLeaveGrace after the room closed. A participant without
// any connection is absent from the map. An unknown epoch is ErrUnknownEpoch.
func (f *Feed) Connections(ctx context.Context, loc room4meetingus.Location, epoch int) (map[string][]meetingtime4meetingus.Interval, bool, error) {
	s, err := f.read(ctx, loc, epoch)
	if err != nil {
		return nil, false, err
	}
	out := map[string][]meetingtime4meetingus.Interval{}
	for _, pe := range s.gate.Participants {
		if iv := s.docs[pe.Alias].Intervals(); len(iv) > 0 {
			out[pe.ContactID] = append(out[pe.ContactID], iv...)
		}
	}
	return out, s.complete, nil
}

// JoinFact is the first provider join of a kind of participant.
type JoinFact struct {
	ContactID  string
	SessionID  string
	At         time.Time // provider join instant
	ReceivedAt time.Time // when that join evidence first reached us
}

// FirstJoin returns the earliest provider join (by provider time, then
// receipt, then contact id) of any participant of the given kind in the
// epoch: for c.KindMentor, the mentor-presence fact (only a signed provider
// join establishes it; entering the room or holding a token does not).
// found is false when nobody of that kind has joined; complete is as for
// Connections.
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
			if ss.JoinAt == nil {
				continue
			}
			j := JoinFact{ContactID: pe.ContactID, SessionID: ss.SessionID, At: *ss.JoinAt, ReceivedAt: *ss.JoinReceivedAt}
			if !found || earlierJoin(j, best) {
				best, found = j, true
			}
		}
	}
	return best, found, s.complete, nil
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
