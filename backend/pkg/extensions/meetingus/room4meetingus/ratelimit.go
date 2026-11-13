package room4meetingus

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Op names a rate-limited room operation.
type Op string

const (
	OpEnter  Op = "enter"
	OpStatus Op = "status"
	OpState  Op = "state"
)

// RateLimiter is the room's request-rate port. Allow consumes one request of
// op by userID for the room and reports false, with how long to wait, when
// either the user's or the room's limit is exhausted. It is called before
// anything is read or written. The default is an in-memory token bucket per
// process (NewMemoryRateLimiter); a host running several instances can inject
// a shared one.
type RateLimiter interface {
	Allow(ctx context.Context, op Op, userID string, room Location) (bool, time.Duration)
}

// RateLimit is a token bucket: up to PerUser (PerRoom) requests per Window,
// refilled continuously.
type RateLimit struct {
	PerUser, PerRoom int
	Window           time.Duration
}

// DefaultRateLimits: per user enter 10/min, status 60/min, state 30/min; per
// room enter 120/min, status 600/min, state 300/min (room values are this
// task's choice, for confirmation).
var DefaultRateLimits = map[Op]RateLimit{
	OpEnter:  {PerUser: 10, PerRoom: 120, Window: time.Minute},
	OpStatus: {PerUser: 60, PerRoom: 600, Window: time.Minute},
	OpState:  {PerUser: 30, PerRoom: 300, Window: time.Minute},
}

const maxIdleBuckets = 4096 // above this many buckets, full (idle) ones are evicted

type bucket struct {
	tokens float64
	at     time.Time
}

type memoryLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	limits  map[Op]RateLimit
	buckets map[string]*bucket
}

// NewMemoryRateLimiter is the default RateLimiter. An op without a limit is
// refused (fail closed).
func NewMemoryRateLimiter(now func() time.Time, limits map[Op]RateLimit) RateLimiter {
	return &memoryLimiter{now: now, limits: limits, buckets: map[string]*bucket{}}
}

// level refills b at now and returns it.
func (l *memoryLimiter) level(key string, capacity int, window time.Duration, now time.Time) *bucket {
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: float64(capacity), at: now}
		l.buckets[key] = b
	}
	if el := now.Sub(b.at); el > 0 {
		b.tokens = min(float64(capacity), b.tokens+float64(capacity)*float64(el)/float64(window))
		b.at = now
	}
	return b
}

func (l *memoryLimiter) Allow(_ context.Context, op Op, userID string, room Location) (bool, time.Duration) {
	lim, ok := l.limits[op]
	if !ok || lim.PerUser < 1 || lim.PerRoom < 1 || lim.Window <= 0 {
		return false, time.Minute
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.buckets) > maxIdleBuckets {
		l.evict(now)
	}
	u := l.level(string(op)+"|u|"+userID, lim.PerUser, lim.Window, now)
	r := l.level(string(op)+"|r|"+string(room.Product)+"|"+string(room.SpaceID)+"|"+room.MeetingID, lim.PerRoom, lim.Window, now)
	var wait time.Duration
	for _, x := range []struct {
		b *bucket
		n int
	}{{u, lim.PerUser}, {r, lim.PerRoom}} {
		if x.b.tokens < 1 {
			wait = max(wait, time.Duration((1-x.b.tokens)*float64(lim.Window)/float64(x.n)))
		}
	}
	if wait > 0 {
		return false, wait
	}
	u.tokens--
	r.tokens--
	return true, 0
}

// evict drops buckets that a full refill window has passed for (they are full).
func (l *memoryLimiter) evict(now time.Time) {
	for k, b := range l.buckets {
		op, _, _ := strings.Cut(k, "|")
		lim := l.limits[Op(op)]
		if now.Sub(b.at) >= lim.Window {
			delete(l.buckets, k)
		}
	}
}

// readbackLimiter keeps retirement presence readbacks single-flight and at
// least an interval apart per key (a room, or a person in a room). It is
// per process; the provider account limit is shared, so this bounds what one
// instance can spend.
type readbackLimiter struct {
	mu       sync.Mutex
	last     map[string]time.Time
	inflight map[string]bool
}

func newReadbackLimiter() *readbackLimiter {
	return &readbackLimiter{last: map[string]time.Time{}, inflight: map[string]bool{}}
}

func (l *readbackLimiter) readyLocked(keys []string, now time.Time, interval time.Duration) bool {
	for _, k := range keys {
		if t, ok := l.last[k]; l.inflight[k] || (ok && now.Sub(t) < interval) {
			return false
		}
	}
	return true
}

// ready reports, without taking it, whether a readback for keys may run now.
func (l *readbackLimiter) ready(now time.Time, interval time.Duration, keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readyLocked(keys, now, interval)
}

// acquire takes the readback slot of keys, or reports false. release must be
// called when the readback finished.
func (l *readbackLimiter) acquire(now time.Time, interval time.Duration, keys ...string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.readyLocked(keys, now, interval) {
		return nil, false
	}
	if len(l.last) > maxIdleBuckets {
		for k, t := range l.last {
			if !l.inflight[k] && now.Sub(t) >= interval {
				delete(l.last, k)
			}
		}
	}
	for _, k := range keys {
		l.last[k], l.inflight[k] = now, true
	}
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, k := range keys {
			delete(l.inflight, k)
		}
	}, true
}

func roomReadbackKey(loc Location, epoch int) string {
	return digest("readback", string(loc.Product), string(loc.SpaceID), loc.MeetingID, strconv.Itoa(epoch))
}

func personReadbackKey(loc Location, epoch int, userID string) string {
	return digest("readback", string(loc.Product), string(loc.SpaceID), loc.MeetingID, strconv.Itoa(epoch), userID)
}
