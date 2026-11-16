package room4meetingus

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// Seams for the agenda endpoints (F16b, roomagenda4meetingus). Additive: the
// agenda package lives outside this one (feed4meetingus imports this package,
// and the agenda needs both), so the few things it shares with entry are
// exported here.

// Valid reports whether every part of the location has the room's id shape.
func (l Location) Valid() bool { return l.valid() }

// ValidID reports whether id has the room's id shape ([A-Za-z0-9_-]{1,128}).
func ValidID(id string) bool { return idPattern.MatchString(id) }

// ValidRequestID reports whether id has the client request id shape
// ([A-Za-z0-9_-]{16,64}).
func ValidRequestID(id string) bool { return requestIDPattern.MatchString(id) }

// Now is the room's injected clock.
func (s *Service) Now() time.Time { return s.now() }

// LimitUser consumes one request of op by userID from the per-user budget; it
// is a *RateLimitedError when the budget is spent.
func (s *Service) LimitUser(ctx context.Context, op Op, userID string) error {
	return s.limit(ctx, op, userID)
}

// Product returns the binding of a product.
func (s *Service) Product(id coretypes.ExtID) (ProductBinding, bool) {
	b, ok := s.cf.products[id]
	b.Kinds = slices.Clone(b.Kinds) // the caller cannot change the room's kinds
	return b, ok
}

// HasAgenda reports whether some product binding has an agenda plan source
// (meetingus.ModuleWithRoom mounts the agenda endpoints only then).
func (s *Service) HasAgenda() bool {
	for _, b := range s.cf.products {
		if b.Agenda != nil {
			return true
		}
	}
	return false
}

// HasConsentMembers reports whether some product binding shows the
// per-member consent status (ConsentMemberStatusVisible; meetingus.ModuleWithRoom
// mounts room_consent_members only then).
func (s *Service) HasConsentMembers() bool {
	for _, b := range s.cf.products {
		if b.ConsentMemberStatusVisible {
			return true
		}
	}
	return false
}

// HasConsent reports whether some product binding has a disclosure source
// (meetingus.ModuleWithRoom mounts the consent endpoints only then).
func (s *Service) HasConsent() bool {
	for _, b := range s.cf.products {
		if b.Disclosure != nil {
			return true
		}
	}
	return false
}

// ReadOnly is the read-only view of tx that product ports receive: read
// methods only, so a port cannot write through the room's transaction.
func ReadOnly(tx dal.ReadTransaction) c.ReadTx { return readOnly{tx: tx} }

// Member is a person the product authority allows into a session.
type Member struct {
	ContactID string
	Kind      c.ParticipantKind
}

// AuthorizeMember asks the product's entry authority, through the read-only
// view of tx, whether userID is a member of the session at now: membership
// only, without the entry window (an agenda is readable before the room
// opens and during the extension). ok is false for every product refusal,
// including a decision about another space, so a caller answers a uniform
// not_found; an authority failure or a malformed decision (which grants
// nothing) is ErrServiceUnavailable.
//
// The binding used is the one this Service holds for loc.Product. The b
// passed in must be that same product's binding: a binding for another
// product, or for a product this Service does not bind, authorises nothing
// (ok false, no authority asked).
func (s *Service) AuthorizeMember(ctx context.Context, tx dal.ReadTransaction, b ProductBinding, userID string, loc Location, now time.Time) (Member, bool, error) {
	bound, isBound := s.cf.products[loc.Product]
	if !isBound || b.Product != loc.Product {
		return Member{}, false, nil
	}
	b = bound
	q := c.EntryQuery{UserID: userID, Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID, Role: c.RoleParticipant, At: now}
	dec, err := b.Authority.AuthorizeEntry(ctx, readOnly{tx: tx}, q)
	if err != nil {
		return Member{}, false, fmt.Errorf("%w: %w: %w", ErrServiceUnavailable, errAuthority, err)
	}
	switch checkDecision(dec, b.Kinds, loc, now, 0) {
	case "":
		return Member{ContactID: dec.ContactID, Kind: dec.Kind}, true, nil
	case c.ReasonAuthorityUnavailable:
		return Member{}, false, fmt.Errorf("%w: %w", ErrServiceUnavailable, errAuthority)
	default:
		return Member{}, false, nil
	}
}
