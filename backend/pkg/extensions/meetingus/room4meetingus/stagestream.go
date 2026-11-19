package room4meetingus

// From the stored stage to the live stream picture (AskStage storage sheet
// C: "the video provider is told who is on air by one queue that sends one
// change at a time"; backstage docs/askstage/VIDEO_ROOM_BUILD_PLAN.md,
// slice 2). Not wired into any host: the stream port is PROVISIONAL until
// the provider test (provider4meetingus.StreamLayout).
//
// The product privacy target is to broadcast only entitled on-air people.
// Each send uses a read snapshot; stage/revocation writes do not share the
// send lock, so changes after that snapshot can leave an old picture until
// another Sync succeeds or the stream stops. A stop failure is reported as
// ErrStreamNotCleared, not proof of privacy restoration. Activation requires
// verified host authorization, event synchronization and failure recovery.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ErrNothingOnAir: the stage lists nobody, or nobody it lists is connected
// and still entitled. No layout is sent: an empty participant list could let
// the provider show every camera in the room. Not sending would leave the
// provider's LAST picture, so StageStream stops the stream instead.
var ErrNothingOnAir = errors.New("room4meetingus: nobody on air is connected")

// ErrRoomClosing: the current epoch's gate is no longer open (cancelled,
// closing, closed) or past ClosesAt. Nothing more may be streamed from it.
var ErrRoomClosing = errors.New("room4meetingus: the room is closing")

// ErrStreamStopped: the stream's picture could not be set to the stored
// stage, so every stream StageStream may have running for the meeting was
// stopped (fail closed). It comes joined with the cause. The host starts the
// stream again (StageStream.Start) once the stage has someone on air.
var ErrStreamStopped = errors.New("room4meetingus: the stream was stopped: its picture could not be set to the stage")

// ErrStreamNotCleared: a stream StageStream may have running for the meeting
// could not be stopped. It may still show an old picture. It comes joined
// with the causes; the host calls Sync again until it no longer returns
// this. The room stays tracked until a stop succeeds; an unqualified
// "stream ended" advisory cannot identify the active start.
var ErrStreamNotCleared = errors.New("room4meetingus: the stream may still show an old picture")

