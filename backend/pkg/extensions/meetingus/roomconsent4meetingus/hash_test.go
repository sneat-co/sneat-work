package roomconsent4meetingus

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

type hashVectors struct {
	Scheme  string `json:"scheme"`
	Vectors []struct {
		Name      string         `json:"name"`
		WordingID string         `json:"wordingId"`
		Locale    string         `json:"locale"`
		Version   int            `json:"version"`
		Kind      string         `json:"kind"`
		Facts     map[string]any `json:"facts"`
		// TextDigest and Occurrence (a call prompt's) are optional inputs.
		TextDigest string `json:"textDigest"`
		Occurrence *struct {
			ID       string `json:"id"`
			Revision string `json:"revision"`
			Start    string `json:"start"`
		} `json:"occurrence"`
		Canonical string `json:"canonical"`
		Hash      string `json:"hash"`
	} `json:"vectors"`
}

// Golden vectors (cross-checked with node's JSON.stringify when written).
func TestHashVectors(t *testing.T) {
	b, err := os.ReadFile("testdata/disclosure-hash-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var hv hashVectors
	if err := json.Unmarshal(b, &hv); err != nil || hv.Scheme != Scheme || len(hv.Vectors) != 7 {
		t.Fatal(hv.Scheme, len(hv.Vectors), err)
	}
	for _, v := range hv.Vectors {
		in := CanonicalInput{WordingID: v.WordingID, Locale: v.Locale, Version: v.Version, Kind: c.SessionKind(v.Kind), Facts: v.Facts, TextDigest: v.TextDigest}
		if o := v.Occurrence; o != nil {
			start, err := time.Parse(time.RFC3339Nano, o.Start)
			if err != nil {
				t.Fatal(err)
			}
			in.Occurrence = &Occurrence{ID: o.ID, Revision: o.Revision, Start: start}
		}
		can, facts, err := CanonicalOf(in)
		if err != nil || can != v.Canonical || Hash(can) != v.Hash || !strings.Contains(can, `"facts":`+facts+`,`) {
			t.Errorf("%s:\n got %s %s %v\nwant %s %s", v.Name, can, Hash(can), err, v.Canonical, v.Hash)
		}
	}
}

func TestHashProperties(t *testing.T) {
	h := func(f map[string]any) string {
		t.Helper()
		can, _, err := Canonical("w", "en", 1, c.SessionGroup, f)
		if err != nil {
			t.Fatal(err)
		}
		return Hash(can)
	}
	if h(map[string]any{"a": "é"}) != h(map[string]any{"a": "e\u0301"}) {
		t.Fatal("NFC: composed and decomposed must hash alike")
	}
	if h(map[string]any{"a": 1, "b": 2}) != h(map[string]any{"b": 2, "a": 1}) {
		t.Fatal("key order")
	}
	if h(map[string]any{"a": 1}) != h(map[string]any{"a": int64(1)}) || h(map[string]any{"a": 1}) != h(map[string]any{"a": float64(1)}) {
		t.Fatal("integer kinds")
	}
	if h(nil) != h(map[string]any{}) {
		t.Fatal("nil facts are empty facts")
	}
	if h(map[string]any{"a": true}) == h(map[string]any{"a": "true"}) || h(map[string]any{"a": 1}) == h(map[string]any{"a": "1"}) {
		t.Fatal("types must differ")
	}
	base, _, _ := Canonical("w", "en", 1, c.SessionGroup, nil)
	for _, other := range []func() (string, string, error){
		func() (string, string, error) { return Canonical("w2", "en", 1, c.SessionGroup, nil) },
		func() (string, string, error) { return Canonical("w", "de", 1, c.SessionGroup, nil) },
		func() (string, string, error) { return Canonical("w", "en", 2, c.SessionGroup, nil) },
		func() (string, string, error) { return Canonical("w", "en", 1, c.SessionOneToOne, nil) },
	} {
		if can, _, err := other(); err != nil || Hash(can) == Hash(base) {
			t.Fatal("every identity field is hashed", can, err)
		}
	}
	// every control character is escaped
	can, _, _ := Canonical("w", "en", 1, c.SessionGroup, map[string]any{"a": "\b\f\r\x00"})
	if !strings.Contains(can, `"a":"\b\f\r\u0000"`) {
		t.Fatal(can)
	}
}

func TestCanonicalRefusals(t *testing.T) {
	many := map[string]any{}
	for i := range MaxFacts + 1 {
		many[strings.Repeat("k", i+1)] = true
	}
	for name, tc := range map[string]struct {
		w, l string
		v    int
		k    c.SessionKind
		f    map[string]any
	}{
		"wording":           {"a b", "en", 1, c.SessionGroup, nil},
		"wording too long":  {strings.Repeat("w", 65), "en", 1, c.SessionGroup, nil},
		"locale":            {"w", "english", 1, c.SessionGroup, nil},
		"locale not normal": {"w", "EN", 1, c.SessionGroup, nil},
		"version 0":         {"w", "en", 0, c.SessionGroup, nil},
		"version too high":  {"w", "en", math.MaxInt32 + 1, c.SessionGroup, nil},
		"kind":              {"w", "en", 1, "group_series", nil},
		"too many facts":    {"w", "en", 1, c.SessionGroup, many},
		"fact key":          {"w", "en", 1, c.SessionGroup, map[string]any{"a-b": 1}},
		"fact type":         {"w", "en", 1, c.SessionGroup, map[string]any{"a": []string{"x"}}},
		"fraction":          {"w", "en", 1, c.SessionGroup, map[string]any{"a": 1.5}},
		"unsafe float":      {"w", "en", 1, c.SessionGroup, map[string]any{"a": float64(1 << 54)}},
		"unsafe int":        {"w", "en", 1, c.SessionGroup, map[string]any{"a": int64(1 << 53)}},
		"unsafe negative":   {"w", "en", 1, c.SessionGroup, map[string]any{"a": -(1 << 53)}},
		"not utf-8":         {"w", "en", 1, c.SessionGroup, map[string]any{"a": "\xff"}},
		"too long":          {"w", "en", 1, c.SessionGroup, map[string]any{"a": strings.Repeat("x", MaxFactBytes+1)}},
		"oneToOne vs kind":  {"w", "en", 1, c.SessionGroup, map[string]any{"oneToOne": true}},
		"oneToOne not bool": {"w", "en", 1, c.SessionOneToOne, map[string]any{"oneToOne": "true"}},
	} {
		if _, _, err := Canonical(tc.w, tc.l, tc.v, tc.k, tc.f); !errors.Is(err, ErrInvalidDisclosure) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNormalizeLocale(t *testing.T) {
	for in, want := range map[string]string{"EN": "en", "de_AT": "de-at", "zh-Hant-TW": "zh-hant-tw"} {
		if got, ok := NormalizeLocale(in); !ok || got != want {
			t.Error(in, got, ok)
		}
	}
	for _, bad := range []string{"", "e", "english", "en-", "en--us", strings.Repeat("a", 36)} {
		if _, ok := NormalizeLocale(bad); ok {
			t.Error(bad)
		}
	}
}

func TestValidateDisclosure(t *testing.T) {
	d := baseDisclosure()
	d.Locales = []string{"EN", "de", "en"} // normalised, deduplicated, in order
	cur, err := validate(d, c.SessionGroup, testOcc)
	if err != nil || len(cur.locales) != 2 || cur.locales[0] != "en" || cur.byLocale["en"] == cur.byLocale["de"] {
		t.Fatal(cur, err)
	}
	for name, mod := range map[string]func(*c.ConsentDisclosure){
		"kind vs schedule": func(d *c.ConsentDisclosure) { d.Kind = c.SessionOneToOne; d.Facts["oneToOne"] = true },
		"no locales":       func(d *c.ConsentDisclosure) { d.Locales = nil },
		"too many locales": func(d *c.ConsentDisclosure) { d.Locales = strings.Split(strings.Repeat("en,", MaxLocales+1), ",") },
		"bad locale":       func(d *c.ConsentDisclosure) { d.Locales = []string{"en", "x"} },
		"bad facts":        func(d *c.ConsentDisclosure) { d.Facts["x y"] = 1 },
	} {
		d := baseDisclosure()
		mod(&d)
		if _, err := validate(d, c.SessionGroup, testOcc); !errors.Is(err, ErrInvalidDisclosure) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

var testOcc = Occurrence{ID: meetingID, Revision: "rev1", Start: tStart}
