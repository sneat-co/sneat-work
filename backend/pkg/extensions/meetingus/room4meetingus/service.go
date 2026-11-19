package room4meetingus

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Service is the room entry core. Build it with New.
type Service struct {
	cf        config
	presence  *presenceCache
	readbacks *readbackLimiter
	hooks     hooks
	entropy   io.Reader // room-name randomness; crypto/rand outside tests
}

// hooks are test seams between the transactions of an entry.
type hooks struct {
	afterTx1, afterProvider, afterTx2, afterMint func()
	detached                                     func(cancel context.CancelFunc) // receives the work context's cancel
}

func call(f func()) {
	if f != nil {
		f()
	}
}

// New builds a Service. WithClock, WithTransport, WithAliasKey, WithProduct
// and WithIntentRecovery are required.
func New(opts ...Option) (*Service, error) {
	cf := config{lifetime: DefaultTokenLifetime, admissionTTL: DefaultAdmissionTTL, presenceTTL: DefaultPresenceTTL,
		freshness: DefaultPresenceFreshness, claimTTL: DefaultClaimTTL, poll: DefaultPollInterval, sleep: sleepTimer,
		readback: DefaultReadbackInterval, confirm: DefaultConfirmInterval, sweep: DefaultSweepInterval}
	for _, o := range opts {
		o(&cf)
	}
	if cf.settle == 0 {
		cf.settle = DefaultSettleTimeout
	}
	if cf.work == 0 {
		cf.work = cf.admissionTTL + cf.claimTTL
	}
	if cf.limiter == nil && cf.now != nil {
		cf.limiter = NewMemoryRateLimiter(cf.now, DefaultRateLimits)
	}
	if err := cf.validate(); err != nil {
		return nil, err
	}
	return &Service{cf: cf, presence: newPresenceCache(), readbacks: newReadbackLimiter(), entropy: rand.Reader}, nil
}

// detach returns the context for the work of an entry, from the intent
// write on: it keeps the request's values (the database) but not its
// cancellation, bounded by the work timeout.
func (s *Service) detach(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cf.work)
	if s.hooks.detached != nil {
		s.hooks.detached(cancel)
	}
	return ctx, cancel
}

// fresh returns the context of a final settle transaction: a new, short bound
// that runs even when the work timeout has passed.
func (s *Service) fresh(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), s.cf.settle)
}

// limit asks the per-user RateLimiter; it runs before anything is read or written.
func (s *Service) limit(ctx context.Context, op Op, userID string) error {
	if ok, wait := s.cf.limiter.AllowUser(ctx, op, userID); !ok {
		return &RateLimitedError{RetryAfter: wait}
	}
	return nil
}

// roomAllows asks the per-room RateLimiter, for an allowed requester only.
func (s *Service) roomAllows(ctx context.Context, op Op, loc Location) bool {
	ok, _ := s.cf.limiter.AllowRoom(ctx, op, loc)
	return ok
}

// Service-side error sentinels. They never carry provider bodies or credentials.
var (
	errAuthority = errors.New("room4meetingus: authority unavailable")
	errSchedule  = errors.New("room4meetingus: schedule unavailable")
	errProvider  = errors.New("room4meetingus: provider unavailable")
	errStorage   = errors.New("room4meetingus: storage inconsistent")
)

// serviceReason maps an internal failure to the reason recorded for it.
func serviceReason(err error) c.Reason {
	switch {
	case errors.Is(err, errAuthority):
		return c.ReasonAuthorityUnavailable
	case errors.Is(err, errSchedule):
		return c.ReasonScheduleUnavailable
	case errors.Is(err, errProvider):
		return c.ReasonProviderUnavailable
	}
	return c.ReasonStorageUnavailable
}

func (s *Service) now() time.Time { return s.cf.now() }

func (s *Service) rw(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error) error {
	return facade.RunReadwriteTransaction(ctx, f)
}

func (s *Service) ro(ctx context.Context, f func(ctx context.Context, tx dal.ReadTransaction) error) error {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	return db.RunReadonlyTransaction(ctx, f)
}

// readOnly is what the product ports receive: read methods only, so a port
// cannot write through the room's transaction even by type assertion.
type readOnly struct{ tx dal.ReadTransaction }

var _ c.ReadTx = readOnly{}

func (r readOnly) Options() dal.TransactionOptions { return r.tx.Options() }
func (r readOnly) Get(ctx context.Context, rec record.Record) error {
	return r.tx.Get(ctx, rec)
}
func (r readOnly) Exists(ctx context.Context, key *record.Key) (bool, error) {
	return r.tx.Exists(ctx, key)
}
func (r readOnly) GetMulti(ctx context.Context, recs []record.Record) error {
	return r.tx.GetMulti(ctx, recs)
}
func (r readOnly) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	return r.tx.ExecuteQueryToRecordsReader(ctx, q)
}
func (r readOnly) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, o ...recordset.Option) (dal.RecordsetReader, error) {
	return r.tx.ExecuteQueryToRecordsetReader(ctx, q, o...)
}

var decisionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// verdict is the outcome of checking authority and schedule at one instant:
// either a refusal reason or an admissible (decision, schedule).
type verdict struct {
	dec    c.EntryDecision
	sched  c.Schedule
	reason c.Reason
	// byAuthority: the product authority itself refused with a policy reason
	// (the person is not admissible: nothing is read beyond it).
	byAuthority bool
	// extension: now is in the informal extension of the schedule (from
	// EndsAt, before EndsAt + extension): only a reconnect may enter.
	extension bool
	turn      c.StageTurn // only set for a speaker with an accepted turn
}

// authorize runs the product authority and then the schedule through the
// read-only view of tx, and applies the room window. A non-member never
// causes a schedule read.
//
// horizon is the minimum validity a fresh allowing decision must have:
// c.MinDecisionHorizon at tx1 and in State, a positive instant at tx2/tx3
// (where the token cap and MinTokenRemaining apply instead). It is checked
// after the schedule, because the short horizon (shortHorizon) needs the
// scheduled end; every other part of the decision is checked first.
// Entry (tx1) also applies tooLate.
func (s *Service) authorize(ctx context.Context, tx dal.ReadTransaction, b ProductBinding, userID string, loc Location, now time.Time, horizon time.Duration) (verdict, error) {
	ro := readOnly{tx: tx}
	q := c.EntryQuery{UserID: userID, Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID, Role: c.RoleParticipant, At: now}
	dec, err := b.Authority.AuthorizeEntry(ctx, ro, q)
	if err != nil {
		return verdict{}, fmt.Errorf("%w: %w", errAuthority, err)
	}
	subject := c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}
	if r := checkDecision(dec, b.Kinds, loc, now, 0); r != "" {
		v := verdict{dec: dec, reason: r, byAuthority: !dec.Allowed && r.Class() == c.ClassPolicy}
		if r == c.ReasonOpensLater { // a member before the window: the opening instant is shown
			if sched, err := b.Schedule.Schedule(ctx, ro, subject); err == nil && validSchedule(sched, loc, b.Room) {
				v.sched = sched
			}
		}
		return v, nil
	}
	sched, err := b.Schedule.Schedule(ctx, ro, subject)
	if err != nil {
		return verdict{}, fmt.Errorf("%w: %w", errSchedule, err)
	}
	if validSchedule(sched, loc, b.Room) && !sched.Cancelled {
		if sched, err = liveSchedule(ctx, tx, loc, sched, now); err != nil {
			return verdict{}, err
		}
	}
	v := verdict{dec: dec, sched: sched}
	switch {
	case !validSchedule(sched, loc, b.Room):
		v.reason = c.ReasonScheduleUnavailable
	case sched.Cancelled:
		v.reason = c.ReasonCancelled
	case now.Before(sched.OpensAt):
		v.reason = c.ReasonOpensLater
	case !now.Before(closesAt(sched)):
		v.reason = c.ReasonEnded
	case !now.Before(sched.EndsAt):
		// the informal extension: reconnects only (joinEpoch, F11)
		v.extension = true
	}
	if v.reason == "" && dec.Kind == c.KindSpeaker {
		v.turn, v.reason, err = speakerGate(ctx, tx, loc, userID, now)
		if err != nil {
			return verdict{}, err
		}
		if v.reason == "" {
			v.dec.ValidUntil = earlier(v.dec.ValidUntil, v.turn.EndsAt)
		}
	}
	// A decision explicitly ending with the verified speaker turn has a
	// known cutoff. For every other expiry, validate the product's original
	// decision, before the room's token cap shortened its lifetime.
	if v.reason == "" && !dec.ValidUntil.Equal(v.turn.EndsAt) {
		v.reason = shortHorizon(dec, sched, now, horizon, v.extension)
	}
	return v, nil
}

// shortHorizon applies the decision horizon to an admissible verdict, with
// the short-horizon contract of the last minute (2026-11-13): the decision
// must be valid for horizon, or through the edge when that comes first. The
// edge is the scheduled end (new entries stop there), during the informal
// extension the close. A product may therefore bound the original roster's
// permission at the scheduled end and still admit it in the final minute.
func shortHorizon(d c.EntryDecision, sched c.Schedule, now time.Time, horizon time.Duration, extension bool) c.Reason {
	if d.ValidUntil.Sub(now) < min(horizon, edgeOf(sched, extension).Sub(now)) {
		return c.ReasonAuthorityUnavailable // shorter than the horizon and ends before the edge: malformed
	}
	return ""
}

// edgeOf is where new entries stop: the scheduled end, during the informal
// extension (reconnects only) the close.
func edgeOf(sched c.Schedule, extension bool) time.Time {
	if extension {
		return closesAt(sched)
	}
	return sched.EndsAt
}

