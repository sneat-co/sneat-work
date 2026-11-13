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
	// OpAgenda / OpAgendaAdjust: the agenda read and write (F16b,
	// roomagenda4meetingus), per user only.
	OpAgenda       Op = "agenda"
	OpAgendaAdjust Op = "agenda_adjust"
	// OpConsent / OpConsentRequest / OpConsentAnswer: the consent read, a
	// recording request and an answer (F24, roomconsent4meetingus), per
	// user only. A refusal or withdrawal that reduces a consent in force is
	// never rate-limited.
	OpConsent        Op = "consent"
	OpConsentRequest Op = "consent_request"
	OpConsentAnswer  Op = "consent_answer"
	// OpConsentMembers: the per-member consent status read (follow-up A6),
	// per user only.
	OpConsentMembers Op = "consent_members"
)

// RateLimiter is the room's request-rate port, in two scopes.
//
// AllowUser is consulted for every request, before anything is read or
// written, and consumes one request of op by userID.
//
// AllowRoom is consulted only for a requester the authority has ALLOWED, just
// before provider-facing work (an entry's allocation, a State presence
// readback). It protects the provider, not the door: a non-member never
// reaches it, so no number of signed-in non-members can use up what the
// room's members share. Inside a transaction it may be consulted once per
// transaction attempt.
//
// Each reports false, with how long to wait, when its limit is exhausted.
// The default is an in-memory token bucket per process
// (NewMemoryRateLimiter); a host running more than one instance must inject a
// shared one, or every instance adds a full budget.
type RateLimiter interface {
	AllowUser(ctx context.Context, op Op, userID string) (bool, time.Duration)
	AllowRoom(ctx context.Context, op Op, room Location) (bool, time.Duration)
}

// RateLimit is a token bucket: up to PerUser (PerRoom) requests per Window,
// refilled continuously. PerRoom is used by enter and state only.
type RateLimit struct {
	PerUser, PerRoom int
	Window           time.Duration
}

// DefaultRateLimits: per user enter 10/min, status 60/min, state 30/min; per
// room, for allowed requesters only, enter 120/min and state 300/min (room
// values are this task's choice, for confirmation). F16b adds, per user,
// agenda 60/min (a client polls every 5 s: 12/min, with room for refetches)
// and agenda_adjust 30/min; F24, per user, consent 60/min, consent_request
// 6/min and consent_answer 30/min; follow-up A6, per user, consent_members
// 12/min. A host-injected RateLimiter that has no limit for
// these ops refuses them (fail closed).
var DefaultRateLimits = map[Op]RateLimit{
	OpEnter:        {PerUser: 10, PerRoom: 120, Window: time.Minute},
	OpStatus:       {PerUser: 60, Window: time.Minute},
	OpState:        {PerUser: 30, PerRoom: 300, Window: time.Minute},
	OpAgenda:       {PerUser: 60, Window: time.Minute},
	OpAgendaAdjust: {PerUser: 30, Window: time.Minute},
	// F24: consent 60/min (polled like the agenda), consent_request 6/min,
	// consent_answer 30/min.
	OpConsent:        {PerUser: 60, Window: time.Minute},
	OpConsentRequest: {PerUser: 6, Window: time.Minute},
	OpConsentAnswer:  {PerUser: 30, Window: time.Minute},
	// follow-up A6: consent_members 12/min (read on a tooltip or profile
	// open, never polled).
	OpConsentMembers: {PerUser: 12, Window: time.Minute},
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

// NewMemoryRateLimiter is the default RateLimiter. An op without a limit in
// the asked scope is refused (fail closed).
func NewMemoryRateLimiter(now func() time.Time, limits map[Op]RateLimit) RateLimiter {
	return &memoryLimiter{now: now, limits: limits, buckets: map[string]*bucket{}}
}

func (l *memoryLimiter) AllowUser(_ context.Context, op Op, userID string) (bool, time.Duration) {
	lim := l.limits[op]
	return l.take(op, "|u|"+userID, lim.PerUser, lim.Window)
}

func (l *memoryLimiter) AllowRoom(_ context.Context, op Op, room Location) (bool, time.Duration) {
	lim := l.limits[op]
	return l.take(op, "|r|"+string(room.Product)+"|"+string(room.SpaceID)+"|"+room.MeetingID, lim.PerRoom, lim.Window)
}

// take consumes one token of the bucket op+key, refilled at capacity per window.
func (l *memoryLimiter) take(op Op, key string, capacity int, window time.Duration) (bool, time.Duration) {
	if capacity < 1 || window <= 0 {
		return false, time.Minute
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.buckets) > maxIdleBuckets {
		l.evict(now)
	}
	k := string(op) + key
	b := l.buckets[k]
	if b == nil {
		b = &bucket{tokens: float64(capacity), at: now}
		l.buckets[k] = b
	}
	if el := now.Sub(b.at); el > 0 {
		b.tokens = min(float64(capacity), b.tokens+float64(capacity)*float64(el)/float64(window))
		b.at = now
	}
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) * float64(window) / float64(capacity))
	}
	b.tokens--
	return true, 0
}

// evict drops buckets that a full refill window has passed for (they are full).
func (l *memoryLimiter) evict(now time.Time) {
	for k, b := range l.buckets {
		op, _, _ := strings.Cut(k, "|")
		if now.Sub(b.at) >= l.limits[Op(op)].Window {
			delete(l.buckets, k)
		}
	}
}

// readbackLimiter keeps presence readbacks single-flight and at least an
// interval apart per room, and caches each room's last successful readback
// for that interval. It is per process; the provider account limit is
// shared, so this bounds what one instance can spend.
type readbackLimiter struct {
	mu       sync.Mutex
	last     map[string]time.Time
	inflight map[string]bool
	snaps    map[string]presenceSnapshot
}

func newReadbackLimiter() *readbackLimiter {
	return &readbackLimiter{last: map[string]time.Time{}, inflight: map[string]bool{}, snaps: map[string]presenceSnapshot{}}
}

// cached returns the room's last readback while it is younger than interval.
func (l *readbackLimiter) cached(key string, now time.Time, interval time.Duration) (presenceSnapshot, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sn, ok := l.snaps[key]
	return sn, ok && now.Sub(sn.At) < interval
}

// store caches a successful readback of the room.
func (l *readbackLimiter) store(key string, sn presenceSnapshot) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.snaps[key] = sn
}

// wait is how long until the room's next readback may be taken (one
// second while one is in flight).
func (l *readbackLimiter) wait(key string, now time.Time, interval time.Duration) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inflight[key] {
		return time.Second
	}
	return ceilSecond(l.last[key].Add(interval).Sub(now))
}

func (l *readbackLimiter) readyLocked(keys []string, now time.Time, interval time.Duration) bool {
	for _, k := range keys {
		if t, ok := l.last[k]; l.inflight[k] || (ok && now.Sub(t) < interval) {
			return false
		}
	}
	return true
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
