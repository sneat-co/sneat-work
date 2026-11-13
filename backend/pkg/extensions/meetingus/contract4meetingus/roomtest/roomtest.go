// Package roomtest provides configurable fakes of the contract4meetingus
// ports for TESTS ONLY. A guard test fails if any non-test Go file in the
// backend module imports it.
//
// Each fake reads its configured Reads keys through the transaction it is
// given (exercising the "all reads through tx" obligation and joining the
// transaction's conflict set) and then answers from its current setting,
// which a test may change at any time.
package roomtest

import (
	"context"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func readThrough(ctx context.Context, tx c.ReadTx, keys []*record.Key) error {
	if len(keys) == 0 {
		return nil
	}
	recs := make([]record.Record, len(keys))
	for i, k := range keys {
		recs[i] = record.NewRecordWithData(k, &map[string]any{})
	}
	return tx.GetMulti(ctx, recs)
}

// Authority is a fake EntryAuthority.
type Authority struct {
	mu       sync.Mutex
	decision c.EntryDecision
	err      error
	decide   func(c.EntryQuery) (c.EntryDecision, error)
	reads    []*record.Key
	queries  []c.EntryQuery
}

// NewAuthority answers d to every query.
func NewAuthority(d c.EntryDecision) *Authority { return &Authority{decision: d} }

// Set replaces the fixed answer (and clears any Decide function).
func (a *Authority) Set(d c.EntryDecision, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.decision, a.err, a.decide = d, err, nil
}

// Decide answers through f, per query.
func (a *Authority) Decide(f func(c.EntryQuery) (c.EntryDecision, error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.decide = f
}

// ReadThrough makes every call read keys through the transaction first.
func (a *Authority) ReadThrough(keys ...*record.Key) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reads = keys
}

// Queries returns the queries received so far.
func (a *Authority) Queries() []c.EntryQuery {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]c.EntryQuery(nil), a.queries...)
}

// AuthorizeEntry implements contract4meetingus.EntryAuthority.
func (a *Authority) AuthorizeEntry(ctx context.Context, tx c.ReadTx, q c.EntryQuery) (c.EntryDecision, error) {
	a.mu.Lock()
	a.queries = append(a.queries, q)
	reads, d, err, f := a.reads, a.decision, a.err, a.decide
	a.mu.Unlock()
	if rerr := readThrough(ctx, tx, reads); rerr != nil {
		return c.EntryDecision{}, rerr
	}
	if f != nil {
		return f(q)
	}
	return d, err
}

// Schedule is a fake ScheduleSource.
type Schedule struct {
	mu    sync.Mutex
	s     c.Schedule
	err   error
	reads []*record.Key
	calls int
}

// NewSchedule answers s to every call.
func NewSchedule(s c.Schedule) *Schedule { return &Schedule{s: s} }

// Set replaces the answer.
func (f *Schedule) Set(s c.Schedule, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.s, f.err = s, err
}

// Get returns the current answer.
func (f *Schedule) Get() c.Schedule {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.s
}

// Move reschedules the occurrence by d (every instant shifts) under a new
// occurrence revision, as a product's move does.
func (f *Schedule) Move(revision string, d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.s.OccurrenceRevision = revision
	f.s.OpensAt, f.s.StartsAt, f.s.EndsAt = f.s.OpensAt.Add(d), f.s.StartsAt.Add(d), f.s.EndsAt.Add(d)
}

// Cancel marks the occurrence cancelled.
func (f *Schedule) Cancel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.s.Cancelled = true
}

// ReadThrough makes every call read keys through the transaction first.
func (f *Schedule) ReadThrough(keys ...*record.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = keys
}

// Calls is the number of calls so far.
func (f *Schedule) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// Schedule implements contract4meetingus.ScheduleSource.
func (f *Schedule) Schedule(ctx context.Context, tx c.ReadTx, _ c.Subject) (c.Schedule, error) {
	f.mu.Lock()
	f.calls++
	reads, s, err := f.reads, f.s, f.err
	f.mu.Unlock()
	if rerr := readThrough(ctx, tx, reads); rerr != nil {
		return c.Schedule{}, rerr
	}
	return s, err
}

