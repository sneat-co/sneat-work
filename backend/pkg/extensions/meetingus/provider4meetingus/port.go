package provider4meetingus

import (
	"context"
	"regexp"
	"time"
)

const (
	// MaxGroupConnections is the group room connection cap.
	MaxGroupConnections = 12
	// MaxTokenLifetime caps an entry token's validity (expiry minus not-before).
	MaxTokenLifetime = 2 * time.Minute
)

var (
	roomNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	aliasPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// ValidRoomName reports whether name is an opaque URL-safe room name.
func ValidRoomName(name string) bool { return roomNamePattern.MatchString(name) }

// ValidAlias reports whether alias is an acceptable opaque participant alias.
func ValidAlias(alias string) bool { return aliasPattern.MatchString(alias) }

// RoomProfile is the explicit configuration of a room. Implementations must
// validate it on readback, never adopt a room that differs.
type RoomProfile struct {
	Private              bool
	MaxConnections       int
	ExpiresAt            time.Time // whole seconds; the room ends and ejects here
	EjectAtExpiry        bool
	RecordingEnabled     bool // present but must be false in this task
	EnforceUniqueUserIDs bool // false so one person may join from several devices
}

// GroupProfile is the profile of the reusable group room.
func GroupProfile(expiresAt time.Time) RoomProfile {
	return RoomProfile{Private: true, MaxConnections: MaxGroupConnections, ExpiresAt: expiresAt, EjectAtExpiry: true}
}

// Validate checks the profile is the permitted group profile.
func (p RoomProfile) Validate() error {
	if !p.Private || p.MaxConnections < 1 || p.MaxConnections > MaxGroupConnections ||
		p.ExpiresAt.Unix() <= 0 || p.ExpiresAt.Nanosecond() != 0 ||
		!p.EjectAtExpiry || p.RecordingEnabled || p.EnforceUniqueUserIDs {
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

// TokenRequest asks for a participant entry token. Alias is an opaque per-room
// participant alias, never a real user ID. Tokens are never owner tokens and
// carry no recording rights.
type TokenRequest struct {
	Room      string
	Alias     string
	NotBefore time.Time
	Expires   time.Time
}

// Validate enforces the port's token rules, including the lifetime cap.
func (r TokenRequest) Validate() error {
	if !ValidRoomName(r.Room) || !ValidAlias(r.Alias) ||
		r.NotBefore.Unix() <= 0 || r.NotBefore.Nanosecond() != 0 || r.Expires.Nanosecond() != 0 ||
		!r.Expires.After(r.NotBefore) || r.Expires.Sub(r.NotBefore) > MaxTokenLifetime {
		return NewError(KindInvalidRequest, "validate_token", 0)
	}
	return nil
}

// PresentParticipant is one live connection in a room.
type PresentParticipant struct {
	SessionID string
	Alias     string
	JoinedAt  time.Time
}

// Transport is the provider-neutral room transport port.
type Transport interface {
	// EnsureRoom is idempotent by name. A create that conflicts or has an
	// unknown outcome is resolved by reading the room back and validating it
	// against the profile; it never creates a second name.
	EnsureRoom(ctx context.Context, name string, profile RoomProfile) (Room, error)
	GetRoom(ctx context.Context, name string) (Room, error)
	// CloseRoom deletes the room; an already-absent room is success.
	CloseRoom(ctx context.Context, name string) error
	IssueEntryToken(ctx context.Context, req TokenRequest) (Credential, error)
	Presence(ctx context.Context, room string) ([]PresentParticipant, error)
}