// OnAir is the stream picture of a room's stored stage.
type OnAir struct {
	Room    string         // the provider room name
	Layout  p.StreamLayout // the on-air provider sessions, in stage order, and the overlay
	Missing []string       // on-air user ids with no connection the provider lists
	Removed []string       // on-air user ids left out: revoked, ejected or missing broadcast consent for a show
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
			if !ok || pe.Alias == "" || pp.Alias.String() != pe.Alias {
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

// OnAirLayout builds the stream picture of the room's stored stage. In one
// read transaction it reads the room record, its current epoch's gate and
// the revocation of every on-air person. Show rooms also read each person's
// current broadcast consent again after reading provider presence. It
// refuses (and so StageStream stops the stream):
//   - a room without a record or gate: c.ErrNoRoom;
//   - a gate made under another provider account or mode: errProvider, with
//     no Room (a stop sent to this account could "succeed" on a 404 while
//     the other account keeps streaming);
//   - a gate not open or past ClosesAt: ErrRoomClosing;
//   - a stored on-air list longer than c.MaxOnAir: ErrInvalidRequest;
//   - any presence error, a truncated listing included (a partial page
//     cannot tell which device of a person is newest);
//   - nobody on air connected and entitled: ErrNothingOnAir (with Missing
//     and Removed filled in).
//
// A show participant without affirmative broadcast consent is excluded.
// A revoked or ejected person, a view-only viewer (c.KindViewer) and a
// person no credential of whom was revealed yet (Pending) are also left out
// (Removed) even when the stage
// still lists them and presence still shows them. The overlay is checked by
// StreamLayout.Validate.
//
// The answer names provider session ids and user ids: like SetStage and
// Stage, this does no caller check of its own (only the product binding), so
// the host MUST authenticate the caller and authorize them as the product's
// host before calling it, or StageStream, from any request path. Neither
// port may be mounted before that host-bound authorization is implemented
// and tested; the product binding alone is not caller authorization.
func (s *Service) OnAirLayout(ctx context.Context, sub c.Subject, overlay string) (OnAir, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return OnAir{}, err
	}
	if s.cf.products[loc.Product].Room == RoomPrivateConversation {
		return OnAir{}, ErrInvalidRequest
	}
	var room *RoomRecord
	var gate *GateRecord
	var out OnAir
	excluded := map[string]bool{}
	binding := s.cf.products[loc.Product]
	showRoom := binding.Room == RoomShow
	read := func() error {
		return s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			room, gate = &RoomRecord{}, &GateRecord{}
			clear(excluded)
			rec := record.NewRecordWithData(RoomKey(loc), room)
			if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
				return err
			}
			if !rec.Exists() {
				return c.ErrNoRoom
			}
			recs := []record.Record{record.NewRecordWithData(EpochKey(loc, room.CurrentEpoch), gate)}
			var revocations []record.Record
			var attendees []attendeeRead
			if room.Stage != nil && len(room.Stage.OnAir) <= c.MaxOnAir {
				for _, uid := range room.Stage.OnAir {
					rev := record.NewRecordWithData(RevocationKey(loc, uid), &RevocationRecord{})
					revocations = append(revocations, rev)
					recs = append(recs, rev)
					a := newAttendeeRead(loc, uid)
					attendees = append(attendees, a)
					recs = append(recs, a.rec)
				}
			}
			if err := tx.GetMulti(ctx, recs); err != nil {
				return err
			}
			if !recs[0].Exists() {
				return c.ErrNoRoom
			}
			for i, r := range revocations {
				if r.Exists() {
					excluded[room.Stage.OnAir[i]] = true
				}
			}
			for i, a := range attendees {
				att := a.stored()
				uid := room.Stage.OnAir[i]
				isCaller := room.Stage.Turn != nil && room.Stage.Turn.UserID == uid
				if !broadcastEligible(att, showRoom || binding.RequireBroadcastConsent || isCaller) {
					excluded[room.Stage.OnAir[i]] = true
				}
			}
			return nil
		})
	}
	validate := func() error {
		if gate.Account != s.cf.account || gate.Mode != string(s.cf.mode) {
			logus.Errorf(ctx, "meetingus stage stream: epoch room belongs to another provider account or mode; not streamed: session=%s epoch=%d", gate.MeetingID, gate.Epoch)
			return errProvider
		}
		out = OnAir{Room: gate.RoomName, Layout: p.StreamLayout{Overlay: overlay}}
		if gate.State != GateOpen || !s.now().Before(gate.ClosesAt) {
			return ErrRoomClosing
		}
		if room.Stage == nil {
			return ErrNothingOnAir
		}
		out.Rev = room.Stage.Rev
		if len(room.Stage.OnAir) > c.MaxOnAir {
			return ErrInvalidRequest
		}
		return nil
	}
	if err := read(); err != nil {
		return out, err
	}
	if err := validate(); err != nil {
		return out, err
	}
	observedEpoch, observedRoom := room.CurrentEpoch, gate.RoomName
	present, err := s.cf.transport.Presence(ctx, observedRoom)
	if err == nil {
		// Presence may block. A participant can withdraw consent, be removed
		// or change turns while the provider prepares its response.
		if err := read(); err != nil {
			return OnAir{}, err
		}
		if err := validate(); err != nil {
			return out, err
		}
		if room.CurrentEpoch != observedEpoch || gate.RoomName != observedRoom {
			return out, ErrRoomClosing
		}
	}
	if turn := room.Stage.Turn; turn != nil && !s.now().Before(turn.EndsAt) {
		excluded[turn.UserID] = true
	}
	var entitled []string
	for _, uid := range room.Stage.OnAir {
		if excluded[uid] || gate.ejectionOf(uid) >= 0 || gate.offAir(uid) {
			out.Removed = append(out.Removed, uid)
			continue
		}
		entitled = append(entitled, uid)
	}
	if err != nil {
		return out, err
	}
	out.Layout.OnAir, out.Missing = onAirSessions(entitled, gate, present)
	if len(out.Layout.OnAir) == 0 {
		return out, ErrNothingOnAir
	}
	return out, out.Layout.Validate()
}

func broadcastEligible(at *c.Attendee, required bool) bool {
	if at == nil {
		return !required
	}
	if at.Removed != nil {
		return false
	}
	if at.Consents == nil || at.Consents.Broadcast == nil {
		return !required
	}
	consent := at.Consents.Broadcast
	return consent.Answer == c.ConsentYes && !consent.At.IsZero() && validIDs(consent.Wording)
}

