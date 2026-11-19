package provider4meetingus

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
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
	// MaxShowStaffConnections is the show room's share for the host, the
	// caller on air and backstage (askstage spec show-length-limit, REQ
	// room-size).
	MaxShowStaffConnections = 10
	// MaxShowViewerConnections is the show room's share for view-only
	// viewers (askstage spec video-without-stream).
	MaxShowViewerConnections = 20
	// MaxShowConnections is the show room connection cap: staff and stage
	// plus viewers (10 + 20).
	MaxShowConnections = MaxShowStaffConnections + MaxShowViewerConnections
	// MaxRoomConnections is the largest cap any room profile may carry (the
	// larger of the group and show caps).
	MaxRoomConnections = max(MaxGroupConnections, MaxShowConnections)
	// MaxEjectIDs is the most provider session ids one Transport.Eject call
	// accepts; a caller ejecting more sends batches.
	MaxEjectIDs = 100
	// MaxTokenLifetime is the hard cap on a token's validity (expiry minus not-before).
	MaxTokenLifetime = 2 * time.Minute
	// DefaultTokenLifetime applies when a request leaves Expires zero.
	DefaultTokenLifetime = 60 * time.Second
	// TokenSkew bounds how far in the future a token's not-before may be.
	TokenSkew = 5 * time.Second
	// MaxRoomLifetime bounds how far ahead a room's expiry may be set.
	MaxRoomLifetime = 24 * time.Hour
	// MaxDeviceSlot is the highest per-device slot number. The product limit of
	// devices per person is the caller's and is lower.
	MaxDeviceSlot = 99
	// AliasLen is the fixed length of an Alias (base64url characters).
	AliasLen = 32
	// MaxProviderUserIDLen bounds the provider user id "{alias}-{slot}".
	// PROVISIONAL: 36 is a conservative guess at Daily's limit (README question).
	MaxProviderUserIDLen = 36
)

var (
	roomNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	aliasPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)
	opaqueIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	groupNamePattern = regexp.MustCompile(`^grp([lt])-[A-Za-z0-9_-]{40}$`)
)

// ValidRoomName reports whether name is an opaque URL-safe room name.
func ValidRoomName(name string) bool { return roomNamePattern.MatchString(name) }

// ValidOpaqueID reports whether id is an acceptable provider-issued opaque id
// (for example a session id): URL-safe characters only.
func ValidOpaqueID(id string) bool { return opaqueIDPattern.MatchString(id) }

// Alias is the opaque per-room participant alias. It can only be built by
// NewAlias (an HMAC of the subject) or ParseAlias (shape check for values read
// back from the provider), so a real name or user id cannot be passed by mistake.
type Alias struct{ v string }

// MinAliasKeyLen is the minimum alias key length in bytes. A participant knows
// their own subject, the room name and their own alias, so a short key could be
// brute-forced offline to learn every other participant's alias.
const MinAliasKeyLen = 32

// NewAlias derives the alias of subject (the caller's per-room participant
// identity) in a room: base64url(HMAC-SHA256(key, room NUL subject)) cut to
// AliasLen (192 bits). The key must be at least MinAliasKeyLen bytes and the
// room a valid room name (which also rules out a NUL in it). Rotating the key
// changes every alias, so callers must STORE an epoch's aliases rather than
// recompute them.
func NewAlias(key Secret, roomName, subject string) (Alias, error) {
	k := key.Reveal()
	if len(k) < MinAliasKeyLen || !ValidRoomName(roomName) || subject == "" {
		return Alias{}, NewError(KindInvalidRequest, "new_alias", 0)
	}
	m := hmac.New(sha256.New, []byte(k))
	m.Write([]byte(roomName + "\x00" + subject))
	return Alias{v: base64.RawURLEncoding.EncodeToString(m.Sum(nil))[:AliasLen]}, nil
}

// ParseAlias validates the shape of an alias read back from the provider or
// from storage. It cannot prove the value was produced by NewAlias.
func ParseAlias(s string) (Alias, error) {
	if !aliasPattern.MatchString(s) {
		return Alias{}, NewError(KindInvalidRequest, "parse_alias", 0)
	}
	return Alias{v: s}, nil
}

// String returns the alias value (it is opaque, not a secret).
func (a Alias) String() string { return a.v }

// IsZero reports an unset alias.
func (a Alias) IsZero() bool { return a.v == "" }

// MarshalText makes an Alias persist and travel as its value (encoding/json and
// other TextMarshaler-aware codecs). The Firestore struct codec does NOT use
// TextMarshaler: storage records must hold alias.String() and re-parse it.
// A zero Alias marshals to the empty string.
func (a Alias) MarshalText() ([]byte, error) { return []byte(a.v), nil }

// UnmarshalText accepts the empty string (zero Alias) or a value ParseAlias accepts.
func (a *Alias) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		*a = Alias{}
		return nil
	}
	v, err := ParseAlias(string(b))
	if err != nil {
		return err
	}
	*a = v
	return nil
}

// Mode is the generic group room mode carried by the room name prefix.
type Mode string

const (
	ModeLive Mode = "live" // grpl-
	ModeTest Mode = "test" // grpt-
)

// GroupRoomName builds a generic group room name from a mode and 30 random
// bytes read from r: "grpl-"/"grpt-" plus 40 base64url characters (45 total).
// It can never equal a 32-character mentorship name. Do not wrap it in a retry
// loop with a non-crypto reader: an entropy failure is reported, not retried.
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
	if m == nil {
		return "", false
	}
	mode, ok := map[string]Mode{"l": ModeLive, "t": ModeTest}[m[1]] // explicit, no default
	return mode, ok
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

