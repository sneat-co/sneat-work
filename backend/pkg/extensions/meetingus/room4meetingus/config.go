package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Defaults and bounds.
const (
	DefaultTokenLifetime     = p.DefaultTokenLifetime
	MinTokenRemaining        = 30 * time.Second // tx3 reveals only a token with at least this much life left
	DefaultAdmissionTTL      = 60 * time.Second
	DefaultPresenceTTL       = 15 * time.Second
	DefaultPresenceFreshness = 15 * time.Second // F: presence readback freshness bound (G-ADM/G-REC)
	DefaultClaimTTL          = 30 * time.Second
	DefaultPollInterval      = 250 * time.Millisecond
	// DefaultReadbackInterval is the minimum time between two provider
	// presence readbacks of one room; a readback is cached for this long and
	// every member of the room is evaluated against it.
	DefaultReadbackInterval = 5 * time.Second
	// DefaultConfirmInterval: retirement on readbacks alone needs two
	// readbacks at least this far apart that both leave the slot out
	// (ruling R2-M1).
	DefaultConfirmInterval = 20 * time.Second
	// PresenceDepartureLag is how long the provider's presence may still list
	// a connection after it ended. Measured against real Daily on
	// 2026-11-13: a departure (exit, tab closed, offline) stayed listed for
	// 28.8-33.6 s, while a join showed within 0.4-0.8 s. Presence is
	// therefore conservative: a connection it leaves out is gone, but one it
	// shows may have ended up to this long ago. No rule may read "shown" as
	// "still connected" within this lag (ban confirmation, device slots).
	// 45 s leaves a 11.4 s margin over the worst measured case (review 2
	// minor 2; the fake defaults to 34 s, just over it).
	PresenceDepartureLag = 45 * time.Second
	// ChallengeTTL is how long a device challenge (GateRecord.Challenges)
	// stays open: a retry within it is judged against it.
	ChallengeTTL = 2 * PresenceDepartureLag
	// MaxGateEntries caps participants + open admissions + live credentials +
	// connections of one epoch gate. At the largest field sizes an entry is
	// under 700 B, so the gate stays far below the 1 MiB document limit; at the
	// cap an entry that would add one is refused as room_busy.
	MaxGateEntries = 800
	// DefaultSettleTimeout bounds a final settle transaction (WithSettleTimeout).
	DefaultSettleTimeout = 10 * time.Second
	// DefaultSweepInterval is the longest an open epoch goes without a
	// lifecycle sweep (WithSweepInterval).
	DefaultSweepInterval = time.Minute
	// MaxEpochs bounds the epochs of one room (rollovers after a move or a
	// failed provider room); beyond it an entry is provider_unavailable.
	MaxEpochs = 8
	// TickBatch is the most epochs one Tick sweeps.
	TickBatch = 50
	// maxCloseRetires bounds the credentials one closing transaction
	// retires (each is a credentialLog write; Firestore allows 500).
	maxCloseRetires = 400
	// TickBudget bounds one Tick's wall time (the room clock): no sweep
	// starts after it; More reports what is left.
	TickBudget = 20 * time.Second
	// MaxSweepAttempts is how many consecutive failed sweeps a queue row
	// gets (re-dated with backoff each time) before it is parked.
	MaxSweepAttempts = 8
	// ParkedRetryAfter is how long a row parked after MaxSweepAttempts rests
	// before Tick restores it for one more sweep (review N1): a gate that
	// still fails is parked again at once, so a permanently broken one costs
	// about three transactions an hour, and one that recovered (storage back,
	// a configuration fixed) is swept, and closed if past its close, within
	// the hour without an operator. RequeueParked does it at once.
	ParkedRetryAfter = time.Hour
	// parkedRestoreBatch bounds the parked rows one Tick restores.
	parkedRestoreBatch = 10
	// tickRounds bounds the queries of one Tick (rows that failed are
	// re-dated out of the due window, so later rounds reach real rooms).
	tickRounds = 4
	// openAdmissionsSlack: one person may hold maxDevices+2 open admissions.
	openAdmissionsSlack = 2
	maxScheduleSpan     = 23 * time.Hour
	maxExtensionMinutes = 60
	maxRosterSize       = 256
)

var (
	// ErrInvalidConfig is returned by New for a missing or out-of-range option.
	ErrInvalidConfig = errors.New("room4meetingus: invalid configuration")
	// ErrInvalidRequest is a malformed request (HTTP 400).
	ErrInvalidRequest = errors.New("room4meetingus: invalid request")
	// ErrServiceUnavailable means the entry intent could not be persisted; the
	// IntentRecovery hook was called and nothing else was attempted.
	ErrServiceUnavailable = errors.New("room4meetingus: service unavailable")
	// ErrRateLimited is returned (as *RateLimitedError) before anything is
	// written when the RateLimiter refuses a request (HTTP 429).
	ErrRateLimited = errors.New("room4meetingus: rate limited")
)

