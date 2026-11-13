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
)

// compute is the agenda core (a test seam).
var compute = agenda.Compute

var errLoadPanicked = errors.New("roomagenda4meetingus: snapshot load panicked")

// Service serves agendas. Build it with New.
type Service struct {
	room  *room4meetingus.Service
	feed  *feed4meetingus.Feed
	cache *cache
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
	return &Service{room: room, feed: feed, cache: newCache()}
}

// Request asks for the agenda of a room.
type Request struct {
	UserID string
	room4meetingus.Location
}

// snapshot is one consistent read of a room's agenda state at one instant.
type snapshot struct {
	at     time.Time
	reason c.Reason // schedule_unavailable: no timeline
	in     agenda.Input
	res    agenda.Result
	mu     sync.Mutex
	views  map[string]View // per viewer contact id
}

func (s *snapshot) view(viewer string) View {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.views[viewer]; ok {
		return v
	}
	v := view(s.in, s.res, viewer)
	s.views[viewer] = v
	return v
}

// state is what one transaction reads about a room.
type state struct {
	plan  c.AgendaPlan
	epoch int
	gate  *room4meetingus.GateRecord
	log   LogRecord
	conns map[string][]agenda.Interval
}

// read reads the room's agenda state through tx at now: the product's plan,
// the current epoch's gate, adjustment log and connection facts. It only
// reads.
func (s *Service) read(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location, now time.Time) (state, error) {
	plan, err := b.Agenda.AgendaPlan(ctx, room4meetingus.ReadOnly(tx), c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID})
	if err != nil {
		return state{}, fmt.Errorf("agenda plan: %w", err)
	}
	st := state{plan: plan, conns: map[string][]agenda.Interval{}}
	room := &room4meetingus.RoomRecord{}
	roomRec := record.NewRecordWithData(room4meetingus.RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{roomRec}); err != nil {
		return state{}, err
	}
	if !roomRec.Exists() || room.CurrentEpoch < 1 {
		return st, nil // nobody has entered yet: no evidence, no adjustments
	}
	st.epoch = room.CurrentEpoch
	gate := &room4meetingus.GateRecord{}
	gateRec := record.NewRecordWithData(room4meetingus.EpochKey(loc, st.epoch), gate)
	logRec := record.NewRecordWithData(LogKey(loc, st.epoch), &st.log)
	if err := tx.GetMulti(ctx, []record.Record{gateRec, logRec}); err != nil {
		return state{}, err
	}
	if !gateRec.Exists() {
		return state{}, fmt.Errorf("epoch %d has no gate", st.epoch)
	}
	st.gate = gate
	facts, err := s.feed.FactsIn(ctx, tx, loc, st.epoch, now)
	if err != nil {
		return state{}, err
	}
	st.conns = facts.Intervals
	return st, nil
}

// compute evaluates the state at now with the extra adjustments appended.
func (st state) compute(loc room4meetingus.Location, now time.Time, extra ...agenda.Adjustment) (agenda.Input, agenda.Result, bool) {
	if !validPlan(st.plan, loc, st.gate, Grace) {
		return agenda.Input{}, agenda.Result{}, false
	}
	in := buildInput(st.plan, st.conns, append(st.log.adjustments(), extra...), Grace, now)
	res, err := compute(in)
	return in, res, err == nil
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

// Agenda returns the viewer's agenda. It never writes: authority is asked on
// every request; the room's state is read at most once per CacheTTL per
// process (single-flight), and the timeline is evaluated at that read's
// instant (serverNow), so a view is at most CacheTTL old and always
// self-consistent.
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
	return snap.view(m.ContactID), nil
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
	snap := &snapshot{at: at, views: map[string]View{}}
	var valid bool
	if snap.in, snap.res, valid = st.compute(loc, at); !valid {
		logus.Errorf(ctx, "roomagenda4meetingus: invalid agenda plan for %s/%s/%s", loc.Product, loc.SpaceID, loc.MeetingID)
		snap.reason = c.ReasonScheduleUnavailable
	}
	return snap, nil
}
