package roomconsent4meetingus

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"golang.org/x/text/unicode/norm"
)

// Scheme names the canonical disclosure encoding the hash covers. Changing
// the encoding needs a new scheme (and so a new hash for every disclosure).
const Scheme = "meetingus.consent-disclosure.v1"

// Bounds of a disclosure (contract4meetingus.ConsentDisclosure).
const (
	MaxLocales    = 16
	MaxFacts      = 32
	MaxFactBytes  = 1024
	maxSafeInt    = 1<<53 - 1
	maxVersion    = math.MaxInt32
	maxWordingLen = 64
)

var (
	// ErrInvalidDisclosure: the product's disclosure breaks a rule of
	// ConsentDisclosure. Nothing can be asked for, given or counted.
	ErrInvalidDisclosure = errors.New("roomconsent4meetingus: invalid disclosure")

	wordingPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	localePattern  = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{1,8}){0,4}$`)
	factKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
)

// NormalizeLocale is the room's form of a BCP 47 tag: lower case, "_" read
// as "-". ok is false for anything that is not a plain tag.
func NormalizeLocale(s string) (string, bool) {
	l := strings.ReplaceAll(strings.ToLower(s), "_", "-")
	return l, len(l) <= 35 && localePattern.MatchString(l)
}

// Canonical is the canonical encoding of one locale of a disclosure: a JSON
// object with the keys facts, kind, locale, scheme, version and wordingId,
// every object's keys in byte order, no whitespace; strings NFC-normalised
// and escaped as JSON.stringify does (", \, \b, \f, \n, \r, \t, other
// controls as \u00xx in lower-case hex, nothing else escaped); integers in
// decimal; true and false. facts is the canonical facts object alone (it is
// stored with each consent event).
//
// The SHA-256 of the canonical encoding, in lower-case hex, is the
// disclosure's hash (Hash). A client can recompute it with
// JSON.stringify over the same object with sorted keys, after String
// normalize("NFC").
func Canonical(wordingID, locale string, version int, kind c.SessionKind, facts map[string]any) (canonical, factsJSON string, err error) {
	if !wordingPattern.MatchString(wordingID) || len(wordingID) > maxWordingLen {
		return "", "", fmt.Errorf("%w: wording id %q", ErrInvalidDisclosure, wordingID)
	}
	loc, ok := NormalizeLocale(locale)
	if !ok || loc != locale {
		return "", "", fmt.Errorf("%w: locale %q", ErrInvalidDisclosure, locale)
	}
	if version < 1 || version > maxVersion {
		return "", "", fmt.Errorf("%w: version %d", ErrInvalidDisclosure, version)
	}
	if kind != c.SessionGroup && kind != c.SessionOneToOne {
		return "", "", fmt.Errorf("%w: kind %q", ErrInvalidDisclosure, kind)
	}
	if factsJSON, err = canonicalFacts(facts, kind); err != nil {
		return "", "", err
	}
	var b strings.Builder
	b.WriteString(`{"facts":`)
	b.WriteString(factsJSON)
	b.WriteString(`,"kind":`)
	writeString(&b, string(kind))
	b.WriteString(`,"locale":`)
	writeString(&b, locale)
	b.WriteString(`,"scheme":`)
	writeString(&b, Scheme)
	b.WriteString(`,"version":`)
	b.WriteString(strconv.Itoa(version))
	b.WriteString(`,"wordingId":`)
	writeString(&b, wordingID)
	b.WriteString(`}`)
	return b.String(), factsJSON, nil
}

// Hash is the SHA-256, in lower-case hex, of a canonical encoding.
func Hash(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

func canonicalFacts(facts map[string]any, kind c.SessionKind) (string, error) {
	if len(facts) > MaxFacts {
		return "", fmt.Errorf("%w: %d facts", ErrInvalidDisclosure, len(facts))
	}
	keys := make([]string, 0, len(facts))
	for k := range facts {
		if !factKeyPattern.MatchString(k) {
			return "", fmt.Errorf("%w: fact key %q", ErrInvalidDisclosure, k)
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		writeString(&b, k)
		b.WriteByte(':')
		if err := writeValue(&b, k, facts[k]); err != nil {
			return "", err
		}
	}
	b.WriteByte('}')
	// the wording's one-to-one sentences must agree with the kind (the UI
	// refuses a disclosure where they do not)
	if v, ok := facts["oneToOne"]; ok && v != (kind == c.SessionOneToOne) {
		return "", fmt.Errorf("%w: oneToOne %v for kind %s", ErrInvalidDisclosure, v, kind)
	}
	return b.String(), nil
}

func writeValue(b *strings.Builder, k string, v any) error {
	switch x := v.(type) {
	case string:
		if !utf8.ValidString(x) {
			return fmt.Errorf("%w: fact %s is not UTF-8", ErrInvalidDisclosure, k)
		}
		if s := norm.NFC.String(x); len(s) <= MaxFactBytes {
			writeString(b, s)
			return nil
		}
		return fmt.Errorf("%w: fact %s is longer than %d bytes", ErrInvalidDisclosure, k, MaxFactBytes)
	case bool:
		b.WriteString(strconv.FormatBool(x))
		return nil
	case int:
		return writeInt(b, k, int64(x))
	case int64:
		return writeInt(b, k, x)
	case float64: // a fact decoded from JSON: only an exact integer
		if x == math.Trunc(x) && math.Abs(x) <= maxSafeInt {
			return writeInt(b, k, int64(x))
		}
	}
	return fmt.Errorf("%w: fact %s has an unsupported value %T(%v)", ErrInvalidDisclosure, k, v, v)
}

func writeInt(b *strings.Builder, k string, x int64) error {
	if x > maxSafeInt || x < -maxSafeInt {
		return fmt.Errorf("%w: fact %s is out of the safe integer range", ErrInvalidDisclosure, k)
	}
	b.WriteString(strconv.FormatInt(x, 10))
	return nil
}

const hexDigits = "0123456789abcdef"

// writeString writes s NFC-normalised as a JSON string, escaped exactly as
// JSON.stringify escapes it (s is valid UTF-8: every caller checked it or
// built it from a pattern).
func writeString(b *strings.Builder, s string) {
	s = norm.NFC.String(s)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if ch < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hexDigits[ch>>4])
				b.WriteByte(hexDigits[ch&0xf])
			} else {
				b.WriteByte(ch)
			}
		}
	}
	b.WriteByte('"')
}