// RateLimitedError carries how long the caller should wait.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string { return ErrRateLimited.Error() }

// Is makes errors.Is(err, ErrRateLimited) true.
func (e *RateLimitedError) Is(target error) bool { return target == ErrRateLimited }

// ProductBinding binds one product's ports. Meetings is the product's
// canonical meeting record factory; its ExtensionID must equal Product.
type ProductBinding struct {
	// RequireBroadcastConsent excludes every on-air participant without valid
	// affirmative broadcast consent. This trusted, nonstored product binding
	// cannot be overridden by a request. False preserves absent-consent behavior
	// for noncallers; present withdrawal/removal/malformed consent always excludes.
	RequireBroadcastConsent bool
	// TurnExpiry opts this product into atomic turn-deadline scheduling and
	// product-owned cleanup. Nil preserves the existing lifecycle behavior.
	TurnExpiry c.TurnExpiryPreparer
	Product    coretypes.ExtID
	Authority  c.EntryAuthority
	Schedule   c.ScheduleSource
	Meetings   facade4meetingus.RecordFactory
	// ExistingSubject returns the canonical, product-owned group for an isolated
	// conversation. Its record must already exist and is never created by the room.
	ExistingSubject func(Location) (*record.Key, error)
	// Agenda is the product's agenda plan (F16b). Optional: without it the
	// room serves no agenda for the product (roomagenda4meetingus).
	Agenda c.AgendaPlanSource
	// Disclosure is the product's recording-consent disclosure (F24).
	// Optional: without it the room serves no consent for the product
	// (roomconsent4meetingus) and nothing of it can ever be recorded.
	Disclosure c.DisclosureSource
	// Recording is who may ask for and control recording (F24). Optional:
	// without it nobody may (fail closed).
	Recording c.RecordingPolicy
	// ConsentMemberStatusVisible is the product's policy that members of a
	// session may see, behind a tooltip or on a member profile, who has
	// agreed to recording this call (room_consent_members, follow-up A6).
	// Default false: the endpoint answers not_found for the product. It
	// needs Disclosure and Roster.
	ConsentMemberStatusVisible bool
	// Roster is the session's expected members and mentor for that list
	// (required when ConsentMemberStatusVisible, unused otherwise).
	Roster c.SessionRosterSource
	// Kinds are the participant kinds the product's decisions may carry.
	// Optional: empty means c.GroupKinds (member and mentor), the behaviour
	// before show kinds existed. A show product sets c.ShowKinds, plus
	// c.KindViewer to admit view-only viewers (only a RoomShow binding may
	// list it). A decision of any other kind is malformed
	// (authority_unavailable).
	Kinds c.KindSet
	// Room is the provider room profile of the product's rooms. Optional:
	// empty is RoomGroup (12 connections, the behaviour before show rooms);
	// a show product sets RoomShow (30: 10 staff and stage, 20 viewers). A
	// product lowers one room's cap through c.Schedule.MaxConnections.
	Room RoomKind
	// InProcessOnly hides the product from the generic HTTP room endpoints
	// (room_enter, room_state, agenda, consent): they answer for it exactly
	// as for an unknown product, and only the product's own routes reach the
	// room, in process. For a product whose clients must never send or learn
	// Space and meeting ids (AskStage, show-length C11). Default false: the
	// endpoints serve the product, the behaviour before (CommittedMe).
	InProcessOnly bool
}

// UnservedProduct is the stand-in the HTTP endpoints pass for a product that
// is InProcessOnly. It can never be bound (config refuses it), so the room
// answers it as an unknown product.
const UnservedProduct coretypes.ExtID = "unservedproduct"

// ServesHTTP reports whether the generic HTTP endpoints may pass product to
// the room: false only for a bound InProcessOnly product. An unbound product
// is served, so the room gives its own unknown-product answer.
func (s *Service) ServesHTTP(product coretypes.ExtID) bool {
	b, ok := s.cf.products[product]
	return !ok || !b.InProcessOnly

}

// RoomKind selects a product's provider room profile.
type RoomKind string

const (
	// RoomGroup is the group room: p.GroupProfile, p.MaxGroupConnections.
	RoomGroup RoomKind = ""
	// RoomShow is the show room: p.ShowProfile, p.MaxShowConnections.
	RoomShow RoomKind = "show"
	// RoomPrivateConversation only admits in-process product decisions and has no recording or streaming surface.
	RoomPrivateConversation RoomKind = "private_conversation"
)

