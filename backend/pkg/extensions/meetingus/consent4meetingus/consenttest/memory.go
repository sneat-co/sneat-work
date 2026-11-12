// Package consenttest holds an in-memory consent4meetingus.Store for tests
// only. It must not be wired into production code.
package consenttest

import (
	"context"
	"slices"
	"sync"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// Memory is a goroutine-safe in-memory Store.
type Memory struct {
	mu      sync.Mutex
	streams map[consent4meetingus.StreamKey][]consent4meetingus.Event
}

var _ consent4meetingus.Store = (*Memory)(nil)

// NewMemory returns an empty store.
func NewMemory() *Memory {
	return &Memory{streams: map[consent4meetingus.StreamKey][]consent4meetingus.Event{}}
}

// Load implements Store; it returns a copy.
func (m *Memory) Load(ctx context.Context, key consent4meetingus.StreamKey) ([]consent4meetingus.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.streams[key]), nil
}

// Append implements Store.
func (m *Memory) Append(ctx context.Context, key consent4meetingus.StreamKey, expectedSeq int, events []consent4meetingus.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(events) == 0 || expectedSeq < 0 {
		return consent4meetingus.ErrInvalidAppend
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.streams[key]
	if len(cur) != expectedSeq {
		return consent4meetingus.ErrSequenceConflict
	}
	for i, e := range events {
		if e.Seq != expectedSeq+1+i {
			return consent4meetingus.ErrSequenceGap
		}
	}
	m.streams[key] = append(cur, events...)
	return nil
}