// StageStream starts, updates and stops rooms' live streams from their
// stored stages, one call at a time for every room it serves.
//
// It is the ONLY way a host may start a stage stream (Start), and one
// StageStream in one process must drive all of a deployment's stage streams
// (a single writer, for example one queue worker): it serialises sends and
// remembers which provider rooms may be streaming in process memory. Two
// replicas calling Sync for one room could deliver an older list after a
// newer one, and a replica that did not start a stream cannot stop it. A
// restarted worker forgets its streams; RecoverKnownLocation can stop existing
// epoch candidates only for locations the host supplies, without fleet discovery
// or cross-process fencing. Provider MaxDuration cutoff is an
// unverified recovery assumption; activation requires verified cutoff and
// host recovery rather than relying on in-memory tracking after restart.
//
// The host calls Sync after every stage change, revocation and presence
// change. Each retry reads a fresh snapshot; writes after that read can
// still race the send. Event synchronization and recovery must be verified
// before activation. Repeated stop refusals retain tracking and can continue
// returning ErrStreamNotCleared until a stop succeeds;
// an unmapped provider error is not evidence that nothing is streaming.
type StageStream struct {
	room *Service
	out  p.LiveStreamer
	mu   sync.Mutex
	// live: per meeting, the provider rooms whose stream this StageStream
	// started or updated and has not seen stopped. A room leaves it on a
	// successful stop; a meeting leaves the map when none is left.
	live map[Location][]string
	// pending: stop attempts that have not confirmed cleanup. Unlike a healthy
	// active stream, even the current room must be stopped before another send.
	// Values retain the initiating cause for retries (nil is also a pending
	// cleanup). Process-local only, with the same restart limitations as live.
	pending map[Location]map[string]error
	// recovery blocks sends until explicit known-location recovery succeeds.
	// Like live/pending this barrier is process-local, not a durable fence.
	recovery map[Location]error
}

// NewStageStream needs the room service and the provider's live streamer.
func NewStageStream(room *Service, out p.LiveStreamer) (*StageStream, error) {
	if room == nil || out == nil {
		return nil, ErrInvalidConfig
	}
	return &StageStream{room: room, out: out, live: map[Location][]string{}}, nil
}

// StreamTarget is what Start needs besides the stage: the destinations and
// the provider-side maximum duration (see p.StreamStart).
type StreamTarget struct {
	Destinations []p.StreamDestination
	MaxDuration  time.Duration
}

// Start starts the room's live stream showing the stored stage's connected,
// entitled on-air people with the given overlay. Any stream it may have
// running for the meeting in another provider room is stopped first. A
// failed stop prevents the start and retains the room for retry, including
// the current room when an earlier cleanup attempt failed.
// If the start may have applied despite an error, its room is tracked and
// stopped with the other tracked streams (see Sync).
func (x *StageStream) Start(ctx context.Context, sub c.Subject, overlay string, to StreamTarget) (OnAir, error) {
	const stopEarlierFirst = true
	return x.run(ctx, sub, overlay, stopEarlierFirst, func(ctx context.Context, oa OnAir) error {
		return x.out.StartStream(ctx, p.StreamStart{Room: oa.Room, Destinations: to.Destinations, Layout: oa.Layout, MaxDuration: to.MaxDuration})
	})
}

// Sync sends the room's current stage to its running stream with the given
// overlay and returns what it sent, subject to the snapshot/send race noted
// above. When the picture cannot be set for any reason (see OnAirLayout;
// also a provider refusal or unknown outcome) it attempts to stop every
// stream it may have running for the meeting and returns the cause joined with
// ErrStreamStopped, or ErrStreamNotCleared when a stop failed. With none
// running it returns the cause alone. After a successful send to the
// current room, a stream it still tracks in an older room of the meeting
// (an earlier epoch) is stopped too. A location not bound to a product is
// refused with nothing sent or stopped. Failed cleanup in any tracked epoch is
// retried before any update; after confirmed cleanup Sync reports
// ErrStreamStopped and requires an explicit Start, retaining the original
// initiating error when there was one.
func (x *StageStream) Sync(ctx context.Context, sub c.Subject, overlay string) (OnAir, error) {
	const stopEarlierFirst = false
	return x.run(ctx, sub, overlay, stopEarlierFirst, func(ctx context.Context, oa OnAir) error {
		return x.out.UpdateStream(ctx, p.StreamUpdate{Room: oa.Room, Layout: oa.Layout})
	})
}

