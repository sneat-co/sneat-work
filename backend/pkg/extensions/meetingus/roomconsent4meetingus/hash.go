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
	"time"
	"unicode/utf8"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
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
	digestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// NormalizeLocale is the room's form of a BCP 47 tag: lower case, "_" read
// as "-". ok is false for anything that is not a plain tag.
func NormalizeLocale(s string) (string, bool) {
	l := strings.ReplaceAll(strings.ToLower(s), "_", "-")
	return l, len(l) <= 35 && localePattern.MatchString(l)
}

// OccurrenceTime is the wire and hash layout of an occurrence start: RFC
// 3339, UTC, microseconds (consent4meetingus.Normalize's precision).
const OccurrenceTime = "2006-01-02T15:04:05.000000Z"

// maxRevisionLen bounds an occurrence revision (room4meetingus's bound).
const maxRevisionLen = 128

// Occurrence is one call as a consent prompt names it: its id (the meeting
// id), its revision (the schedule's OccurrenceRevision, which changes on
// every move: a call moved and moved back is a new prompt, PR 81 round 2)
// and its scheduled start.
type Occurrence struct {
	ID       string
	Revision string
	Start    time.Time
}

// startString is the start in OccurrenceTime.
func (o Occurrence) startString() string { return consent.Normalize(o.Start).Format(OccurrenceTime) }

// CanonicalInput is one prompt's disclosure: the wording in one locale and
// the facts it states, plus what else the shown text depends on.
type CanonicalInput struct {
	WordingID string
	Locale    string
	Version   int
	Kind      c.SessionKind
	Facts     map[string]any
	// TextDigest is the product's digest of the rendered wording text in
	// this locale (optional, recommended: 64 lower-case hex characters).
	// With it a text edit changes the hash even when the product forgets to
	// bump the version (PR 81 product-owner item 1).
	TextDigest string
	// Occurrence is the call a call-scoped prompt names ("the call on
	// [date, time]"; nil for a series prompt, which names no one call).
	Occurrence *Occurrence
}

// Canonical is CanonicalOf for a series prompt without a text digest.
func Canonical(wordingID, locale string, version int, kind c.SessionKind, facts map[string]any) (canonical, factsJSON string, err error) {
	return CanonicalOf(CanonicalInput{WordingID: wordingID, Locale: locale, Version: version, Kind: kind, Facts: facts})
}

// CanonicalOf is the canonical encoding of one prompt's disclosure: a JSON
// object with the keys facts, kind, locale, occurrence (call prompts only:
// {"id", "revision", "start"} with the start in OccurrenceTime), scheme, textDigest
// (only when given), version and wordingId; every object's keys in byte
// order, no whitespace; strings NFC-normalised and escaped as
// JSON.stringify does (", \, \b, \f, \n, \r, \t, other controls as \u00xx
// in lower-case hex, nothing else escaped); integers in decimal; true and
// false. facts is the canonical facts object alone (it is stored with each
// consent event).
//
// The SHA-256 of the canonical encoding, in lower-case hex, is the
// disclosure's hash (Hash). A client can recompute it with
// JSON.stringify over the same object with sorted keys, after String
// normalize("NFC").
func CanonicalOf(in CanonicalInput) (canonical, factsJSON string, err error) {
	if !wordingPattern.MatchString(in.WordingID) || len(in.WordingID) > maxWordingLen {
		return "", "", fmt.Errorf("%w: wording id %q", ErrInvalidDisclosure, in.WordingID)
	}
	loc, ok := NormalizeLocale(in.Locale)
	if !ok || loc != in.Locale {
		return "", "", fmt.Errorf("%w: locale %q", ErrInvalidDisclosure, in.Locale)
	}
	if in.Version < 1 || in.Version > maxVersion {
		return "", "", fmt.Errorf("%w: version %d", ErrInvalidDisclosure, in.Version)
	}
	if in.Kind != c.SessionGroup && in.Kind != c.SessionOneToOne {
		return "", "", fmt.Errorf("%w: kind %q", ErrInvalidDisclosure, in.Kind)
	}
	if in.TextDigest != "" && !digestPattern.MatchString(in.TextDigest) {
		return "", "", fmt.Errorf("%w: text digest %q", ErrInvalidDisclosure, in.TextDigest)
	}
	if o := in.Occurrence; o != nil && (!room4meetingus.ValidID(o.ID) || o.Revision == "" || len(o.Revision) > maxRevisionLen || o.Start.IsZero()) {
		return "", "", fmt.Errorf("%w: occurrence %+v", ErrInvalidDisclosure, *o)
	}
	if factsJSON, err = canonicalFacts(in.Facts, in.Kind); err != nil {
		return "", "", err
	}
	var b strings.Builder
	b.WriteString(`{"facts":`)
	b.WriteString(factsJSON)
	b.WriteString(`,"kind":`)
	writeString(&b, string(in.Kind))
	b.WriteString(`,"locale":`)
	writeString(&b, in.Locale)
	if o := in.Occurrence; o != nil {
		b.WriteString(`,"occurrence":{"id":`)
		writeString(&b, o.ID)
		b.WriteString(`,"revision":`)
		writeString(&b, o.Revision)
		b.WriteString(`,"start":`)
		writeString(&b, o.startString())
		b.WriteString(`}`)
	}
	b.WriteString(`,"scheme":`)
	writeString(&b, Scheme)
	if in.TextDigest != "" {
		b.WriteString(`,"textDigest":`)
		writeString(&b, in.TextDigest)
	}
	b.WriteString(`,"version":`)
	b.WriteString(strconv.Itoa(in.Version))
	b.WriteString(`,"wordingId":`)
	writeString(&b, in.WordingID)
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