// tooLate is entry's final-seconds rule (tx1): when a decision valid through
// the edge leaves the token less than MinTokenRemaining, no token could give
// the client the time it needs to join, so the entry is refused ended
// (policy, as the close's final seconds always were at tx2), never a service
// failure, and nothing is allocated. State does not apply it: as before, it
// keeps showing the room open to the people in it.
func tooLate(v verdict, now time.Time) c.Reason {
	if !v.turn.EndsAt.IsZero() && wholeSecond(v.turn.EndsAt).Sub(now) < MinTokenRemaining {
		return c.ReasonTurnRequired
	}
	if !v.dec.ValidUntil.Before(edgeOf(v.sched, v.extension)) &&
		wholeSecond(earlier(v.dec.ValidUntil, closesAt(v.sched))).Sub(now) < MinTokenRemaining {
		return c.ReasonEnded
	}
	return ""
}

// liveSchedule is the schedule entry and State judge by: the product's,
// except while the room's current epoch is live (open, before its ClosesAt)
// under another occurrence revision. A move never re-times or closes a live
// call (review M4, pending owner confirmation): until that epoch closes, its
// own revision and times apply; the new revision applies after the close.
func liveSchedule(ctx context.Context, tx dal.ReadTransaction, loc Location, sched c.Schedule, now time.Time) (c.Schedule, error) {
	room := &RoomRecord{}
	roomRec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{roomRec}); err != nil {
		return sched, err
	}
	if !roomRec.Exists() || room.CurrentEpoch < 1 {
		return sched, nil
	}
	g := &GateRecord{}
	gateRec := record.NewRecordWithData(EpochKey(loc, room.CurrentEpoch), g)
	if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
		return sched, err
	}
	if !gateRec.Exists() || !g.liveAt(now) || g.OccurrenceRevision == sched.OccurrenceRevision {
		return sched, nil
	}
	live := sched
	live.OccurrenceRevision, live.OpensAt, live.StartsAt, live.EndsAt = g.OccurrenceRevision, g.OpensAt, g.StartsAt, g.EndsAt
	live.ExtensionMinutes = int(g.ClosesAt.Sub(g.EndsAt) / time.Minute)
	live.MaxConnections = g.MaxConnections
	return live, nil
}

// checkDecision returns "" for an admissible decision, else the refusal
// reason. A malformed decision is authority_unavailable (it grants nothing).
func checkDecision(d c.EntryDecision, kinds c.KindSet, loc Location, now time.Time, horizon time.Duration) c.Reason {
	if !d.Allowed {
		if d.Reason.FromProduct() {
			return d.Reason
		}
		return c.ReasonAuthorityUnavailable
	}
	if d.Reason != "" || !decisionIDPattern.MatchString(d.DecisionID) || d.ValidUntil.Sub(now) < max(horizon, time.Nanosecond) ||
		!idPattern.MatchString(d.ContactID) || !kinds.Admits(d.Kind) ||
		d.MaxDevices < 1 || d.MaxDevices > p.MaxDeviceSlot || kinds.Admits(c.KindViewer) && d.MaxDevices != 1 {
		// a binding that admits viewers allows one device per person, so a
		// kind switch only ever replaces slot 1 (GateRecord.kindSwitch)
		return c.ReasonAuthorityUnavailable
	}
	if d.SpaceID != loc.SpaceID {
		return c.ReasonNotFound // a decision about another space never opens this room
	}
	return ""
}

// validSchedule also bounds the per-room cap by the binding's room kind.
func validSchedule(s c.Schedule, loc Location, room RoomKind) bool {
	return s.MaxConnections >= 0 && s.MaxConnections <= room.MaxConnections() && s.MeetingID == loc.MeetingID && s.OccurrenceRevision != "" && len(s.OccurrenceRevision) <= 128 &&
		!s.OpensAt.IsZero() && !s.StartsAt.Before(s.OpensAt) && s.EndsAt.After(s.StartsAt) &&
		s.EndsAt.Sub(s.OpensAt) <= maxScheduleSpan && s.ExtensionMinutes >= 0 && s.ExtensionMinutes <= maxExtensionMinutes &&
		(s.Kind == c.SessionGroup || s.Kind == c.SessionOneToOne) && validRoster(s.RosterContactIDs)
}

func validRoster(ids []string) bool {
	if len(ids) > maxRosterSize {
		return false
	}
	for _, id := range ids {
		if !idPattern.MatchString(id) {
			return false
		}
	}
	return true
}

// closesAt is the provider room expiry: scheduled end plus the extension,
// truncated to whole seconds (never later than the schedule allows).
func closesAt(s c.Schedule) time.Time {
	return time.Unix(s.EndsAt.Add(time.Duration(s.ExtensionMinutes)*time.Minute).Unix(), 0).UTC()
}

func wholeSecond(t time.Time) time.Time { return time.Unix(t.Unix(), 0).UTC() }

// earliest returns the earliest non-zero instant of ts, and its index.
func earliest(ts ...time.Time) (time.Time, int) {
	at, idx := time.Time{}, -1
	for i, t := range ts {
		if !t.IsZero() && (idx < 0 || t.Before(at)) {
			at, idx = t, i
		}
	}
	return at, idx
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
