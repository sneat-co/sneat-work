package provider4meetingus

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxGroupConnections is the group room connection cap.
	MaxGroupConnections = 12
	// MaxTokenLifetime is the hard cap on a token's validity (expiry minus not-before).
	MaxTokenLifetime = 2 * time.Minute
	// DefaultTokenLifetime applies when a request leaves Expires zero.
	DefaultTokenLifetime = 60 * time.Second
	// TokenSkew bounds how far in the future a token's not-before may be.
	TokenSkew = 5 * time.Second
	// MaxRoomLifetime bounds how far ahead a room's expiry may be set.
	MaxRoomLifetime = 24 * time.Hour
	// MaxDeviceSlot is the highest per-device slot number.
	MaxDeviceSlot = 32
)

var (
	roomNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	aliasPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,120}$`)
	groupNamePattern = regexp.MustCompile(`^grp([lt])-[A-Za-z0-9_-]{40}$`)
)

// ValidRoomName reports whether name is an opaque URL-safe room name.
func ValidRoomName(name string) bool { return roomNamePattern.MatchString(name) }

// ValidAlias reports whether alias is an acceptable opaque participant alias.
// The caller's contract is that it is a per-room opaque value, never a real
// user ID, e-mail or name; only the character set is checked here.
func ValidAlias(alias string) bool { return aliasPattern.MatchString(alias) }

// Mode is the generic group room mode carried by the room name prefix.
type Mode string

const (
	ModeLive Mode = "live" // grpl-
	ModeTest Mode = "test" // grpt-
)

// GroupRoomName builds a generic group room name from a mode and 30 random
// bytes read from r: "grpl-"/"grpt-" plus 40 base64url characters (45 total).
// It can never equal a 32-character mentorship name.
func GroupRoomName(mode Mode, r io.Reader) (string, error) {
	var prefix string
	switch mode {
	case ModeLive:
		prefix = "grpl-"
	case ModeTest:
		prefix = "grpt-"
	default:
		return "", NewError(KindInvalidRequest, "group_room_name", 0)
	}
	var b [30]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", NewError(KindUnavailable, "group_room_name", 0)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// NewGroupRoomName uses crypto/rand.
func NewGroupRoomName(mode Mode) (string, error) { return GroupRoomName(mode, rand.Reader) }

// ParseGroupRoomName recognises a generic group room name and its mode.
func ParseGroupRoomName(name string) (Mode, bool) {
	m := groupNamePattern.FindStringSubmatch(name)
	switch {
	case m == nil:
		return "", false
	case m[1] == "l":
		return ModeLive, true
	}
	return ModeTest, true
}

// RoomProfile is the explicit configuration of a room. Implementations must
// validate it on readback, never adopt a room that differs.
type RoomProfile struct {
	Private              bool
	MaxConnections       int
	ExpiresAt            time.Time // whole seconds; the room ends and ejects here
	EjectAtExpiry        bool
	RecordingEnabled     bool // present but must be false in this task
	EnforceUniqueUserIDs bool // true: one provider user id per device slot
}

// GroupProfile is the profile of the reusable group room.
func GroupProfile(expiresAt time.Time) RoomProfile {
	return RoomProfile{Private: true, MaxConnections: MaxGroupConnections, ExpiresAt: expiresAt, EjectAtExpiry: true, EnforceUniqueUserIDs: true}
}

// Validate checks the profile is the permitted group profile.
func (p RoomProfile) Validate() error {
	if !p.Private || p.MaxConnections < 1 || p.MaxConnections > MaxGroupConnections ||
		p.ExpiresAt.Unix() <= 0 || p.ExpiresAt.Nanosecond() != 0 ||
		!p.EjectAtExpiry || p.RecordingEnabled || !p.EnforceUniqueUserIDs {
		return NewError(KindInvalidProfile, "validate_profile", 0)
	}
	return nil
}

// Equal reports whether two profiles describe the same configuration.
func (p RoomProfile) Equal(o RoomProfile) bool {
	return p.Private == o.Private && p.MaxConnections == o.MaxConnections && p.ExpiresAt.Equal(o.ExpiresAt) &&
		p.EjectAtExpiry == o.EjectAtExpiry && p.RecordingEnabled == o.RecordingEnabled &&
		p.EnforceUniqueUserIDs == o.EnforceUniqueUserIDs
}

// Room is a provider room as read back.
type Room struct {
	Name    string
	URL     string
	Profile RoomProfile
}

// UserID is the provider user id of one device slot: "{alias}-{slot}".
func UserID(alias string, slot int) string { return alias + "-" + strconv.Itoa(slot) }

// SplitUserID is the inverse of UserID.
func SplitUserID(userID string) (alias string, slot int, ok bool) {
	i := strings.LastIndexByte(userID, '-')
	if i < 1 {
		return "", 0, false
	}
	slot, err := strconv.Atoi(userID[i+1:])
	if err != nil || slot < 1 || slot > MaxDeviceSlot || !ValidAlias(userID[:i]) {
		return "", 0, false
	}
	return userID[:i], slot, true
}

// TokenRequest asks for a participant entry token. Alias is an opaque per-room
// participant alias (never a real user ID, e-mail or name; the caller owns that
// contract); Slot is the device slot, 1..MaxDeviceSlot. The provider user id is
// UserID(Alias, Slot) and the display name is the alias. Tokens are never owner
// tokens and carry no recording rights. Zero NotBefore means "now" and zero
// Expires means NotBefore + DefaultTokenLifetime (see WithDefaults).
type TokenRequest struct {
	Room      string
	Alias     string
	Slot      int
	NotBefore time.Time
	Expires   time.Time
}

// WithDefaults fills a zero NotBefore with now (whole seconds) and a zero
// Expires with NotBefore + DefaultTokenLifetime.
func (r TokenRequest) WithDefaults(now time.Time) TokenRequest {
	if r.NotBefore.IsZero() {
		r.NotBefore = now.Truncate(time.Second)
	}
	if r.Expires.IsZero() {
		r.Expires = r.NotBefore.Add(DefaultTokenLifetime)
	}
	return r
}

// UserID is the provider user id for this request.
func (r TokenRequest) UserID() string { return UserID(r.Alias, r.Slot) }

// Validate enforces the port's token rules, including the lifetime cap.
func (r TokenRequest) Validate() error {
	if !ValidRoomName(r.Room) || !ValidAlias(r.Alias) || r.Slot < 1 || r.Slot > MaxDeviceSlot ||
		r.NotBefore.Unix() <= 0 || r.NotBefore.Nanosecond() != 0 || r.Expires.Nanosecond() != 0 ||
		!r.Expires.After(r.NotBefore) || r.Expires.Sub(r.NotBefore) > MaxTokenLifetime {
		return NewError(KindInvalidRequest, "validate_token", 0)
	}
	return nil
}

// ValidateAt additionally bounds the token against the clock: not-before no
// more than TokenSkew ahead and no more than MaxTokenLifetime behind, and
// expiry in the future and no more than MaxTokenLifetime+TokenSkew ahead.
func (r TokenRequest) ValidateAt(now time.Time) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if r.NotBefore.After(now.Add(TokenSkew)) || r.NotBefore.Before(now.Add(-MaxTokenLifetime)) ||
		!r.Expires.After(now) || r.Expires.Sub(now) > MaxTokenLifetime+TokenSkew {
		return NewError(KindInvalidRequest, "validate_token_window", 0)
	}
	return nil
}

// ValidateExpiryAt checks a room expiry against the clock and MaxRoomLifetime.
func ValidateExpiryAt(exp, now time.Time) error {
	if !exp.After(now) || exp.Sub(now) > MaxRoomLifetime || exp.Nanosecond() != 0 {
		return NewError(KindInvalidProfile, "validate_expiry", 0)
	}
	return nil
}

// PresentParticipant is one live connection in a room. UserID is the provider
// user id; Alias and Slot are its parts.
type PresentParticipant struct {
	SessionID string
	UserID    string
	Alias     string
	Slot      int
	JoinedAt  time.Time
}

// Transport is the provider-neutral room transport port.
//
// Mutations return KindUnknownOutcome when they may have been applied and a
// definite kind (see DefinitelyNotApplied) when they were not. A cancelled
// context surfaces as KindUnavailable or KindUnknownOutcome; callers should
// also check ctx.Err().
type Transport interface {
	// EnsureRoom is idempotent by name. A create that conflicts or has an
	// unknown outcome is resolved by reading the room back and validating it
	// against the profile; it never creates a second name.
	EnsureRoom(ctx context.Context, name string, profile RoomProfile) (Room, error)
	GetRoom(ctx context.Context, name string) (Room, error)
	// CloseRoom deletes the room; an already-absent room is success.
	CloseRoom(ctx context.Context, name string) error
	// SetRoomExpiry moves the room's expiry (at most MaxRoomLifetime ahead)
	// and reads the room back; a failed readback is KindUnknownOutcome.
	SetRoomExpiry(ctx context.Context, name string, exp time.Time) (Room, error)
	IssueEntryToken(ctx context.Context, req TokenRequest) (Credential, error)
	Presence(ctx context.Context, room string) ([]PresentParticipant, error)
	// Eject disconnects the given provider sessions. It does not stop a rejoin.
	Eject(ctx context.Context, room string, providerSessionIDs ...string) error
	// Ban ejects a provider user id and denies it rejoining (PROVISIONAL provider behaviour).
	Ban(ctx context.Context, room, userID string) error
}
