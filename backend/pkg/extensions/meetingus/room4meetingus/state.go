package room4meetingus

import (
	"context"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Label is the entry button label. Start when nobody is present, Join when
// someone is; both invoke the same admission and assert nothing (Fable's
// interpretation of founder item 88, not a founder statement).
type Label string

const (
	LabelNone  Label = "none" // not open: show the opening time or the reason
	LabelStart Label = "start"
	LabelJoin  Label = "join"
)

// StateRequest asks for the entry button state of a room.
type StateRequest struct {
	UserID string
	Location
}

// StateResult is the entry button state. A non-member always gets only
// Reason not_found, whatever exists.
type StateResult struct {
	Reason        c.Reason
	Class         c.Class
	OpensAt       time.Time
	StartsAt      time.Time
	ClosesAt      time.Time
	Open          bool
	Present       int  // distinct people present (provider readback, cached)
	PresenceKnown bool // false: the readback failed; the label is then Join
	Label         Label
	// Lifecycle (F11, additive) is derived on read from the schedule and the
	// current epoch, never written by State: not_open, open, closing,
	// closed, cancelled or moved; empty for a person the product refused.
	Lifecycle Lifecycle
	// EndsAt is the scheduled end; from it until ClosesAt only reconnects
	// enter (the informal extension).
	EndsAt time.Time
	// RetryAfter is how long until the room opens (not_open, moved); zero
	// otherwise.
	RetryAfter time.Duration
}

func notFound() StateResult {
	return StateResult{Reason: c.ReasonNotFound, Class: c.ClassPolicy, Label: LabelNone}
}

// State reports opensAt, whether the room is open and how many people are
// present, from a single-flight presence readback cached for PresenceTTL.
// It never writes and never allocates anything.
func (s *Service) State(ctx context.Context, req StateRequest) (StateResult, error) {
	if !idPattern.MatchString(req.UserID) || !req.valid() {
		return StateResult{}, ErrInvalidRequest
	}
	if err := s.limit(ctx, OpState, req.UserID); err != nil {
		return StateResult{}, err
	}
	b, ok := s.cf.products[req.Product]
	if !ok {
		return notFound(), nil
	}
	now := s.now()
	var v verdict
	var gate *GateRecord
	var revoked c.Reason
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		gate, revoked = nil, ""
		if v, err = s.authorize(ctx, tx, b, req.UserID, req.Location, now, c.MinDecisionHorizon); err != nil || !lifecycleReason(v) {
			return err
		}
		room, rev := &RoomRecord{}, &RevocationRecord{}
		roomRec, revRec := record.NewRecordWithData(RoomKey(req.Location), room), record.NewRecordWithData(RevocationKey(req.Location, req.UserID), rev)
		if err = tx.GetMulti(ctx, []record.Record{roomRec, revRec}); err != nil {
			return err
		}
		if revRec.Exists() {
			revoked = revokedReason(rev.Reason)
			return nil
		}
		if !roomRec.Exists() {
			return nil
		}
		g, _, err := readGate(ctx, tx, req.Location, room.CurrentEpoch)
		gate = g
		return err
	})
	if err != nil {
		r := serviceReason(err)
		return StateResult{Reason: r, Class: r.Class(), Label: LabelNone}, nil
	}
	if revoked != "" { // the same answer as the product's refusal with that reason (C3)
		v = verdict{reason: revoked}
	}
	if v.reason == c.ReasonNotFound {
		return notFound(), nil
	}
	res := StateResult{Reason: v.reason, Class: v.reason.Class(), Label: LabelNone}
	if !v.sched.OpensAt.IsZero() && v.reason.Class() != c.ClassService {
		res.OpensAt, res.StartsAt, res.ClosesAt, res.EndsAt = v.sched.OpensAt, v.sched.StartsAt, closesAt(v.sched), v.sched.EndsAt
		if gate != nil && gate.OccurrenceRevision == v.sched.OccurrenceRevision {
			res.ClosesAt = gate.ClosesAt // the epoch's deadline, read when it was created
		}
	}
	if lifecycleReason(v) {
		_, known := gateParticipant(gate, req.UserID)
		res.Lifecycle = lifecycleOf(v, gate, now, known)
		if res.Lifecycle == LifecycleNotOpen || res.Lifecycle == LifecycleMoved {
			res.RetryAfter = ceilSecond(v.sched.OpensAt.Sub(now))
		}
	}
	if v.reason != "" || res.Lifecycle != LifecycleOpen {
		if res.Reason == "" { // the epoch closed (or the extension has nobody to reconnect to)
			r := c.ReasonEnded // also for a moved occurrence: its new epoch has nobody to reconnect to
			if gate != nil && !rolled(v, gate, now) {
				r = gate.closedRefusal()
			}
			res.Reason, res.Class = r, r.Class()
		}
		return res, nil
	}
	res.Open, res.Label, res.PresenceKnown = true, LabelStart, true
	if gate != nil && gate.Provider.State == ProviderReady {
		// the room budget protects the provider: when it is spent the
		// readback is skipped and presence is unknown (the label is Join)
		res.PresenceKnown = false
		if s.roomAllows(ctx, OpState, req.Location) {
			res.Present, res.PresenceKnown = s.presence.get(ctx, gate.RoomName, s.now, s.cf.presenceTTL, s.cf.transport)
		}
	}
	if res.Present > 0 || !res.PresenceKnown {
		res.Label = LabelJoin
	}
	return res, nil
}