// Ended accepts an unqualified advisory without changing tracking or sending
// provider commands. A delayed event for an earlier start can name the same
// room as its replacement, so this hint cannot prove the current stream ended.
// Tracking is retained until StopStream succeeds, including after a genuine
// natural end; provider stop refusals remain visible as ErrStreamNotCleared.
//
// Deprecated: retained for source compatibility only. Authoritative event
// reconciliation requires a separately defined active-start correlation.
func (x *StageStream) Ended(_ c.Subject, _ string) {}

// run builds the picture, delivers the provider command and clears earlier
// rooms under the same lock.
func (x *StageStream) run(ctx context.Context, sub c.Subject, overlay string, stopEarlierFirst bool, send func(context.Context, OnAir) error) (OnAir, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	loc := subjectLocation(sub)
	if err := x.room.bound(loc); err != nil {
		return OnAir{}, err
	}
	if x.room.cf.products[loc.Product].Room == RoomPrivateConversation {
		return OnAir{}, ErrInvalidRequest
	}
	if cause, required := x.recovery[loc]; required {
		return OnAir{}, errors.Join(ErrStreamNotCleared, cause)
	}
	oa, err := x.room.OnAirLayout(ctx, sub, overlay)
	if err != nil {
		return oa, x.stop(ctx, loc, "", err)
	}
	priorRooms := len(x.live[loc])
	if len(x.pending[loc]) > 0 {
		var causes []error
		for _, cause := range x.pending[loc] {
			causes = append(causes, cause)
		}
		if err := x.stop(ctx, loc, "", nil); err != nil {
			return oa, err
		}
		if !stopEarlierFirst {
			return oa, errors.Join(append(causes, ErrStreamStopped)...)
		}
	}
	if stopEarlierFirst {
		if err := x.stop(ctx, loc, oa.Room, nil); err != nil {
			return oa, err
		}
		if len(x.live[loc]) < priorRooms {
			// Cleanup can block after the original consent read. Resolve the
			// stored stage, room and latest consents before sending a new start.
			oa, err = x.room.OnAirLayout(ctx, sub, overlay)
			if err != nil {
				return oa, x.stop(ctx, loc, "", err)
			}
		}
	}
	if err = send(ctx, oa); err != nil {
		// A definite refusal changed nothing (a room already tracked stays
		// tracked); anything else may be running there now.
		if !p.DefinitelyNotApplied(err) {
			x.track(loc, oa.Room)
		}
		return oa, x.stop(ctx, loc, "", err)
	}
	x.track(loc, oa.Room)
	return oa, x.stop(ctx, loc, oa.Room, nil)
}

// stop stops every tracked stream of loc except a healthy keep room. A
// previously failed stop overrides keep. It uses a fresh context so
// a cancelled request still stops them. With a nil cause it returns nil when
// all stopped. Otherwise the cause, joined with ErrStreamStopped when
// something was stopped, or ErrStreamNotCleared when a stop failed.
func (x *StageStream) stop(ctx context.Context, loc Location, keep string, cause error) error {
	var targets []string
	for _, r := range x.live[loc] {
		_, pending := x.pending[loc][r]
		if r != keep || pending {
			targets = append(targets, r)
		}
	}
	if len(targets) == 0 {
		return cause
	}
	sctx, cancel := x.room.fresh(ctx)
	defer cancel()
	errs := []error{cause}
	for _, r := range targets {
		if err := x.out.StopStream(sctx, r); err != nil {
			if prior, pending := x.pending[loc][r]; pending {
				errs = append(errs, prior)
			} else {
				if x.pending == nil {
					x.pending = map[Location]map[string]error{}
				}
				if x.pending[loc] == nil {
					x.pending[loc] = map[string]error{}
				}
				x.pending[loc][r] = cause
			}
			errs = append(errs, err)
			continue
		}
		x.forget(loc, r)
	}
	if len(errs) > 1 {
		return errors.Join(append(errs, ErrStreamNotCleared)...)
	}
	if cause == nil {
		return nil
	}
	return errors.Join(cause, ErrStreamStopped)
}

func (x *StageStream) track(loc Location, room string) {
	if !slices.Contains(x.live[loc], room) {
		x.live[loc] = append(x.live[loc], room)
	}
}

func (x *StageStream) forget(loc Location, room string) {
	delete(x.pending[loc], room)
	if len(x.pending[loc]) == 0 {
		delete(x.pending, loc)
	}
	rooms := slices.DeleteFunc(x.live[loc], func(r string) bool { return r == room })
	if len(rooms) == 0 {
		delete(x.live, loc)
		return
	}
	x.live[loc] = rooms
}
