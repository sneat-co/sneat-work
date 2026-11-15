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

const (
	streamRoom   = "grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD"
	streamURL    = "rtmps://live.example.test:443/app/path-secret-9f3"
	streamKey    = "key-7Hq2-PRIVATE-x9"
	streamURLSec = "path-secret-9f3"
)

func dest() StreamDestination { return NewStreamDestination(streamURL, streamKey) }

func validStart() StreamStart {
	return StreamStart{Room: streamRoom, Destinations: []StreamDestination{dest()},
		Layout: StreamLayout{OnAir: []string{"sess-1", "sess-2"}, Overlay: "🎙️ AskStage.tv  @chan"}}
}

func assertNoStreamSecret(t *testing.T, label, got string) {
	t.Helper()
	for _, s := range []string{streamKey, streamURLSec, "live.example.test"} {
		if strings.Contains(got, s) {
			t.Fatalf("%s leaked %q: %s", label, s, got)
		}
	}
}

func TestStreamMarkExact(t *testing.T) {
	got, err := StreamMark("chan_1.x")
	if err != nil || got != "🎙️ AskStage.tv  @chan_1.x" {
		t.Fatalf("%q %v", got, err)
	}
	if !strings.Contains(got, "tv  @") || strings.Contains(got, "tv   @") {
		t.Fatal("exactly two spaces before @")
	}
	if err := (StreamLayout{OnAir: []string{"s"}, Overlay: got}).Validate(); err != nil {
		t.Fatalf("mark must be a valid overlay: %v", err)
	}
	for _, bad := range []string{"", "a b", "@x", strings.Repeat("a", 65), "ä"} {
		if _, err := StreamMark(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestStreamDestinationValidate(t *testing.T) {
	if err := dest().Validate(); err != nil {
		t.Fatal(err)
	}
	if got := dest().Target().Reveal(); got != streamURL+"/"+streamKey {
		t.Fatalf("target %q", got)
	}
	if got := NewStreamDestination("rtmp://h.test/app/", "k").Target().Reveal(); got != "rtmp://h.test/app/k" {
		t.Fatalf("trailing slash: %q", got)
	}
	for _, ok := range []string{"rtmp://h.test", "rtmps://h.test/app"} {
		if err := NewStreamDestination(ok, "k?x=1&y=2").Validate(); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	bad := []StreamDestination{
		NewStreamDestination("", streamKey),
		NewStreamDestination("http://h.test/app", streamKey),
		NewStreamDestination("rtmp:///app", streamKey),
		NewStreamDestination("rtmp://u:p@h.test/app", streamKey),
		NewStreamDestination("rtmp://h.test/app?x=1", streamKey),
		NewStreamDestination("rtmp://h.test/app#f", streamKey),
		NewStreamDestination("rtmp://h.test/a pp", streamKey),
		NewStreamDestination("rtmp://h.test/%zz", streamKey),
		NewStreamDestination(streamURL, ""),
		NewStreamDestination(streamURL, "a b"),
		NewStreamDestination(streamURL, "a\x7f"),
		NewStreamDestination(streamURL, "ключ"),
		NewStreamDestination(streamURL, strings.Repeat("k", MaxStreamKeyLen+1)),
		NewStreamDestination("rtmp://h.test/"+strings.Repeat("p", MaxStreamURLLen), streamKey),
		// delimiter cases (Astra review of #87, item 6; Claude m3)
		NewStreamDestination("rtmps://h.test/app?", streamKey), // key would land in the query
		NewStreamDestination(streamURL, "#frag"),
		NewStreamDestination(streamURL, "k#f"),
		NewStreamDestination(streamURL, "/k"),
		NewStreamDestination(streamURL, "a%zz"), // the assembled target does not parse
		NewStreamDestination("rtmp://h.test:99999/app", streamKey),
	}
	for i, d := range bad {
		err := d.Validate()
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("bad[%d] accepted", i)
		}
		assertNoStreamSecret(t, "validate error", err.Error())
	}
}

func TestStreamLayoutValidate(t *testing.T) {
	ok := []StreamLayout{
		{OnAir: []string{"a"}},
		{OnAir: []string{"a"}, Overlay: strings.Repeat("ä", MaxStreamOverlayLen)},
	}
	for i, l := range ok {
		if err := l.Validate(); err != nil {
			t.Fatalf("ok[%d]: %v", i, err)
		}
	}
	many := make([]string, MaxGroupConnections+1)
	for i := range many {
		many[i] = fmt.Sprintf("s%d", i)
	}
	bad := []StreamLayout{
		{},
		{OnAir: many},
		{OnAir: []string{"a", "a"}},
		{OnAir: []string{"a/b"}},
		{OnAir: []string{"a"}, Overlay: strings.Repeat("ä", MaxStreamOverlayLen+1)},
		{OnAir: []string{"a"}, Overlay: "line\nbreak"},
		{OnAir: []string{"a"}, Overlay: "\xff"},
		{OnAir: []string{"a"}, Overlay: "line\u2028sep"},
		{OnAir: []string{"a"}, Overlay: "para\u2029sep"},
	}
	for i, l := range bad {
		if err := l.Validate(); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("bad[%d] accepted", i)
		}
	}
}

func TestStreamStartAndUpdateValidate(t *testing.T) {
	if err := validStart().Validate(); err != nil {
		t.Fatal(err)
	}
	r := validStart()
	r.Room = "bad"
	if !errors.Is(r.Validate(), ErrInvalidRequest) {
		t.Fatal("room")
	}
	r = validStart()
	r.Destinations = nil
	if !errors.Is(r.Validate(), ErrInvalidRequest) {
		t.Fatal("no destinations")
	}
	r.Destinations = make([]StreamDestination, MaxStreamDestinations+1)
	for i := range r.Destinations {
		r.Destinations[i] = NewStreamDestination(fmt.Sprintf("rtmp://h%d.test/app", i), streamKey)
	}
	if !errors.Is(r.Validate(), ErrInvalidRequest) {
		t.Fatal("too many destinations")
	}
	r.Destinations = []StreamDestination{dest(), dest()}
	if !errors.Is(r.Validate(), ErrInvalidRequest) {
		t.Fatal("duplicate destination")
	}
	r.Destinations = []StreamDestination{NewStreamDestination("ftp://x", "k")}
	if !errors.Is(r.Validate(), ErrInvalidRequest) {
		t.Fatal("bad destination")
	}
	r = validStart()
	r.Layout = StreamLayout{}
	if !errors.Is(r.Validate(), ErrInvalidRequest) {
		t.Fatal("layout")
	}
	r = validStart()
	if r.EffectiveMaxDuration() != DefaultStreamMaxDuration {
		t.Fatal("default max duration")
	}
	for _, d := range []time.Duration{MinStreamMaxDuration, 10 * time.Minute, MaxStreamMaxDuration} {
		r.MaxDuration = d
		if err := r.Validate(); err != nil || r.EffectiveMaxDuration() != d {
			t.Fatalf("max duration %v: %v", d, err)
		}
	}
	for _, d := range []time.Duration{-time.Second, MinStreamMaxDuration - time.Second, MaxStreamMaxDuration + time.Second, 10*time.Minute + time.Millisecond} {
		r.MaxDuration = d
		if !errors.Is(r.Validate(), ErrInvalidRequest) {
			t.Fatalf("max duration %v accepted", d)
		}
	}
	u := StreamUpdate{Room: streamRoom, Layout: validStart().Layout}
	if err := u.Validate(); err != nil {
		t.Fatal(err)
	}
	u.Room = ""
	if !errors.Is(u.Validate(), ErrInvalidRequest) {
		t.Fatal("update room")
	}
	u = StreamUpdate{Room: streamRoom}
	if !errors.Is(u.Validate(), ErrInvalidRequest) {
		t.Fatal("update layout")
	}
}

// TestStreamRequestNeverRevealsSecrets proves every formatting, marshalling and
// logging path of a start request redacts the destination URL and key.
func TestStreamRequestNeverRevealsSecrets(t *testing.T) {
	r := validStart()
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		assertNoStreamSecret(t, verb, fmt.Sprintf(verb, r))
		assertNoStreamSecret(t, verb+" dest", fmt.Sprintf(verb, r.Destinations[0]))
	}
	j, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	assertNoStreamSecret(t, "json", string(j))
	var buf bytes.Buffer
	for _, h := range []slog.Handler{slog.NewJSONHandler(&buf, nil), slog.NewTextHandler(&buf, nil)} {
		slog.New(h).Info("start", "req", r, "dest", r.Destinations[0], "dests", r.Destinations)
	}
	out := buf.String()
	assertNoStreamSecret(t, "slog", out)
	if !strings.Contains(out, streamRoom) || !strings.Contains(out, `"destinations":1`) || !strings.Contains(out, `"on_air":2`) ||
		!strings.Contains(out, `"overlay":true`) {
		t.Fatalf("log should carry the safe summary: %s", out)
	}
}

func TestStreamErrorKinds(t *testing.T) {
	for _, c := range []struct {
		err      *Error
		sentinel error
		notApp   bool
	}{
		{NewError(KindStreamingNotAllowed, "op", 403), ErrStreamingNotAllowed, true},
		{NewError(KindBadStreamKey, "op", 0), ErrBadStreamKey, false},
		{NewError(KindDestinationDropped, "op", 0), ErrDestinationDropped, false},
		{NewError(KindStreamFailed, "op", 0), ErrStreamFailed, false},
		{NewError(KindStreamUpdateRejected, "op", 0), ErrStreamUpdateRejected, false},
	} {
		if !errors.Is(c.err, c.sentinel) || DefinitelyNotApplied(c.err) != c.notApp || UnknownOutcome(c.err) {
			t.Fatalf("%s", c.err.Kind)
		}
	}
}

type holdsDest struct{ d StreamDestination }
type holdsDests struct{ ds []StreamDestination }
type holdsSecret struct{ s Secret }

// TestSecretsRedactedInUnexportedFields: fmt cannot call Format through an
// unexported field, so the stored value itself must be opaque to
// reflection-based printing (review of #87, B1).
func TestSecretsRedactedInUnexportedFields(t *testing.T) {
	d := dest()
	vals := []any{holdsDest{d}, holdsDests{[]StreamDestination{d}}, holdsSecret{d.Key}, &holdsDest{d}}
	for _, v := range vals {
		for _, verb := range []string{"%v", "%+v", "%#v"} {
			assertNoStreamSecret(t, verb, fmt.Sprintf(verb, v))
		}
	}
	var buf bytes.Buffer
	for _, h := range []slog.Handler{slog.NewJSONHandler(&buf, nil), slog.NewTextHandler(&buf, nil)} {
		slog.New(h).Info("held", "a", vals[0], "b", vals[1], "c", vals[2], "d", vals[3])
	}
	assertNoStreamSecret(t, "slog", buf.String())
	if d.Key.Reveal() != streamKey || (Secret{}).Reveal() != "" {
		t.Fatal("reveal must still work, and a zero Secret reveals empty")
	}
}