// AgendaPlan is a fake AgendaPlanSource.
type AgendaPlan struct {
	mu    sync.Mutex
	p     c.AgendaPlan
	err   error
	reads []*record.Key
	calls int
}

// NewAgendaPlan answers p to every call.
func NewAgendaPlan(p c.AgendaPlan) *AgendaPlan { return &AgendaPlan{p: p} }

// Set replaces the answer.
func (f *AgendaPlan) Set(p c.AgendaPlan, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.p, f.err = p, err
}

// Get returns the current answer.
func (f *AgendaPlan) Get() c.AgendaPlan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.p
}

// ReadThrough makes every call read keys through the transaction first.
func (f *AgendaPlan) ReadThrough(keys ...*record.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = keys
}

// Calls is the number of calls so far.
func (f *AgendaPlan) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// AgendaPlan implements contract4meetingus.AgendaPlanSource.
func (f *AgendaPlan) AgendaPlan(ctx context.Context, tx c.ReadTx, _ c.Subject) (c.AgendaPlan, error) {
	f.mu.Lock()
	f.calls++
	reads, p, err := f.reads, f.p, f.err
	f.mu.Unlock()
	if rerr := readThrough(ctx, tx, reads); rerr != nil {
		return c.AgendaPlan{}, rerr
	}
	return p, err
}

// Disclosure is a fake DisclosureSource.
type Disclosure struct {
	mu    sync.Mutex
	d     c.ConsentDisclosure
	err   error
	reads []*record.Key
	calls int
	last  c.DisclosureSubject
}

// NewDisclosure answers d to every call.
func NewDisclosure(d c.ConsentDisclosure) *Disclosure { return &Disclosure{d: d} }

// Set replaces the answer.
func (f *Disclosure) Set(d c.ConsentDisclosure, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.d, f.err = d, err
}

// Get returns the current answer.
func (f *Disclosure) Get() c.ConsentDisclosure {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.d
}

// ReadThrough makes every call read keys through the transaction first.
func (f *Disclosure) ReadThrough(keys ...*record.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = keys
}

// Calls is the number of calls so far; Last the last subject asked about.
func (f *Disclosure) Calls() (int, c.DisclosureSubject) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.last
}

// CurrentDisclosure implements contract4meetingus.DisclosureSource.
func (f *Disclosure) CurrentDisclosure(ctx context.Context, tx c.ReadTx, s c.DisclosureSubject) (c.ConsentDisclosure, error) {
	f.mu.Lock()
	f.calls++
	f.last = s
	reads, d, err := f.reads, f.d, f.err
	f.mu.Unlock()
	if rerr := readThrough(ctx, tx, reads); rerr != nil {
		return c.ConsentDisclosure{}, rerr
	}
	return d, err
}

// Recording is a fake RecordingPolicy. By default it applies
// PeerOrMentorRights with mentorLed false.
type Recording struct {
	mu      sync.Mutex
	decide  func(c.RecordingQuery) (c.RecordingRights, error)
	reads   []*record.Key
	queries []c.RecordingQuery
}

// NewRecording applies the founder's rule (PeerOrMentorRights).
func NewRecording(mentorLed bool) *Recording {
	return &Recording{decide: func(q c.RecordingQuery) (c.RecordingRights, error) {
		return c.PeerOrMentorRights(q, mentorLed), nil
	}}
}

// Decide answers through f, per query.
func (f *Recording) Decide(fn func(c.RecordingQuery) (c.RecordingRights, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decide = fn
}

// ReadThrough makes every call read keys through the transaction first.
func (f *Recording) ReadThrough(keys ...*record.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = keys
}

// Queries returns the queries received so far.
func (f *Recording) Queries() []c.RecordingQuery {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]c.RecordingQuery(nil), f.queries...)
}

