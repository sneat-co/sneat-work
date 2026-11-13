package room4meetingus

import (
	"context"
	"errors"
	"time"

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
	maxScheduleSpan          = 23 * time.Hour
	maxExtensionMinutes      = 60
)

var (
	// ErrInvalidConfig is returned by New for a missing or out-of-range option.
	ErrInvalidConfig = errors.New("room4meetingus: invalid configuration")
	// ErrInvalidRequest is a malformed request (HTTP 400).
	ErrInvalidRequest = errors.New("room4meetingus: invalid request")
	// ErrServiceUnavailable means the entry intent could not be persisted; the
	// IntentRecovery hook was called and nothing else was attempted.
	ErrServiceUnavailable = errors.New("room4meetingus: service unavailable")
)

// ProductBinding binds one product's ports. Meetings is the product's
// canonical meeting record factory; its ExtensionID must equal Product.
type ProductBinding struct {
	Product   coretypes.ExtID
	Authority c.EntryAuthority
	Schedule  c.ScheduleSource
	Meetings  facade4meetingus.RecordFactory
}

// IntentFailure describes an entry whose intent could not be written.
type IntentFailure struct {
	Product   coretypes.ExtID
	SpaceID   coretypes.SpaceID
	MeetingID string
	AttemptID string
	At        time.Time
}

// IntentRecovery is called when the entry intent cannot be written. A later
// task binds it to a delayed task that persists refused_service for the
// session once storage recovers (plan R4.1 ruling 2).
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
	bad          bool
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
		cf.products[b.Product] = b
	}
}

// WithIntentRecovery sets the intent-write failure hook (required).
func WithIntentRecovery(r IntentRecovery) Option { return func(cf *config) { cf.recovery = r } }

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
		within(cf.poll, time.Millisecond, 5*time.Second)
	for id, b := range cf.products {
		ok = ok && productPattern.MatchString(string(id)) && b.Authority != nil && b.Schedule != nil && b.Meetings != nil &&
			b.Meetings.ExtensionID() == id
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
