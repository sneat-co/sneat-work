package provider4meetingus

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const tokenValue = "s3cr3t-token-value"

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
	for _, s := range []*Error{ErrNotFound, ErrConflict, ErrRateLimited, ErrUnauthorised, ErrUnavailable, ErrInvalidProfile, ErrInvalidRequest, ErrMismatch} {
		if !errors.Is(NewError(s.Kind, "", 0), s) {
			t.Fatal(s.Kind)
		}
	}
}

func TestProfile(t *testing.T) {
	exp := time.Unix(1800003600, 0)
	p := GroupProfile(exp)
	if err := p.Validate(); err != nil || p.MaxConnections != 12 || !p.Private || !p.EjectAtExpiry || p.RecordingEnabled || p.EnforceUniqueUserIDs {
		t.Fatal(err, p)
	}
	bad := []func(*RoomProfile){
		func(p *RoomProfile) { p.Private = false },
		func(p *RoomProfile) { p.MaxConnections = 0 },
		func(p *RoomProfile) { p.MaxConnections = 13 },
		func(p *RoomProfile) { p.ExpiresAt = time.Time{} },
		func(p *RoomProfile) { p.ExpiresAt = time.Unix(1800003600, 5) },
		func(p *RoomProfile) { p.EjectAtExpiry = false },
		func(p *RoomProfile) { p.RecordingEnabled = true },
		func(p *RoomProfile) { p.EnforceUniqueUserIDs = true },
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
	ok := TokenRequest{Room: "opaque-room-00000001", Alias: "alias_1", NotBefore: nbf, Expires: nbf.Add(2 * time.Minute)}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []func(*TokenRequest){
		func(r *TokenRequest) { r.Room = "short" },
		func(r *TokenRequest) { r.Alias = "bad alias" },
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
	if !ValidRoomName("opaque-room-00000001") || ValidRoomName("../x") || !ValidAlias("a") || ValidAlias("") {
		t.Fatal("names")
	}
}