// RecordingRights implements contract4meetingus.RecordingPolicy.
func (f *Recording) RecordingRights(ctx context.Context, tx c.ReadTx, q c.RecordingQuery) (c.RecordingRights, error) {
	f.mu.Lock()
	f.queries = append(f.queries, q)
	reads, decide := f.reads, f.decide
	f.mu.Unlock()
	if rerr := readThrough(ctx, tx, reads); rerr != nil {
		return c.RecordingRights{}, rerr
	}
	return decide(q)
}

// Roster is a fake SessionRosterSource.
type Roster struct {
	mu      sync.Mutex
	members []c.SessionMember
	err     error
	calls   int
}

// NewRoster answers members to every call.
func NewRoster(members ...c.SessionMember) *Roster { return &Roster{members: members} }

// Set replaces the answer.
func (f *Roster) Set(members []c.SessionMember, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members, f.err = members, err
}

// Calls is the number of calls so far.
func (f *Roster) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// SessionRoster implements contract4meetingus.SessionRosterSource.
func (f *Roster) SessionRoster(context.Context, c.ReadTx, c.Subject) ([]c.SessionMember, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return append([]c.SessionMember(nil), f.members...), f.err
}

// Lifecycle is a fake RoomLifecycle, for a product's tests of its
// membership and schedule mutations: it records every call and answers the
// configured error. The InTx forms read the ReadThrough keys through the
// caller's transaction first (as the real room reads before the caller's
// writes), so a recorder harness catches a call placed after a write.
type Lifecycle struct {
	mu          sync.Mutex
	err         error
	reads       []*record.Key
	changes     []c.Subject
	revocations []c.Revocation
	inTx        int
}

// NewLifecycle answers nil to every call.
func NewLifecycle() *Lifecycle { return &Lifecycle{} }

// Fail makes every later call answer err (nil: succeed again).
func (f *Lifecycle) Fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// ReadThrough makes every InTx call read keys through the transaction first.
func (f *Lifecycle) ReadThrough(keys ...*record.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = keys
}

// ScheduleChanges returns the subjects of the schedule changes so far.
func (f *Lifecycle) ScheduleChanges() []c.Subject {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]c.Subject(nil), f.changes...)
}

// Revocations returns the revocations so far.
func (f *Lifecycle) Revocations() []c.Revocation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]c.Revocation(nil), f.revocations...)
}

// InTxCalls is the number of calls made through a caller's transaction.
func (f *Lifecycle) InTxCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inTx
}

func (f *Lifecycle) record(ctx context.Context, tx c.ReadTx, s *c.Subject, r *c.Revocation) error {
	f.mu.Lock()
	reads, err := f.reads, f.err
	f.mu.Unlock()
	if tx != nil {
		if rerr := readThrough(ctx, tx, reads); rerr != nil {
			return rerr
		}
	}
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if tx != nil {
		f.inTx++
	}
	if s != nil {
		f.changes = append(f.changes, *s)
	} else {
		f.revocations = append(f.revocations, *r)
	}
	return nil
}

// ScheduleChangedInTx implements contract4meetingus.RoomLifecycle.
func (f *Lifecycle) ScheduleChangedInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.ScheduleChange) error {
	return f.record(ctx, tx, &ch.Subject, nil)
}

// ScheduleChanged implements contract4meetingus.RoomLifecycle.
func (f *Lifecycle) ScheduleChanged(ctx context.Context, s c.Subject) error {
	return f.record(ctx, nil, &s, nil)
}

// RevokeInTx implements contract4meetingus.RoomLifecycle.
func (f *Lifecycle) RevokeInTx(ctx context.Context, tx dal.ReadwriteTransaction, r c.Revocation) error {
	return f.record(ctx, tx, nil, &r)
}

// Revoke implements contract4meetingus.RoomLifecycle.
func (f *Lifecycle) Revoke(ctx context.Context, r c.Revocation) error {
	return f.record(ctx, nil, nil, &r)
}
