package provider4meetingus

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"
)

const tokenValue = "s3cr3t-token-value"

const aliasText = "abcdefghijklmnopqrstuvwxyz012345"

func testAlias(t *testing.T) Alias {
	t.Helper()
	a, err := ParseAlias(aliasText)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func assertRedacted(t *testing.T, label, got string) {
	t.Helper()
	if strings.Contains(got, tokenValue) {
		t.Fatalf("%s leaked secret: %q", label, got)
	}
}

func TestCredentialRedacts(t *testing.T) {
	c := NewCredential(tokenValue)
	if c.Reveal() != tokenValue {
		t.Fatal("reveal")
	}
	type holder struct {
		C Credential
		P *Credential
	}
	h := holder{C: c, P: &c}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		assertRedacted(t, verb, fmt.Sprintf(verb, c))
		assertRedacted(t, verb+" ptr", fmt.Sprintf(verb, &c))
		assertRedacted(t, verb+" struct", fmt.Sprintf(verb, h))
	}
	assertRedacted(t, "String", c.String())
	assertRedacted(t, "GoString", c.GoString())
	if c.String() != redacted || c.GoString() != redacted {
		t.Fatal("not redacted")
	}
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	assertRedacted(t, "json", string(b))
	tb, _ := c.MarshalText()
	assertRedacted(t, "text", string(tb))
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "cred", c, "grp", slog.GroupValue(slog.Any("c", c)))
	assertRedacted(t, "slog", buf.String())
	wrapped := fmt.Errorf("join failed for %v: %w", c, errors.New("inner"))
	assertRedacted(t, "wrapped", wrapped.Error())
	wrapped = fmt.Errorf("outer: %w", fmt.Errorf("mid %+v", h))
	assertRedacted(t, "wrapped2", wrapped.Error())
	s := NewSecret(tokenValue)
	assertRedacted(t, "secret", fmt.Sprintf("%v %+v %#v", s, s, s))
	// the issued expiry travels with the token and is not secret; the token stays redacted
	exp := time.Unix(1800000060, 0)
	ic := NewIssuedCredential(tokenValue, exp.In(time.FixedZone("x", 3600)))
	if !ic.ExpiresAt().Equal(exp) || ic.ExpiresAt().Location() != time.UTC || ic.Reveal() != tokenValue || !c.ExpiresAt().IsZero() {
		t.Fatal(ic.ExpiresAt(), c.ExpiresAt())
	}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		assertRedacted(t, verb+" issued", fmt.Sprintf(verb, ic))
	}
	if b, _ := json.Marshal(ic); strings.Contains(string(b), tokenValue) {
		t.Fatal(string(b))
	}
}

func TestErrors(t *testing.T) {
	e := NewError(KindRateLimited, "op", 429)
	e.RetryAfter = time.Second
	if !errors.Is(fmt.Errorf("w: %w", e), ErrRateLimited) || errors.Is(e, ErrNotFound) || errors.Is(e, errors.New("x")) {
		t.Fatal("is")
	}
	var as *Error
	if !errors.As(fmt.Errorf("w: %w", e), &as) || as.RetryAfter != time.Second {
		t.Fatal("as")
	}
	if e.Error() != "meetingus provider: rate_limited (op=op status=429)" {
		t.Fatal(e.Error())
	}
	for _, s := range []*Error{ErrNotFound, ErrConflict, ErrRateLimited, ErrUnauthorised, ErrUnavailable, ErrInvalidProfile, ErrInvalidRequest, ErrMismatch, ErrUnknownOutcome} {
		if !errors.Is(NewError(s.Kind, "", 0), s) {
			t.Fatal(s.Kind)
		}
	}
}

func TestProfile(t *testing.T) {
	exp := time.Unix(1800003600, 0)
	p := GroupProfile(exp)
	if err := p.Validate(); err != nil || p.MaxConnections != 12 || !p.Private || !p.EjectAtExpiry || p.RecordingEnabled || !p.EnforceUniqueUserIDs {
		t.Fatal(err, p)
	}
	bad := []func(*RoomProfile){
		func(p *RoomProfile) { p.Private = false },
		func(p *RoomProfile) { p.MaxConnections = 0 },
		func(p *RoomProfile) { p.MaxConnections = MaxRoomConnections + 1 },
		func(p *RoomProfile) { p.ExpiresAt = time.Time{} },
		func(p *RoomProfile) { p.ExpiresAt = time.Unix(1800003600, 5) },
		func(p *RoomProfile) { p.EjectAtExpiry = false },
		func(p *RoomProfile) { p.RecordingEnabled = true },
		func(p *RoomProfile) { p.EnforceUniqueUserIDs = false },
	}
	for i, f := range bad {
		q := GroupProfile(exp)
		f(&q)
		if err := q.Validate(); !errors.Is(err, ErrInvalidProfile) {
			t.Fatalf("case %d: %v", i, err)
		}
		if q.Equal(p) {
			t.Fatalf("case %d equal", i)
		}
	}
	if !p.Equal(GroupProfile(exp.UTC())) {
		t.Fatal("equal")
	}
}

