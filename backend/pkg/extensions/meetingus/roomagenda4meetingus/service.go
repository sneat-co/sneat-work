// Package roomagenda4meetingus serves the agenda of a group room (plan
// F16b): the read endpoint's per-viewer timeline and the one write path for
// agenda adjustments. Decisions are in README.md.
package roomagenda4meetingus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/feed4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

const (
	// CacheTTL is how long a room snapshot serves readers (per process).
	CacheTTL = time.Second
	// loadBound bounds a snapshot load detached from its leader's request.
	loadBound = 10 * time.Second
	// Grace is the agenda's evidence-lateness tolerance (the core default).
	Grace = agenda.DefaultGrace
	// PlanLogInterval: during a plan-source outage a snapshot is loaded about
	// once a second per room; its ERROR is logged at most once per room per
	// interval, with the number of failures not logged since (PR 79 R3 nit).
	PlanLogInterval = time.Minute
	// maxLogRooms bounds the outage-log limiter's rooms (stale ones go first).
	maxLogRooms = 4096
)

// compute is the agenda core (a test seam).
var compute = agenda.Compute

var errLoadPanicked = errors.New("roomagenda4meetingus: snapshot load panicked")

// Service serves agendas. Build it with New.
type Service struct {
	room  *room4meetingus.Service
	feed  *feed4meetingus.Feed
	cache *cache
	plog  *logLimiter
	// afterReads is a test seam: it runs inside the adjustment transaction
	// after every read and before the write.
	afterReads func()
}

// New builds the agenda service over the room core and its provider feed
// (both required: a nil one is a wiring error and panics).
func New(room *room4meetingus.Service, feed *feed4meetingus.Feed) *Service {
	if room == nil || feed == nil {
		panic("roomagenda4meetingus.New: nil room or feed")
	}
	return &Service{room: room, feed: feed, cache: newCache(), plog: &logLimiter{rooms: map[room4meetingus.Location]*logRoom{}}}
}

// Request asks for the agenda of a room.
type Request struct {
	UserID string
	room4meetingus.Location
	// ETag is the etag of the view the client holds ("" for none): when it
	// is the current view's, the answer is notModified (M2).
	ETag string
}

// ReviewPlanChanged is the review reason of a live plan that differs from
// the pinned one (B1): the difference is ignored, the session is flagged.
const ReviewPlanChanged = "plan_changed"

// ReasonPlanUnavailable: the product's plan source failed and no pin is
// frozen (R2-M1). With a pin the view is the last pin's timeline with
// planUnavailable and no adjustments; without one there is no timeline.
const ReasonPlanUnavailable c.Reason = "plan_unavailable"

// snapshot is one consistent read of a room's agenda state at one instant:
// one Compute, from which every viewer's view is derived (m5).
type snapshot struct {
	at     time.Time
	reason c.Reason // schedule_unavailable: no timeline
	cp     computed
	// epoch and conns are what the adjustment transaction validates against
	// (m6): the connection facts of the snapshot, at most CacheTTL old.
	epoch int
	conns map[string][]agenda.Interval
	mu    sync.Mutex
	views map[string]View // per viewer contact id
}

func (s *snapshot) view(viewer string) View {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.views[viewer]; ok {
		return v
	}
	v := s.cp.view(viewer)
	s.views[viewer] = v
	return v
}

// state is what one transaction reads about a room.
type state struct {
	plan c.AgendaPlan
	// pinned: plan is the epoch's frozen pin; changed: the live plan's hash
	// differs from it; bad: the pin cannot be decoded (fail closed);
	// unavailable: the live plan source failed before a frozen pin, so plan
	// is the last pin (noPlan: there is none) (R2-M1).
	pinned, changed, bad, unavailable, noPlan bool
	epoch                                     int
	gate                                      *room4meetingus.GateRecord
	gateRec                                   record.Record
	log                                       LogRecord
	conns                                     map[string][]agenda.Interval
}

func (s *Service) livePlan(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location) (c.AgendaPlan, error) {
	p, err := b.Agenda.AgendaPlan(ctx, room4meetingus.ReadOnly(tx), c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID})
	if err != nil {
		return c.AgendaPlan{}, fmt.Errorf("agenda plan: %w", err)
	}
	return p, nil
}