// Validate recognises the supported room kinds.
func (k RoomKind) Validate() error {
	if k != RoomGroup && k != RoomShow && k != RoomPrivateConversation {
		return ErrInvalidConfig
	}
	return nil
}

// Profile is the provider room profile of the kind, expiring at expiresAt.
func (k RoomKind) Profile(expiresAt time.Time) p.RoomProfile {
	if k == RoomShow {
		return p.ShowProfile(expiresAt)
	}
	return p.GroupProfile(expiresAt)
}

// MaxConnections is the kind's connection cap.
func (k RoomKind) MaxConnections() int { return k.Profile(time.Time{}).MaxConnections }

// roomProfile is the provider room profile of the epoch, expiring at
// expiresAt: the room kind's, lowered to the epoch's pinned per-room cap
// (GateRecord.MaxConnections, from c.Schedule.MaxConnections) when it has
// one. Room creation and every readback compare against it.
func (g *GateRecord) roomProfile(k RoomKind, expiresAt time.Time) p.RoomProfile {
	return k.Profile(expiresAt).WithMaxConnections(g.MaxConnections)
}

// IntentFailure describes an entry whose intent could not be written.
type IntentFailure struct {
	Product   coretypes.ExtID
	SpaceID   coretypes.SpaceID
	MeetingID string
	AttemptID string
	// At is the press: the room's clock when Enter began, before the intent
	// write (not when that write failed, up to the work timeout later).
	// SettleIntentFailure judges the press at this instant.
	At time.Time
	// RequesterVerified is false whenever the authority has not confirmed the
	// requester. The intent write is the first step of an entry, so this core
	// always reports false; recovery for an unverified requester must never
	// force session review (it may only record after asking the authority).
	RequesterVerified bool
	// UserID is the authenticated requester (the user part of AttemptID) and
	// Role the requested role (always participant: no other role reaches the
	// intent). Additive (2026-11-13): SettleIntentFailure needs both.
	UserID string
	Role   c.Role
}

// IntentRecovery is called when the entry intent cannot be written (a
// storage failure: client cancellation cannot fail it, the write runs
// detached). The binding enqueues a delayed host task (the IntentFailure is
// its whole payload) that, once storage recovers, calls
// Service.SettleIntentFailureOutcome until it returns a nil error. Its explicit
// InvalidRequest outcome is terminal; every nonnil error retries, including
// infrastructure errors wrapping ErrInvalidRequest. The legacy sentinel alone
// is not terminal evidence.
// That operation asks the product authority and records the outcome; the
// binding itself never records anything and never treats the requester as
// verified (plan R4.1 ruling 2: an unverified requester never forces review).
// RecoverIntent must only enqueue: it runs on the failing request, while
// storage is down, so it must never call SettleIntentFailure synchronously.
// The IntentFailure is not signed: the task handler must not be reachable by
// clients, and its payload must come only from this hook.
type IntentRecovery interface {
	RecoverIntent(ctx context.Context, f IntentFailure) error
}

type config struct {
	now          func() time.Time
	account      string
	mode         p.Mode
	transport    p.Transport
	aliasKey     p.Secret
	products     map[coretypes.ExtID]ProductBinding
	recovery     IntentRecovery
	lifetime     time.Duration
	admissionTTL time.Duration
	presenceTTL  time.Duration
	freshness    time.Duration
	claimTTL     time.Duration
	poll         time.Duration
	sleep        func(context.Context, time.Duration) error
	work         time.Duration // bound of the work detached from the request, from the intent on
	settle       time.Duration // bound of a final settle transaction, on a fresh context
	readback     time.Duration
	confirm      time.Duration
	limiter      RateLimiter
	sweep        time.Duration // the longest an open epoch goes without a lifecycle sweep (Tick)
	feed         *ProviderFeed
	invalidate   func(context.Context, c.Subject)
	bad          bool
}

// ProviderFeed is the provider-event (webhook) verification and parsing of
// the room's provider-event endpoint (feed4meetingus). Without it the room
// mounts no provider-event endpoint.
type ProviderFeed struct {
	Verifier p.WebhookVerifier
	Parser   p.EventParser
	// Retry schedules a later Process of a stored event (a delayed task in
	// the host). Optional: without it the feed logs an ERROR per retry it
	// could not schedule and relies on a sweeper over ListUnprocessed.
	Retry EventRetry
	// OnPresenceChanged is an optional, best-effort in-process hint after a
	// verified join or leave is newly committed. Subject and epoch identify
	// the recorded event. Callers must obtain current state separately.
	// The observer runs inline, may see a cancelled context, and must
	// return promptly and allow concurrent calls.
	OnPresenceChanged func(context.Context, c.Subject, int)
}