func TestTokenRequest(t *testing.T) {
	nbf := time.Unix(1800000000, 0)
	ok := TokenRequest{Room: "opaque-room-00000001", Alias: testAlias(t), Slot: 1, NotBefore: nbf, Expires: nbf.Add(2 * time.Minute)}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []func(*TokenRequest){
		func(r *TokenRequest) { r.Room = "short" },
		func(r *TokenRequest) { r.Alias = Alias{} },
		func(r *TokenRequest) { r.Alias = Alias{v: "short"} },
		func(r *TokenRequest) { r.Slot = 0 },
		func(r *TokenRequest) { r.Slot = MaxDeviceSlot + 1 },
		func(r *TokenRequest) { r.NotBefore = time.Time{} },
		func(r *TokenRequest) { r.NotBefore = nbf.Add(1) },
		func(r *TokenRequest) { r.Expires = nbf.Add(time.Minute + 1) },
		func(r *TokenRequest) { r.Expires = nbf },
		func(r *TokenRequest) { r.Expires = nbf.Add(2*time.Minute + time.Second) },
	}
	for i, f := range bad {
		r := ok
		f(&r)
		if err := r.Validate(); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	if !ValidRoomName("opaque-room-00000001") || ValidRoomName("../x") || !ValidOpaqueID("a") || ValidOpaqueID("") {
		t.Fatal("names")
	}
}

func TestTokenWindowAndDefaults(t *testing.T) {
	now := time.Unix(1800000000, 123)
	r := TokenRequest{Room: "opaque-room-00000001", Alias: testAlias(t), Slot: 2}.WithDefaults(now)
	if r.NotBefore.Unix() != 1800000000 || r.NotBefore.Nanosecond() != 0 || r.Expires.Sub(r.NotBefore) != DefaultTokenLifetime {
		t.Fatal(r)
	}
	if r.WithDefaults(now.Add(time.Hour)) != r { // explicit values are kept
		t.Fatal("overwritten")
	}
	if r.UserID() != aliasText+"-2" || len(r.UserID()) > MaxProviderUserIDLen {
		t.Fatal(r.UserID())
	}
	if err := r.ValidateAt(now); err != nil {
		t.Fatal(err)
	}
	mod := func(f func(*TokenRequest)) TokenRequest { x := r; f(&x); return x }
	bad := []TokenRequest{
		{}, // fails Validate
		mod(func(x *TokenRequest) {
			x.NotBefore = r.NotBefore.Add(6 * time.Second)
			x.Expires = x.NotBefore.Add(time.Minute)
		}),
		mod(func(x *TokenRequest) {
			x.NotBefore = r.NotBefore.Add(-3 * time.Minute)
			x.Expires = x.NotBefore.Add(time.Minute)
		}),
		mod(func(x *TokenRequest) {
			x.NotBefore = r.NotBefore.Add(-90 * time.Second)
			x.Expires = x.NotBefore.Add(time.Minute)
		}), // already expired
	}
	for i, b := range bad {
		if err := b.ValidateAt(now); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	// edge: exactly cap+skew ahead is fine
	edge := mod(func(x *TokenRequest) {
		x.NotBefore = r.NotBefore.Add(5 * time.Second)
		x.Expires = x.NotBefore.Add(119 * time.Second)
	})
	if err := edge.ValidateAt(now); err != nil {
		t.Fatal(err)
	}
}

func TestExpiryBound(t *testing.T) {
	now := time.Unix(1800000000, 0)
	if err := ValidateExpiryAt(now.Add(MaxRoomLifetime), now); err != nil {
		t.Fatal(err)
	}
	for _, e := range []time.Time{now, now.Add(MaxRoomLifetime + time.Second), now.Add(time.Hour + 1)} {
		if err := ValidateExpiryAt(e, now); !errors.Is(err, ErrInvalidProfile) {
			t.Fatal(e, err)
		}
	}
}

func TestAliases(t *testing.T) {
	const k32 = "0123456789abcdef0123456789abcdef"
	const roomA, roomB = "grpt-room-aaaaaaaaaaaa", "grpt-room-bbbbbbbbbbbb"
	key := NewSecret(k32)
	a, err := NewAlias(key, roomA, "subject-1")
	if err != nil || len(a.String()) != AliasLen || a.IsZero() {
		t.Fatal(a, err)
	}
	if again, _ := NewAlias(key, roomA, "subject-1"); again != a {
		t.Fatal("not deterministic")
	}
	for _, other := range []struct {
		k    Secret
		r, s string
	}{{NewSecret(k32 + "x"), roomA, "subject-1"}, {key, roomB, "subject-1"}, {key, roomA, "subject-2"}} {
		if b, _ := NewAlias(other.k, other.r, other.s); b == a {
			t.Fatal("collision", other)
		}
	}
	// review m3: short keys, invalid room names (including a NUL) and empty subjects are refused
	for _, c := range [][3]string{{"", roomA, "s"}, {k32[:31], roomA, "s"}, {k32, "", "s"}, {k32, "short", "s"},
		{k32, "grpt-room-aaaa\x00aaaaaaa", "s"}, {k32, roomA, ""}} {
		if _, err := NewAlias(NewSecret(c[0]), c[1], c[2]); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(c, err)
		}
	}
	if _, err := ParseAlias(a.String()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "short", aliasText + "x", "John Smith John Smith John Smi", "abcdefghijklmnopqrstuvwxyz01234!"} {
		if _, err := ParseAlias(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(bad, err)
		}
	}
	if !(Alias{}).IsZero() {
		t.Fatal("zero")
	}
}

// review m4: an Alias survives encoding/json and refuses malformed input.
func TestAliasTextRoundTrip(t *testing.T) {
	type holder struct {
		A Alias `json:"a"`
		Z Alias `json:"z"`
	}
	in := holder{A: testAlias(t)}
	b, err := json.Marshal(in)
	if err != nil || string(b) != `{"a":"`+aliasText+`","z":""}` {
		t.Fatal(string(b), err)
	}
	var out holder
	if err := json.Unmarshal(b, &out); err != nil || out != in {
		t.Fatal(out, err)
	}
	if err := json.Unmarshal([]byte(`{"a":"John Smith"}`), &out); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
}

func TestUserIDs(t *testing.T) {
	a := testAlias(t)
	id := UserID(a, 3)
	if len(id) > MaxProviderUserIDLen || MaxDeviceSlot > 99 || AliasLen+1+2 > MaxProviderUserIDLen {
		t.Fatal("sizes")
	}
	back, s, ok := SplitUserID(id)
	if !ok || back != a || s != 3 {
		t.Fatal(back, s, ok)
	}
	if _, s, ok := SplitUserID(UserID(a, MaxDeviceSlot)); !ok || s != MaxDeviceSlot {
		t.Fatal("max slot")
	}
	for _, bad := range []string{"", "-1", aliasText, aliasText + "-0", aliasText + "-100", aliasText + "-x", aliasText + "-01", aliasText + "-+1",
		aliasText + "--1", "short-1", aliasText + "x-1", aliasText + "-1 "} {
		if _, _, ok := SplitUserID(bad); ok {
			t.Fatal(bad)
		}
	}
}

func TestGroupRoomNames(t *testing.T) {
	mentor := regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)
	fixed := bytes.NewReader(bytes.Repeat([]byte{0xfb}, 60))
	l, err := GroupRoomName(ModeLive, fixed)
	if err != nil || !strings.HasPrefix(l, "grpl-") || len(l) != 45 || l != "grpl-"+strings.Repeat("-", 0)+l[5:] {
		t.Fatal(l, err)
	}
	tn, err := GroupRoomName(ModeTest, fixed)
	if err != nil || !strings.HasPrefix(tn, "grpt-") || len(tn) != 45 {
		t.Fatal(tn, err)
	}
	for i := 0; i < 200; i++ {
		mode := ModeLive
		if i%2 == 1 {
			mode = ModeTest
		}
		n, err := NewGroupRoomName(mode)
		if err != nil || !ValidRoomName(n) || mentor.MatchString(n) || len(n) != 45 {
			t.Fatal(n, err)
		}
		if m, ok := ParseGroupRoomName(n); !ok || m != mode {
			t.Fatal(n, m, ok)
		}
	}
	// a 32-char mentorship name is never a group name, and vice versa
	if _, ok := ParseGroupRoomName(strings.Repeat("a", 32)); ok {
		t.Fatal("mentor name parsed as group")
	}
	if _, ok := ParseGroupRoomName("grpx-" + strings.Repeat("a", 40)); ok {
		t.Fatal("bad prefix")
	}
	if _, ok := ParseGroupRoomName("grpl-" + strings.Repeat("a", 39)); ok {
		t.Fatal("short")
	}
	if _, err := GroupRoomName("other", fixed); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := GroupRoomName(ModeLive, io.LimitReader(fixed, 3)); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestOutcomeHelpers(t *testing.T) {
	if KindOf(errors.New("x")) != "" || StatusOf(errors.New("x")) != 0 {
		t.Fatal("foreign")
	}
	e := fmt.Errorf("w: %w", NewError(KindUnknownOutcome, "op", 503))
	if KindOf(e) != KindUnknownOutcome || StatusOf(e) != 503 || !UnknownOutcome(e) || DefinitelyNotApplied(e) {
		t.Fatal("unknown")
	}
	for _, k := range []Kind{KindNotFound, KindConflict, KindRateLimited, KindUnauthorised, KindInvalidProfile, KindInvalidRequest} {
		if !DefinitelyNotApplied(NewError(k, "", 0)) || UnknownOutcome(NewError(k, "", 0)) {
			t.Fatal(k)
		}
	}
	for _, k := range []Kind{KindMismatch, KindUnavailable} {
		if DefinitelyNotApplied(NewError(k, "", 0)) {
			t.Fatal(k)
		}
	}
}