// lifecycleReason: a verdict whose room lifecycle State reports (admissible,
// or refused by the room's window or the occurrence's cancellation).
func lifecycleReason(v verdict) bool {
	switch v.reason {
	case "", c.ReasonOpensLater, c.ReasonEnded, c.ReasonCancelled:
		return true
	}
	return false
}

// rolled: the occurrence moved away from the gate's epoch (an entry rolls over).
func rolled(v verdict, gate *GateRecord, now time.Time) bool {
	return gate != nil && v.sched.OccurrenceRevision != "" && gate.rollsOver(v.sched, now) != ""
}

func gateParticipant(g *GateRecord, userID string) (ParticipantEntry, bool) {
	if g == nil {
		return ParticipantEntry{}, false
	}
	return g.participant(userID)
}

// lifecycleOf derives the room lifecycle on read (no write) from the verdict
// at now and the current epoch's gate (nil: nobody ever entered), as the
// person sees it: during the extension the room is open only to a person
// who entered the epoch (known), a reconnect; for anyone else it is closed.
func lifecycleOf(v verdict, gate *GateRecord, now time.Time, known bool) Lifecycle {
	moved := rolled(v, gate, now)
	switch {
	case v.reason == c.ReasonCancelled:
		return LifecycleCancelled
	case moved && v.reason == c.ReasonOpensLater:
		return LifecycleMoved
	case v.reason == c.ReasonOpensLater:
		return LifecycleNotOpen
	case moved && v.reason == "" && !v.extension:
		return LifecycleOpen // the next entry rolls the room over to a new epoch
	case moved, gate == nil && v.reason != "", v.extension && !known:
		return LifecycleClosed // the session ended (nobody ever entered, or its occurrence moved away)
	case gate == nil:
		return LifecycleOpen
	case gate.State == GateClosed && gate.CloseReason == CloseCancelled, gate.State == GateClosing && gate.CloseReason == CloseCancelled:
		return LifecycleCancelled
	case gate.State == GateClosed:
		return LifecycleClosed
	case gate.State == GateClosing, !now.Before(gate.ClosesAt), v.reason == c.ReasonEnded:
		return LifecycleClosing // the close is due or under way: "ending" until confirmed
	}
	return LifecycleOpen
}

// StatusRequest asks for the state of one earlier Enter request of the user.
type StatusRequest struct {
	UserID string
	Location
	RequestID string
}

// StatusResult is the polled state of an entry request.
type StatusResult struct {
	Attempt   AttemptState
	Admission AdmissionState
	Reason    c.Reason
	Class     c.Class
	OpensAt   time.Time
}