// EventRetry is the port through which the provider feed asks the host to
// run feed4meetingus.Feed.Process(eventID) again at or after notBefore.
//
// Contract (rulings R2-M3, R3-M1):
//   - Delivery is at least once: Process is idempotent, and a duplicate or
//     early run finds the retry already recorded and schedules nothing more.
//   - The pair (eventID, notBefore) is the task's identity: a binding must
//     schedule at most one task per RetryKey(eventID, notBefore) (a named
//     task, a scheduled-work key) and treat a repeat as success.
//   - An error from RetryEvent means nothing was scheduled: the feed logs it,
//     and the event stays reachable through ListUnprocessed. A binding must
//     retry a failed delayed task rather than drop it.
type EventRetry interface {
	RetryEvent(ctx context.Context, eventID string, notBefore time.Time) error
}

// RetryKey is the de-duplication key of one EventRetry call: the event id
// and the due time in Unix nanoseconds ([0-9a-f-] only, so it is a valid
// task name). Two calls with the same key ask for the same task.
func RetryKey(eventID string, notBefore time.Time) string {
	return eventID + "-" + strconv.FormatInt(notBefore.UnixNano(), 10)
}

// FeedSettings is what the provider-event endpoint is built from: the room's
// clock and mode plus the configured ProviderFeed.
type FeedSettings struct {
	Now  func() time.Time
	Mode p.Mode
	ProviderFeed
}

// WithProviderFeed configures the provider-event endpoint (mounted by
// meetingus.ModuleWithRoom only when set; validated when the feed is built).
func WithProviderFeed(f ProviderFeed) Option { return func(cf *config) { cf.feed = &f } }

// ProviderFeed returns the provider-event settings, or false when the room
// was built without WithProviderFeed.
func (s *Service) ProviderFeed() (FeedSettings, bool) {
	if s.cf.feed == nil {
		return FeedSettings{}, false
	}
	return FeedSettings{Now: s.cf.now, Mode: s.cf.mode, ProviderFeed: *s.cf.feed}, true
}

// Option configures a Service.
type Option func(*config)

// WithClock sets the clock (required). Production passes time.Now from the host.
func WithClock(now func() time.Time) Option { return func(cf *config) { cf.now = now } }

// WithTransport sets the provider account name, the room mode and the transport (required).
func WithTransport(account string, mode p.Mode, t p.Transport) Option {
	return func(cf *config) { cf.account, cf.mode, cf.transport = account, mode, t }
}

// WithAliasKey sets the alias HMAC key (required, at least p.MinAliasKeyLen bytes).
func WithAliasKey(k p.Secret) Option { return func(cf *config) { cf.aliasKey = k } }

// WithProduct binds a product (at least one is required; ids must be unique).
func WithProduct(b ProductBinding) Option {
	return func(cf *config) {
		if cf.products == nil {
			cf.products = map[coretypes.ExtID]ProductBinding{}
		}
		if _, dup := cf.products[b.Product]; dup {
			cf.bad = true
		}
		b.Kinds = slices.Clone(b.Kinds) // validated once: the caller's slice is not kept
		cf.products[b.Product] = b
	}
}

// WithIntentRecovery sets the intent-write failure hook (required).
func WithIntentRecovery(r IntentRecovery) Option { return func(cf *config) { cf.recovery = r } }

// WithStageInvalidation sets an optional, best-effort in-process hint after
// SetStage commits a revision or Revoke commits a new revocation. The InTx
// methods leave notification to the transaction owner. The observer runs
// inline, may receive a canceled context, and must return promptly and
// allow concurrent calls. Delivery is neither durable nor ordered.
func WithStageInvalidation(fn func(context.Context, c.Subject)) Option {
	return func(cf *config) { cf.invalidate = fn }
}

// WithTokenLifetime sets the entry token lifetime: whole seconds, at least
// MinTokenRemaining+10s, at most p.MaxTokenLifetime.
func WithTokenLifetime(d time.Duration) Option { return func(cf *config) { cf.lifetime = d } }

// WithAdmissionTTL sets how long an admission may take from tx1 to tx3 (10s..5m).
func WithAdmissionTTL(d time.Duration) Option { return func(cf *config) { cf.admissionTTL = d } }

// WithPresenceTTL sets the entry-button presence cache TTL (1s..60s).
func WithPresenceTTL(d time.Duration) Option { return func(cf *config) { cf.presenceTTL = d } }