// ShowProfile is GroupProfile with the show cap of MaxShowConnections.
func ShowProfile(expiresAt time.Time) RoomProfile {
	p := GroupProfile(expiresAt)
	p.MaxConnections = MaxShowConnections
	return p
}

// WithMaxConnections lowers the profile's cap to n (a per-room cap, for
// example AskStage's demo room of 6). Zero, or n at or above the current
// cap, leaves the profile unchanged: a per-room cap never raises a room.
func (p RoomProfile) WithMaxConnections(n int) RoomProfile {
	if n > 0 && n < p.MaxConnections {
		p.MaxConnections = n
	}
	return p
}

// Validate checks the profile is a permitted group-shaped profile, with
// 1..MaxRoomConnections connections.
func (p RoomProfile) Validate() error {
	if !p.Private || p.MaxConnections < 1 || p.MaxConnections > MaxRoomConnections ||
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

// UserID is the provider user id of one device slot: "{alias}-{slot}"
// (at most AliasLen+1+2 = 35 characters).
func UserID(alias Alias, slot int) string { return alias.v + "-" + strconv.Itoa(slot) }

// SplitUserID is the exact inverse of UserID: anything UserID would not produce
// (leading zeros, a sign, a wrong-length alias, a slot out of range) is not ok.
func SplitUserID(userID string) (alias Alias, slot int, ok bool) {
	i := strings.LastIndexByte(userID, '-')
	if i < 1 {
		return Alias{}, 0, false
	}
	alias, err := ParseAlias(userID[:i])
	slot, serr := strconv.Atoi(userID[i+1:])
	if err != nil || serr != nil || slot < 1 || slot > MaxDeviceSlot || UserID(alias, slot) != userID {
		return Alias{}, 0, false
	}
	return alias, slot, true
}

// TokenRequest asks for a participant entry token. Alias is the opaque
// per-room alias (see NewAlias); Slot is the device slot, 1..MaxDeviceSlot. The
// provider user id is UserID(Alias, Slot); no display name is ever sent. Tokens
// are never owner tokens and carry no recording rights. Zero NotBefore means "now" and zero
// Expires means NotBefore + DefaultTokenLifetime (see WithDefaults).
//
// ViewOnly asks for a view-only token (a show viewer,
// contract4meetingus.KindViewer): it may receive and is present, but may not
// send, and joins with camera and microphone off. False is the participant
// token, unchanged.
type TokenRequest struct {
	Room      string
	Alias     Alias
	Slot      int
	NotBefore time.Time
	Expires   time.Time
	ViewOnly  bool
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
	if !ValidRoomName(r.Room) || !aliasPattern.MatchString(r.Alias.v) || r.Slot < 1 || r.Slot > MaxDeviceSlot ||
		len(r.UserID()) > MaxProviderUserIDLen ||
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
	Alias     Alias
	Slot      int
	JoinedAt  time.Time
}

// BanResult reports the outcome of BanAlias.
type BanResult struct {
	Unconfirmed []int // device slots whose ban was not confirmed; empty on success
}

// Transport is the provider-neutral room transport port.
//
// Every error falls in exactly one of three classes:
//   - UnknownOutcome(err): a mutation may have been applied; reconcile by
//     reading back before retrying.
//   - DefinitelyNotApplied(err): the provider refused; nothing changed.
//   - KindUnavailable or KindMismatch: a READ could not be completed or found
//     an unsafe/different room. Nothing was written by this call: a mutation
//     that pre-reads (SetRoomExpiry) returns KindUnavailable when its pre-read
//     fails, before any write. Neither helper reports true for these kinds.
//
// A cancelled context surfaces as KindUnavailable or KindUnknownOutcome;
// callers should also check ctx.Err().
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
	// Presence lists the room's connections. It is CONSERVATIVE (Daily,
	// measured 2026-11-13): a join shows within a second, but a departure
	// stays listed for about 30 s, so it is never a live count. One entry per
	// provider user id (the latest join). More listings than the client
	// accepts in one page return the partial list WITH a KindTruncated
	// error: read it as "everyone shown".
	Presence(ctx context.Context, room string) ([]PresentParticipant, error)
	// Eject disconnects the given provider sessions (1..MaxEjectIDs). It does not stop a
	// rejoin. Sessions that are not live (presence lists departed ones for
	// ~30 s) are KindNotLive: nothing to eject for them.
	Eject(ctx context.Context, room string, providerSessionIDs ...string) error
	// Ban ejects one provider user id (one device slot) and denies it
	// rejoining while the call lasts. A room hosting no call answers
	// KindNotFound and records NOTHING (Daily, 2026-11-13: the banned user
	// then joined normally): a ban is not durable provider state, so entry
	// refusal must never rely on it.
	Ban(ctx context.Context, room, userID string) error
	// BanAlias bans every device slot 1..MaxDeviceSlot of the alias, in batches.
	// On any failure BanResult.Unconfirmed lists the slots whose ban is not
	// confirmed, and the error is KindUnknownOutcome if any batch may have been
	// applied, else the first definite error. Retrying is safe (bans are idempotent).
	BanAlias(ctx context.Context, room string, alias Alias) (BanResult, error)
}
