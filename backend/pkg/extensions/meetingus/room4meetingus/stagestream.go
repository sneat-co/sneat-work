package room4meetingus

// From the stored stage to the live stream picture (AskStage storage sheet
// C: "the video provider is told who is on air by one queue that sends one
// change at a time"; backstage docs/askstage/VIDEO_ROOM_BUILD_PLAN.md,
// slice 2). Not wired into any host: the stream port is PROVISIONAL until
// the provider test (provider4meetingus.StreamLayout).

import (
	"context"
	"errors"
	"sync"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ErrNothingOnAir: the stage lists nobody, or nobody it lists is connected.
// Nothing is sent: an empty participant list could let the provider show
// every camera in the room (fail closed).
var ErrNothingOnAir = errors.New("room4meetingus: nobody on air is connected")

// OnAir is the stream picture of a room's stored stage.
type OnAir struct {
	Room    string         // the provider room name
	Layout  p.StreamLayout // the on-air provider sessions, in stage order, and the overlay
	Missing []string       // on-air user ids with no connection the provider lists
	Rev     int            // the stage revision it was built from
}

// onAirSessions maps on-air user ids to provider sessions: each person's
// epoch alias from the gate, then their newest listed connection (latest
// JoinedAt; a tie goes to the larger session id). People without an alias or
// a listed connection are returned in missing.
func onAirSessions(onAir []string, gate *GateRecord, present []p.PresentParticipant) (sessions, missing []string) {
	for _, uid := range onAir {
		pe, ok := gate.participant(uid)
		var best *p.PresentParticipant
		for i := range present {
			pp := &present[i]
			if !ok || pp.Alias.String() != pe.Alias {
				continue
			}
			if best == nil || pp.JoinedAt.After(best.JoinedAt) ||
				pp.JoinedAt.Equal(best.JoinedAt) && pp.SessionID > best.SessionID {
				best = pp
			}
		}
		if best == nil {
			missing = append(missing, uid)
			continue
		}
		sessions = append(sessions, best.SessionID)
	}
	return sessions, missing
}

// OnAirLayout builds the stream picture of the room's stored stage: it reads
// the room record and its current epoch's gate, then the provider's presence
// (a truncated listing is used as it is: "everyone shown"). A room without a
// record or gate is c.ErrNoRoom; nobody on air connected is ErrNothingOnAir
// (with Missing filled in). The overlay is checked by StreamLayout.Validate.
func (s *Service) OnAirLayout(ctx context.Context, sub c.Subject, overlay string) (OnAir, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return OnAir{}, err
	}
	room, gate := &RoomRecord{}, &GateRecord{}
	if err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		rec := record.NewRecordWithData(RoomKey(loc), room)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if !rec.Exists() {
			return c.ErrNoRoom
		}
		g := record.NewRecordWithData(EpochKey(loc, room.CurrentEpoch), gate)
		if err := tx.GetMulti(ctx, []record.Record{g}); err != nil {
			return err
		}
		if !g.Exists() {
			return c.ErrNoRoom
		}
		return nil
	}); err != nil {
		return OnAir{}, err
	}
	out := OnAir{Room: gate.RoomName, Layout: p.StreamLayout{Overlay: overlay}}
	if room.Stage == nil {
		return out, ErrNothingOnAir
	}
	out.Rev = room.Stage.Rev
	present, err := s.cf.transport.Presence(ctx, gate.RoomName)
	if err != nil && p.KindOf(err) != p.KindTruncated {
		return out, err
	}
	out.Layout.OnAir, out.Missing = onAirSessions(room.Stage.OnAir, gate, present)
	if len(out.Layout.OnAir) == 0 {
		return out, ErrNothingOnAir
	}
	return out, out.Layout.Validate()
}

// StageStream sends rooms' stages to their live streams, one change at a
// time for every room it serves. A host makes one and calls Sync after every
// stage change. A lost or failed send is repaired by calling Sync again: it
// re-reads the stored stage and sends the current list, never an old one.
type StageStream struct {
	room *Service
	out  p.LiveStreamer
	mu   sync.Mutex
}

// NewStageStream needs the room service and the provider's live streamer.
func NewStageStream(room *Service, out p.LiveStreamer) (*StageStream, error) {
	if room == nil || out == nil {
		return nil, ErrInvalidConfig
	}
	return &StageStream{room: room, out: out}, nil
}

// Sync sends the room's current stage to its running stream with the given
// overlay and returns what it sent. It sends nothing when OnAirLayout fails.
func (x *StageStream) Sync(ctx context.Context, sub c.Subject, overlay string) (OnAir, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	oa, err := x.room.OnAirLayout(ctx, sub, overlay)
	if err != nil {
		return oa, err
	}
	return oa, x.out.UpdateStream(ctx, p.StreamUpdate{Room: oa.Room, Layout: oa.Layout})
}
