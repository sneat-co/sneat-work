// Package consenttest holds an in-memory consent4meetingus.Store for tests
// only. It must not be wired into production code. It simulates
// transactions faithfully: a transaction commits only if every stream head it
// read or appended to is unchanged.
package consenttest

import (
	"context"
	"slices"
	"sync"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// Memory is a goroutine-safe in-memory Store.
type Memory struct {
	mu      sync.Mutex
	streams map[c.StreamKey][]c.Event
}

var _ c.Store = (*Memory)(nil)

// NewMemory returns an empty store.
func NewMemory() *Memory {
	return &Memory{streams: map[c.StreamKey][]c.Event{}}
}

// Head returns the committed head of a stream outside any transaction
// (a test convenience).
func (m *Memory) Head(key c.StreamKey) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.streams[key])
}

// Events returns a copy of the committed events of a stream (a test
// convenience).
func (m *Memory) Events(key c.StreamKey) []c.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.streams[key])
}

type tx struct {
	m      *Memory
	reads  map[c.StreamKey]int // head observed at first touch
	writes map[c.StreamKey][]c.Event
}

// RunTx implements Store.
func (m *Memory) RunTx(ctx context.Context, fn func(ctx context.Context, rw c.ReadWriter) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := &tx{m: m, reads: map[c.StreamKey]int{}, writes: map[c.StreamKey][]c.Event{}}
	if err := fn(ctx, t); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, h := range t.reads {
		if len(m.streams[k]) != h {
			return c.ErrSequenceConflict
		}
	}
	for k, evs := range t.writes {
		m.streams[k] = append(m.streams[k], evs...)
	}
	return nil
}

// touch records the committed head at first touch and fails if it moved
// since (an early abort, like a transaction that read stale data).
func (t *tx) touch(key c.StreamKey) ([]c.Event, error) {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	cur := t.m.streams[key]
	if h, seen := t.reads[key]; seen {
		if h != len(cur) {
			return nil, c.ErrSequenceConflict
		}
	} else {
		t.reads[key] = len(cur)
	}
	return cur, nil
}

func (t *tx) Head(ctx context.Context, key c.StreamKey) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	cur, err := t.touch(key)
	if err != nil {
		return 0, err
	}
	return len(cur) + len(t.writes[key]), nil
}

func (t *tx) Load(ctx context.Context, key c.StreamKey) ([]c.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cur, err := t.touch(key)
	if err != nil {
		return nil, err
	}
	return append(slices.Clone(cur), t.writes[key]...), nil
}

func (t *tx) Append(ctx context.Context, key c.StreamKey, expectedSeq int, events []c.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(events) == 0 || expectedSeq < 0 {
		return c.ErrInvalidAppend
	}
	cur, err := t.touch(key)
	if err != nil {
		return err
	}
	if len(cur)+len(t.writes[key]) != expectedSeq {
		return c.ErrSequenceConflict
	}
	for i, e := range events {
		if e.Seq != expectedSeq+1+i {
			return c.ErrSequenceGap
		}
	}
	t.writes[key] = append(t.writes[key], events...)
	return nil
}
