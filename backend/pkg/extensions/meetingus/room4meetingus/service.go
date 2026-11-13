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
	cf       config
	presence *presenceCache
	hooks    hooks
	entropy  io.Reader // room-name randomness; crypto/rand outside tests
}

// hooks are test seams between the transactions of an entry.
type hooks struct {
	afterTx1, afterProvider, afterTx2, afterMint func()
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
		freshness: DefaultPresenceFreshness, claimTTL: DefaultClaimTTL, poll: DefaultPollInterval, sleep: sleepTimer}
	for _, o := range opts {
		o(&cf)
	}
	if err := cf.validate(); err != nil {
		return nil, err
	}
	return &Service{cf: cf, presence: newPresenceCache(), entropy: rand.Reader}, nil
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
}

// authorize runs the product authority and then the schedule through the
// read-only view of tx, and applies the room window. A non-member never
// causes a schedule read.
func (s *Service) authorize(ctx context.Context, tx dal.ReadTransaction, b ProductBinding, userID string, loc Location, now time.Time) (verdict, error) {
	ro := readOnly{tx: tx}
	q := c.EntryQuery{UserID: userID, Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID, Role: c.RoleParticipant, At: now}
	dec, err := b.Authority.AuthorizeEntry(ctx, ro, q)
	if err != nil {
		return verdict{}, fmt.Errorf("%w: %w", errAuthority, err)
	}
	subject := c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}
	if r := checkDecision(dec, loc, now); r != "" {
		v := verdict{dec: dec, reason: r}
		if r == c.ReasonOpensLater { // a member before the window: the opening instant is shown
			if sched, err := b.Schedule.Schedule(ctx, ro, subject); err == nil && validSchedule(sched, loc) {
				v.sched = sched
			}
		}
		return v, nil
	}
	sched, err := b.Schedule.Schedule(ctx, ro, subject)
	if err != nil {
		return verdict{}, fmt.Errorf("%w: %w", errSchedule, err)
	}
	v := verdict{dec: dec, sched: sched}
	switch {
	case !validSchedule(sched, loc):
		v.reason = c.ReasonScheduleUnavailable
	case sched.Cancelled:
		v.reason = c.ReasonCancelled
	case now.Before(sched.OpensAt):
		v.reason = c.ReasonOpensLater
	case !now.Before(sched.EndsAt):
		// Fail-closed: reconnection during the informal extension is the
		// lifecycle task's; until then entry ends at the scheduled end.
		v.reason = c.ReasonEnded
	}
	return v, nil
}

// checkDecision returns "" for an admissible decision, else the refusal
// reason. A malformed decision is authority_unavailable (it grants nothing).
func checkDecision(d c.EntryDecision, loc Location, now time.Time) c.Reason {
	if !d.Allowed {
		if d.Reason.FromProduct() {
			return d.Reason
		}
		return c.ReasonAuthorityUnavailable
	}
	if d.Reason != "" || !decisionIDPattern.MatchString(d.DecisionID) || !d.ValidUntil.After(now) ||
		!idPattern.MatchString(d.ContactID) || (d.Kind != c.KindMember && d.Kind != c.KindMentor) ||
		d.MaxDevices < 1 || d.MaxDevices > p.MaxDeviceSlot {
		return c.ReasonAuthorityUnavailable
	}
	if d.SpaceID != loc.SpaceID {
		return c.ReasonNotFound // a decision about another space never opens this room
	}
	return ""
}

func validSchedule(s c.Schedule, loc Location) bool {
	return s.MeetingID == loc.MeetingID && s.OccurrenceRevision != "" && len(s.OccurrenceRevision) <= 128 &&
		!s.OpensAt.IsZero() && !s.StartsAt.Before(s.OpensAt) && s.EndsAt.After(s.StartsAt) &&
		s.EndsAt.Sub(s.OpensAt) <= maxScheduleSpan && s.ExtensionMinutes >= 0 && s.ExtensionMinutes <= maxExtensionMinutes &&
		(s.Kind == c.SessionGroup || s.Kind == c.SessionOneToOne)
}

// closesAt is the provider room expiry: scheduled end plus the extension,
// truncated to whole seconds (never later than the schedule allows).
func closesAt(s c.Schedule) time.Time {
	return time.Unix(s.EndsAt.Add(time.Duration(s.ExtensionMinutes)*time.Minute).Unix(), 0).UTC()
}

func wholeSecond(t time.Time) time.Time { return time.Unix(t.Unix(), 0).UTC() }

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
