package roomagenda4meetingus

import (
	"context"
	"sync"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// cache is a per-process, single-flight, TTL-bounded cache of room snapshots.
// The load runs on a context detached from the leader's request, so a
// cancelled leader never fails its waiters. A failed load is not cached. An
// adjustment that commits invalidates the room: later readers load afresh
// (an in-flight load that started before the commit serves only the readers
// already waiting on it and is not cached).
type cache struct {
	mu      sync.Mutex
	entries map[room4meetingus.Location]*entry
}

type entry struct {
	snap *snapshot
	err  error
	done chan struct{}
}

func newCache() *cache { return &cache{entries: map[room4meetingus.Location]*entry{}} }

func settled(en *entry) bool {
	select {
	case <-en.done:
		return true
	default:
		return false
	}
}

func (k *cache) get(ctx context.Context, loc room4meetingus.Location, now func() time.Time, ttl, bound time.Duration,
	load func(ctx context.Context) (*snapshot, error)) (*snapshot, error) {
	k.mu.Lock()
	en := k.entries[loc]
	if en != nil && settled(en) && now().Sub(en.snap.at) >= ttl {
		en = nil
	}
	if en != nil {
		k.mu.Unlock()
		select {
		case <-en.done:
			return en.snap, en.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	for l, old := range k.entries { // evict settled, stale entries
		if settled(old) && now().Sub(old.snap.at) >= ttl {
			delete(k.entries, l)
		}
	}
	en = &entry{done: make(chan struct{})}
	k.entries[loc] = en
	k.mu.Unlock()
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bound)
	defer cancel()
	finished := false
	defer func() {
		if !finished { // the load panicked: release the waiters, cache nothing, re-panic
			k.settle(loc, en, nil, errLoadPanicked)
		}
	}()
	snap, err := load(lctx)
	finished = true
	k.settle(loc, en, snap, err)
	return snap, err
}

func (k *cache) settle(loc room4meetingus.Location, en *entry, snap *snapshot, err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	en.snap, en.err = snap, err
	if err != nil && k.entries[loc] == en {
		delete(k.entries, loc)
	}
	close(en.done)
}

func (k *cache) invalidate(loc room4meetingus.Location) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.entries, loc)
}
