package provider4meetingus

import (
	"fmt"
	"io"
	"log/slog"
	"time"
)

const redacted = "[redacted]"

// Secret holds a credential value and redacts itself in every formatting,
// marshaling and logging path. Reveal is the single explicit way out.
//
// The value sits behind a pointer: fmt cannot call Format/String on a Secret
// held in an UNEXPORTED field of another struct and prints that field by
// reflection instead, which then shows only a pointer address, never the value.
type Secret struct{ value *string }

// NewSecret wraps a secret value.
func NewSecret(value string) Secret { return Secret{value: &value} }

// Reveal returns the raw value ("" for a zero Secret). Call it only at the point of use.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// String implements fmt.Stringer.
func (Secret) String() string { return redacted }

// GoString implements fmt.GoStringer.
func (Secret) GoString() string { return redacted }

// Format redacts every fmt verb, including %+v, %#v, %x and %q.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// MarshalJSON never emits the value.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText never emits the value.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// LogValue keeps the value out of log/slog output.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// Credential is a short-lived room entry token. Reveal it only into an
// authenticated no-store response for the client SDK; never into a URL, log,
// error or storage.
type Credential struct {
	Secret
	expiresAt time.Time
}

// NewCredential wraps a provider-issued entry token whose expiry is unknown.
func NewCredential(token string) Credential { return Credential{Secret: NewSecret(token)} }

// NewIssuedCredential wraps a provider-issued entry token together with the
// expiry the provider actually issued (read from the token, not assumed).
func NewIssuedCredential(token string, expiresAt time.Time) Credential {
	return Credential{Secret: NewSecret(token), expiresAt: expiresAt.UTC()}
}

// ExpiresAt is the provider-issued expiry, or the zero time when unknown.
// It is not secret.
func (c Credential) ExpiresAt() time.Time { return c.expiresAt }
