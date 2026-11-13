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