// readEpoch reads the epoch's gate and adjustment log through tx.
func readEpoch(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, st *state) error {
	st.gate = &room4meetingus.GateRecord{}
	st.gateRec = record.NewRecordWithData(room4meetingus.EpochKey(loc, st.epoch), st.gate)
	logRec := record.NewRecordWithData(LogKey(loc, st.epoch), &st.log)
	if err := tx.GetMulti(ctx, []record.Record{st.gateRec, logRec}); err != nil {
		return err
	}
	if !st.gateRec.Exists() {
		return fmt.Errorf("epoch %d has no gate", st.epoch)
	}
	return nil
}

// resolvePlan sets the plan the adjustment transaction uses at now (B1):
// the epoch's pin once it is frozen (from the start), else the live plan,
// whose failure aborts the transaction.
func (s *Service) resolvePlan(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	st *state, now time.Time) error {
	if st.gate != nil && st.gate.AgendaPlan.Frozen(st.gate.StartsAt, now) {
		st.pinned = true
		st.usePin()
		return nil
	}
	var err error
	st.plan, err = s.livePlan(ctx, tx, b, loc)
	return err
}

// snapshotPlan is resolvePlan for the read-only snapshot, which also
// compares the live plan with a frozen pin (plan_changed) and never fails on
// the plan source (R2-M1): with a frozen pin the comparison is skipped;
// before one the last pin (if any) is used and the state is unavailable.
func (s *Service) snapshotPlan(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	st *state, now time.Time) {
	live, err := s.livePlan(ctx, tx, b, loc)
	if err != nil {
		if ok, skipped := s.plog.allow(loc, now); ok {
			logus.Errorf(ctx, "roomagenda4meetingus: live agenda plan unavailable for %s/%s/%s (%d failures not logged since the last report): %v",
				loc.Product, loc.SpaceID, loc.MeetingID, skipped, err)
		}
	}
	switch {
	case st.gate != nil && st.gate.AgendaPlan.Frozen(st.gate.StartsAt, now):
		st.pinned = true
		st.usePin()
		st.changed = err == nil && room4meetingus.PlanHash(live) != st.gate.AgendaPlan.Hash
	case err == nil:
		st.plan = live
	case st.gate == nil || st.gate.AgendaPlan == nil:
		st.unavailable, st.noPlan = true, true
	default:
		st.unavailable = true
		st.usePin()
	}
}

// usePin decodes the gate's pin into plan (bad when it cannot be decoded).
func (st *state) usePin() {
	p, err := st.gate.AgendaPlan.Plan()
	st.plan, st.bad = p, err != nil
}

// read reads the room's agenda state through tx at now for a snapshot: the
// current epoch's gate (once) and adjustment log, the plan (pinned or live)
// and the connection facts. It only reads.
func (s *Service) read(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location, now time.Time) (state, error) {
	st := state{conns: map[string][]agenda.Interval{}}
	room := &room4meetingus.RoomRecord{}
	roomRec := record.NewRecordWithData(room4meetingus.RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{roomRec}); err != nil {
		return state{}, err
	}
	if roomRec.Exists() && room.CurrentEpoch >= 1 {
		st.epoch = room.CurrentEpoch
		if err := readEpoch(ctx, tx, loc, &st); err != nil {
			return state{}, err
		}
	}
	s.snapshotPlan(ctx, tx, b, loc, &st, now)
	if st.gate == nil {
		return st, nil // nobody has entered yet: no evidence, no adjustments
	}
	facts, err := s.feed.FactsOf(ctx, tx, loc, st.epoch, *st.gate, now)
	if err != nil {
		return state{}, err
	}
	st.conns = facts.Intervals
	return st, nil
}

// compute evaluates the state at now with the extra adjustments appended.
func (st state) compute(loc room4meetingus.Location, now time.Time, extra ...agenda.Adjustment) (computed, bool) {
	if st.bad || !validPlan(st.plan, loc, st.gate, Grace) {
		return computed{}, false
	}
	in := buildInput(st.plan, st.conns, append(st.log.adjustments(st.plan.Roster), extra...), Grace, now)
	res, err := compute(in)
	return computed{in: in, res: res, pinned: st.pinned, changed: st.changed, unavailable: st.unavailable,
		logBytes: logBytes(loc, st.epoch, st.log)}, err == nil
}