// Status reports a request's attempt and admission state. Requests are
// per user: another user's request id is indistinguishable from a missing one.
func (s *Service) Status(ctx context.Context, req StatusRequest) (StatusResult, error) {
	if !idPattern.MatchString(req.UserID) || !req.valid() || !requestIDPattern.MatchString(req.RequestID) {
		return StatusResult{}, ErrInvalidRequest
	}
	if err := s.limit(ctx, OpStatus, req.UserID); err != nil {
		return StatusResult{}, err
	}
	id := AttemptID(req.UserID, req.RequestID)
	var res StatusResult
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		res = StatusResult{Reason: c.ReasonNotFound, Class: c.ClassPolicy}
		att, adm := &AttemptRecord{}, &AdmissionRecord{}
		attRec := record.NewRecordWithData(AttemptKey(id), att)
		if err := tx.GetMulti(ctx, []record.Record{attRec}); err != nil || !attRec.Exists() || att.location() != req.Location {
			return err
		}
		res = StatusResult{Attempt: att.State, Reason: att.Reason, Class: att.Class}
		if att.OpensAt != nil {
			res.OpensAt = *att.OpensAt
		}
		if att.Epoch < 1 {
			return nil
		}
		admRec := record.NewRecordWithData(AdmissionKey(req.Location, att.Epoch, id), adm)
		if err := tx.GetMulti(ctx, []record.Record{admRec}); err != nil || !admRec.Exists() {
			return err
		}
		res.Admission = adm.State
		if res.Reason == "" {
			res.Reason, res.Class = adm.Reason, adm.Reason.Class()
		}
		return nil
	})
	if err != nil {
		return StatusResult{Reason: c.ReasonStorageUnavailable, Class: c.ClassService}, nil
	}
	return res, nil
}

// presenceCache is a single-flight, TTL-bounded cache of presence counts for
// the entry button only. It is never used for retirement or recording. A
// readback cut short by the leader's context is not cached; a panicking
// transport still releases the waiters; settled entries older than the TTL
// are evicted whenever a new readback starts.
type presenceCache struct {
	mu      sync.Mutex
	entries map[string]*presenceEntry
}

type presenceEntry struct {
	at    time.Time
	n     int
	known bool
	done  chan struct{} // closed when the in-flight readback settles
}

func newPresenceCache() *presenceCache { return &presenceCache{entries: map[string]*presenceEntry{}} }

func settledEntry(en *presenceEntry) bool {
	select {
	case <-en.done:
		return true
	default:
		return false
	}
}

func (pc *presenceCache) get(ctx context.Context, room string, now func() time.Time, ttl time.Duration, t p.Transport) (int, bool) {
	pc.mu.Lock()
	en := pc.entries[room]
	if en != nil && settledEntry(en) {
		if now().Sub(en.at) < ttl {
			pc.mu.Unlock()
			return en.n, en.known
		}
		en = nil
	}
	if en != nil { // in flight: wait for it
		pc.mu.Unlock()
		select {
		case <-en.done:
			return en.n, en.known
		case <-ctx.Done():
			return 0, false
		}
	}
	for k, old := range pc.entries { // evict settled, stale entries
		if settledEntry(old) && now().Sub(old.at) >= ttl {
			delete(pc.entries, k)
		}
	}
	en = &presenceEntry{done: make(chan struct{})}
	pc.entries[room] = en
	pc.mu.Unlock()
	finished := false
	defer func() {
		if finished {
			return
		}
		// the transport panicked: release the waiters, cache nothing, re-panic
		pc.mu.Lock()
		en.known = false
		delete(pc.entries, room)
		close(en.done)
		pc.mu.Unlock()
	}()
	// A truncated listing (p.KindTruncated) is "unknown" here, not "everyone
	// shown": the state label then offers Join, and entry itself reads the
	// truncation conservatively (review 3 minor 4).
	present, err := t.Presence(ctx, room)
	aliases := map[string]bool{}
	for _, pp := range present {
		aliases[pp.Alias.String()] = true
	}
	pc.mu.Lock()
	en.at, en.n, en.known = now(), len(aliases), err == nil
	if err != nil && ctx.Err() != nil {
		delete(pc.entries, room) // the caller went away: not a provider answer
	}
	close(en.done)
	finished = true
	pc.mu.Unlock()
	return en.n, en.known
}
