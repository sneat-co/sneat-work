package room4meetingus

// From the stored stage to the live stream picture (AskStage storage sheet
// C: "the video provider is told who is on air by one queue that sends one
// change at a time"; backstage docs/askstage/VIDEO_ROOM_BUILD_PLAN.md,
// slice 2). Not wired into any host: the stream port is PROVISIONAL until
// the provider test (provider4meetingus.StreamLayout).

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ErrNothingOnAir: the stage lists nobody, or nobody it lists is connected.
// No layout is sent: an empty participant list could let the provider show
// every camera in the room. Not sending leaves the provider showing its LAST
// picture, which may hold someone just taken off air, so StageStream.Sync
// stops the stream instead (see Sync).
var ErrNothingOnAir = errors.New("room4meetingus: nobody on air is connected")

// ErrStreamStopped: Sync could not set the stream's picture to the stored
// stage, so it stopped the stream (fail closed). It comes joined with the
// cause. The host starts the stream again (StartStream) once the stage has
// someone on air who is connected.
var ErrStreamStopped = errors.New("room4meetingus: the stream was stopped: its picture could not be set to the stage")

// ErrStreamNotCleared: Sync could not set the stream's picture AND could not
// stop the stream, or could not tell which provider room to stop. The stream
// may still show an old picture. It comes joined with the causes; the host
// must call Sync again (or StopStream itself) until it no longer returns
// this.
var ErrStreamNotCleared = errors.New("room4meetingus: the stream may still show an old picture")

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
//
// Known working default: presence keeps listing a departed connection for up
// to PresenceDepartureLag, so for one person with two devices a closed device
// that joined later can win over the live one, and the stream shows that
// person's frozen or black picture until a Sync after presence drops it. It
// is the same person (no one off the stage is shown); the host syncs again
// on presence changes to repair it.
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
//
// Only people on the stored stage's on-air list can be in the layout. The
// answer names provider session ids and user ids: like SetStage and Stage,
// this does no caller check of its own (only the product binding), so the
// host MUST authenticate the caller and authorize them as the product's host
// before calling it, or Sync, from any request path.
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
	// rooms: per location, the provider room this StageStream last sent a
	// picture to, so a later failed Sync can stop that stream even when the
	// room record cannot be read. One entry per meeting served; kept after a
	// stop (stopping a stopped stream is success).
	rooms map[Location]string
}

// NewStageStream needs the room service and the provider's live streamer.
func NewStageStream(room *Service, out p.LiveStreamer) (*StageStream, error) {
	if room == nil || out == nil {
		return nil, ErrInvalidConfig
	}
	return &StageStream{room: room, out: out, rooms: map[Location]string{}}, nil
}

// Sync sends the room's current stage to its running stream with the given
// overlay and returns what it sent. It fails closed: the stream either shows
// exactly the stored stage's connected on-air people, or it is stopped. When
// the picture cannot be set for any reason (nobody on air connected, a read
// or presence failure, a bad overlay, a provider refusal or unknown outcome)
// it stops the room's stream and returns the cause joined with
// ErrStreamStopped; if it cannot stop it, the cause joined with
// ErrStreamNotCleared. A location not bound to a product is refused with
// nothing sent or stopped, and a meeting with no room record and nothing
// sent before has no stream to stop (c.ErrNoRoom alone). Like OnAirLayout,
// the host must authorize the caller as the product's host first.
func (x *StageStream) Sync(ctx context.Context, sub c.Subject, overlay string) (OnAir, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	loc := subjectLocation(sub)
	if err := x.room.bound(loc); err != nil {
		return OnAir{}, err
	}
	oa, err := x.room.OnAirLayout(ctx, sub, overlay)
	if err == nil {
		if err = x.out.UpdateStream(ctx, p.StreamUpdate{Room: oa.Room, Layout: oa.Layout}); err == nil {
			x.rooms[loc] = oa.Room
			return oa, nil
		}
	}
	return oa, x.stop(ctx, loc, oa.Room, err)
}

// stop stops every stream that may show an old picture of loc: the room the
// stage was read from and the room last sent to, when they differ.
func (x *StageStream) stop(ctx context.Context, loc Location, read string, cause error) error {
	var targets []string
	for _, r := range []string{read, x.rooms[loc]} {
		if r != "" && !slices.Contains(targets, r) {
			targets = append(targets, r)
		}
	}
	if len(targets) == 0 {
		if errors.Is(cause, c.ErrNoRoom) {
			return cause
		}
		return errors.Join(cause, ErrStreamNotCleared)
	}
	errs := []error{cause}
	for _, r := range targets {
		if err := x.out.StopStream(ctx, r); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 1 {
		return errors.Join(append(errs, ErrStreamNotCleared)...)
	}
	return errors.Join(cause, ErrStreamStopped)
}