func (s *Service) binding(loc room4meetingus.Location) (room4meetingus.ProductBinding, bool) {
	b, ok := s.room.Product(loc.Product)
	return b, ok && b.Agenda != nil
}

func (s *Service) ro(ctx context.Context, f func(ctx context.Context, tx dal.ReadTransaction) error) error {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	return db.RunReadonlyTransaction(ctx, f)
}

func unavailable(err error) error {
	if errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", room4meetingus.ErrServiceUnavailable, err)
}

// Agenda returns the viewer's agenda. It never writes (not even a plan
// pin): authority is asked on every request; the room's state is read at
// most once per CacheTTL per process (single-flight), and the timeline is
// evaluated at that read's instant (serverNow), so a view is at most
// CacheTTL old and always self-consistent.
func (s *Service) Agenda(ctx context.Context, req Request) (View, error) {
	if !room4meetingus.ValidID(req.UserID) || !req.Valid() {
		return View{}, room4meetingus.ErrInvalidRequest
	}
	if err := s.room.LimitUser(ctx, room4meetingus.OpAgenda, req.UserID); err != nil {
		return View{}, err
	}
	b, ok := s.binding(req.Location)
	if !ok {
		return reasonView(c.ReasonNotFound), nil
	}
	var m room4meetingus.Member
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		m, ok, err = s.room.AuthorizeMember(ctx, tx, b, req.UserID, req.Location, s.room.Now())
		return err
	})
	if err != nil {
		return View{}, unavailable(err)
	}
	if !ok {
		return reasonView(c.ReasonNotFound), nil
	}
	snap, err := s.cache.get(ctx, req.Location, s.room.Now, CacheTTL, loadBound, func(ctx context.Context) (*snapshot, error) {
		return s.load(ctx, b, req.Location)
	})
	if err != nil {
		return View{}, unavailable(err)
	}
	if snap.reason != "" {
		return reasonView(snap.reason), nil
	}
	v := snap.view(m.ContactID)
	if req.ETag != "" && req.ETag == v.ETag {
		return notModified(v), nil
	}
	return v, nil
}

func (s *Service) load(ctx context.Context, b room4meetingus.ProductBinding, loc room4meetingus.Location) (*snapshot, error) {
	var st state
	at := s.room.Now()
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		st, err = s.read(ctx, tx, b, loc, at)
		return err
	})
	if err != nil {
		return nil, err
	}
	snap := &snapshot{at: at, views: map[string]View{}, epoch: st.epoch, conns: st.conns}
	if st.noPlan {
		snap.reason = ReasonPlanUnavailable
		return snap, nil
	}
	var valid bool
	if snap.cp, valid = st.compute(loc, at); !valid {
		logus.Errorf(ctx, "roomagenda4meetingus: invalid agenda plan for %s/%s/%s", loc.Product, loc.SpaceID, loc.MeetingID)
		snap.reason = c.ReasonScheduleUnavailable
	}
	return snap, nil
}

// logLimiter lets one ERROR per room through per PlanLogInterval and counts
// the ones it holds back (per process).
type logLimiter struct {
	mu    sync.Mutex
	rooms map[room4meetingus.Location]*logRoom
}

type logRoom struct {
	at      time.Time
	skipped int
}

// allow reports whether the room's message may be logged at now, and how
// many were held back since the last one that was.
func (l *logLimiter) allow(room room4meetingus.Location, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.rooms[room]
	if ok && now.Sub(r.at) < PlanLogInterval {
		r.skipped++
		return false, 0
	}
	if !ok && len(l.rooms) >= maxLogRooms {
		for k, v := range l.rooms {
			if now.Sub(v.at) >= PlanLogInterval {
				delete(l.rooms, k)
			}
		}
	}
	skipped := 0
	if ok {
		skipped = r.skipped
	}
	l.rooms[room] = &logRoom{at: now}
	return true, skipped
}

// ServesHTTP delegates to the room (room4meetingus.ProductBinding.InProcessOnly).
func (s *Service) ServesHTTP(product coretypes.ExtID) bool { return s.room.ServesHTTP(product) }