// WithPresenceFreshness sets F, the provider presence freshness bound (1s..60s).
func WithPresenceFreshness(d time.Duration) Option { return func(cf *config) { cf.freshness = d } }

// WithClaimTTL sets how long one entrant owns the provider room creation (5s..2m).
func WithClaimTTL(d time.Duration) Option { return func(cf *config) { cf.claimTTL = d } }

// WithPollInterval sets how often a waiting entrant re-reads the gate (1ms..5s).
func WithPollInterval(d time.Duration) Option { return func(cf *config) { cf.poll = d } }

// WithWorkTimeout bounds the work that runs after the intent is written. That
// work is detached from the request's cancellation, so a dropped connection
// never leaves half-finished state (10s..10m; default AdmissionTTL+ClaimTTL).
func WithWorkTimeout(d time.Duration) Option { return func(cf *config) { cf.work = d } }

// WithReadbackInterval sets the minimum time between presence readbacks of a
// room, which is also how long one is cached (1s..60s).
func WithReadbackInterval(d time.Duration) Option { return func(cf *config) { cf.readback = d } }

// WithConfirmInterval sets how far apart two readbacks that both leave a
// slot out must be to confirm its devices gone (5s..5min, at least the
// readback interval; default DefaultConfirmInterval).
func WithConfirmInterval(d time.Duration) Option { return func(cf *config) { cf.confirm = d } }

// WithSettleTimeout bounds the final settle transaction of an entry (1s..60s,
// default 10 s). It runs on a fresh context even after the work timeout, so a
// minted token never leaves the intent received.
func WithSettleTimeout(d time.Duration) Option { return func(cf *config) { cf.settle = d } }

// WithRateLimiter replaces the default in-memory limiter (see DefaultRateLimits); nil keeps the default.
func WithRateLimiter(l RateLimiter) Option { return func(cf *config) { cf.limiter = l } }

// WithSweepInterval sets the longest an open epoch waits between two
// lifecycle sweeps (Tick), the safety net for a missed schedule-change or
// revocation trigger (5s..10min, default DefaultSweepInterval).
func WithSweepInterval(d time.Duration) Option { return func(cf *config) { cf.sweep = d } }

// WithSleep replaces the wait used between polls (tests).
func WithSleep(f func(context.Context, time.Duration) error) Option {
	return func(cf *config) { cf.sleep = f }
}

func within(d, lo, hi time.Duration) bool { return d >= lo && d <= hi }

func (cf *config) validate() error {
	ok := !cf.bad && cf.now != nil && cf.transport != nil && accountPattern.MatchString(cf.account) &&
		(cf.mode == p.ModeLive || cf.mode == p.ModeTest) && len(cf.aliasKey.Reveal()) >= p.MinAliasKeyLen &&
		cf.recovery != nil && len(cf.products) > 0 && cf.sleep != nil &&
		within(cf.lifetime, MinTokenRemaining+10*time.Second, p.MaxTokenLifetime) && cf.lifetime%time.Second == 0 &&
		within(cf.admissionTTL, 10*time.Second, 5*time.Minute) && within(cf.presenceTTL, time.Second, time.Minute) &&
		within(cf.freshness, time.Second, time.Minute) && within(cf.claimTTL, 5*time.Second, 2*time.Minute) &&
		within(cf.poll, time.Millisecond, 5*time.Second) && within(cf.work, 10*time.Second, 10*time.Minute) &&
		within(cf.readback, time.Second, time.Minute) &&
		within(cf.confirm, max(5*time.Second, cf.readback), 5*time.Minute) && within(cf.settle, time.Second, time.Minute) && cf.limiter != nil &&
		within(cf.sweep, 5*time.Second, 10*time.Minute)
	for id, b := range cf.products {
		ok = ok && productPattern.MatchString(string(id)) && id != UnservedProduct && b.Authority != nil && b.Schedule != nil && b.validSubject() && (!b.ConsentMemberStatusVisible || b.Disclosure != nil && b.Roster != nil) &&
			b.Kinds.Validate() == nil && b.Room.Validate() == nil && (b.Room == RoomShow || !slices.Contains(b.Kinds, c.KindViewer))
	}
	if !ok {
		return ErrInvalidConfig
	}
	return nil
}

func sleepTimer(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (b ProductBinding) validSubject() bool {
	if b.Room == RoomPrivateConversation {
		return b.InProcessOnly && b.ExistingSubject != nil && b.Meetings == nil && b.Disclosure == nil && b.Agenda == nil && b.Roster == nil && !b.ConsentMemberStatusVisible
	}
	return b.ExistingSubject == nil && b.Meetings != nil && b.Meetings.ExtensionID() == b.Product
}
