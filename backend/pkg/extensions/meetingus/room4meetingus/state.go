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
}

func notFound() StateResult {
	return StateResult{Reason: c.ReasonNotFound, Class: c.ClassPolicy, Label: LabelNone}
}

// State reports opensAt, whether the room is open and how many people are
// present, from a single-flight presence readback cached for PresenceTTL.
// It never writes and never allocates anything.
func (s *Service) State(ctx context.Context, req StateRequest) (StateResult, error) {
	if req.UserID == "" || !req.valid() {
		return StateResult{}, ErrInvalidRequest
	}
	b, ok := s.cf.products[req.Product]
	if !ok {
		return notFound(), nil
	}
	now := s.now()
	var v verdict
	var gate *GateRecord
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		gate = nil
		if v, err = s.authorize(ctx, tx, b, req.UserID, req.Location, now); err != nil || v.reason != "" {
			return err
		}
		room := &RoomRecord{}
		roomRec := record.NewRecordWithData(RoomKey(req.Location), room)
		if err = tx.GetMulti(ctx, []record.Record{roomRec}); err != nil || !roomRec.Exists() {
			return err
		}
		g, _, err := readGate(ctx, tx, req.Location, room.CurrentEpoch)
		gate = g
		return err
	})
	if err != nil {
		r := serviceReason(err)
		return StateResult{Reason: r, Class: r.Class(), Label: LabelNone}, nil
	}
	if v.reason == c.ReasonNotFound {
		return notFound(), nil
	}
	res := StateResult{Reason: v.reason, Class: v.reason.Class(), Label: LabelNone}
	if !v.sched.OpensAt.IsZero() && v.reason.Class() != c.ClassService {
		res.OpensAt, res.StartsAt, res.ClosesAt = v.sched.OpensAt, v.sched.StartsAt, closesAt(v.sched)
	}
	if v.reason != "" {
		return res, nil
	}
	res.Open, res.Label, res.PresenceKnown = true, LabelStart, true
	if gate != nil && gate.Provider.State == ProviderReady {
		res.Present, res.PresenceKnown = s.presence.get(ctx, gate.RoomName, s.now, s.cf.presenceTTL, s.cf.transport)
	}
	if res.Present > 0 || !res.PresenceKnown {
		res.Label = LabelJoin
	}
	return res, nil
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
	if req.UserID == "" || !req.valid() || !requestIDPattern.MatchString(req.RequestID) {
		return StatusResult{}, ErrInvalidRequest
	}
	id := AttemptID(req.UserID, req.RequestID)
	var res StatusResult
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		res = StatusResult{Reason: c.ReasonNotFound, Class: c.ClassPolicy}
		att, adm := &AttemptRecord{}, &AdmissionRecord{}
		attRec := record.NewRecordWithData(AttemptKey(req.Location, id), att)
		if err := tx.GetMulti(ctx, []record.Record{attRec}); err != nil || !attRec.Exists() {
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
// the entry button only. It is never used for retirement or recording.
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

func (pc *presenceCache) get(ctx context.Context, room string, now func() time.Time, ttl time.Duration, t p.Transport) (int, bool) {
	pc.mu.Lock()
	en := pc.entries[room]
	if en != nil {
		select {
		case <-en.done:
			if now().Sub(en.at) < ttl {
				pc.mu.Unlock()
				return en.n, en.known
			}
			en = nil
		default: // in flight: wait for it below
		}
	}
	if en == nil {
		en = &presenceEntry{done: make(chan struct{})}
		pc.entries[room] = en
		pc.mu.Unlock()
		present, err := t.Presence(ctx, room)
		aliases := map[string]bool{}
		for _, pp := range present {
			aliases[pp.Alias.String()] = true
		}
		pc.mu.Lock()
		en.at, en.n, en.known = now(), len(aliases), err == nil
		close(en.done)
		pc.mu.Unlock()
		return en.n, en.known
	}
	pc.mu.Unlock()
	select {
	case <-en.done:
		return en.n, en.known
	case <-ctx.Done():
		return 0, false
	}
}
