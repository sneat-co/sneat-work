package provider4meetingus

import (
	"context"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Live streaming bounds.
const (
	// MaxStreamDestinations bounds the RTMP destinations of one stream.
	MaxStreamDestinations = 3
	// MaxStreamURLLen bounds a destination URL (without its key).
	MaxStreamURLLen = 512
	// MaxStreamKeyLen bounds a destination stream key.
	MaxStreamKeyLen = 512
	// MaxStreamOverlayLen bounds the on-stream text overlay, in characters.
	MaxStreamOverlayLen = 120
	// StreamMarkPrefix is the on-stream mark before the channel handle. The
	// two spaces before "@" are deliberate.
	StreamMarkPrefix = "🎙️ AskStage.tv  @"
)

var streamChannelPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// StreamMark is the on-stream mark for a channel handle:
// "🎙️ AskStage.tv  @{channel}" (two spaces before "@").
func StreamMark(channel string) (string, error) {
	if !streamChannelPattern.MatchString(channel) {
		return "", NewError(KindInvalidRequest, "stream_mark", 0)
	}
	return StreamMarkPrefix + channel, nil
}

// StreamDestination is one RTMP output: the ingest URL and the stream key,
// passed through to the provider for one call. Both are secrets: they are
// never stored, never logged and never put into an error. Build it with
// NewStreamDestination at the request boundary and drop it after the call.
type StreamDestination struct {
	URL Secret // rtmp:// or rtmps:// ingest URL without the key
	Key Secret // the stream key
}

// NewStreamDestination wraps an ingest URL and a stream key.
func NewStreamDestination(ingestURL, key string) StreamDestination {
	return StreamDestination{URL: NewSecret(ingestURL), Key: NewSecret(key)}
}

// LogValue keeps both values out of log/slog output.
func (StreamDestination) LogValue() slog.Value { return slog.StringValue(redacted) }

// printableASCII reports a non-empty string of visible ASCII (no space, no control).
func printableASCII(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// Validate checks the destination: an rtmp/rtmps URL with a host, no user
// info, query or fragment, and a key of visible ASCII. The error never
// carries either value.
func (d StreamDestination) Validate() error {
	raw, key := d.URL.Reveal(), d.Key.Reveal()
	bad := NewError(KindInvalidRequest, "validate_stream_destination", 0)
	if !printableASCII(raw, MaxStreamURLLen) || !printableASCII(key, MaxStreamKeyLen) {
		return bad
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "rtmp" && u.Scheme != "rtmps") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.Contains(raw, "#") {
		return bad
	}
	return nil
}

// Target is the full RTMP target "{url}/{key}" the provider publishes to. It is
// a Secret: reveal it only into the provider request body.
func (d StreamDestination) Target() Secret {
	return NewSecret(strings.TrimRight(d.URL.Reveal(), "/") + "/" + d.Key.Reveal())
}

// StreamLayout is what the stream shows. OnAir lists the provider session ids
// (as returned by Transport.Presence) whose video and audio go on air; it is
// input only and never stored. Overlay is the optional on-stream text, for
// example StreamMark(channel); empty means no overlay.
type StreamLayout struct {
	OnAir   []string
	Overlay string
}

// Validate checks 1..MaxGroupConnections distinct session ids and a single-line
// overlay of at most MaxStreamOverlayLen characters.
func (l StreamLayout) Validate() error {
	bad := NewError(KindInvalidRequest, "validate_stream_layout", 0)
	if len(l.OnAir) == 0 || len(l.OnAir) > MaxGroupConnections {
		return bad
	}
	seen := make(map[string]bool, len(l.OnAir))
	for _, id := range l.OnAir {
		if !ValidOpaqueID(id) || seen[id] {
			return bad
		}
		seen[id] = true
	}
	if !utf8.ValidString(l.Overlay) || utf8.RuneCountInString(l.Overlay) > MaxStreamOverlayLen ||
		strings.IndexFunc(l.Overlay, unicode.IsControl) >= 0 {
		return bad
	}
	return nil
}

// StreamStart starts the room's live stream to the given destinations.
type StreamStart struct {
	Room         string
	Destinations []StreamDestination
	Layout       StreamLayout
}

// Validate checks the room name, 1..MaxStreamDestinations distinct valid
// destinations and the layout.
func (r StreamStart) Validate() error {
	bad := NewError(KindInvalidRequest, "validate_stream_start", 0)
	if !ValidRoomName(r.Room) || len(r.Destinations) == 0 || len(r.Destinations) > MaxStreamDestinations {
		return bad
	}
	seen := make(map[string]bool, len(r.Destinations))
	for _, d := range r.Destinations {
		if err := d.Validate(); err != nil {
			return err
		}
		t := d.Target().Reveal()
		if seen[t] {
			return bad
		}
		seen[t] = true
	}
	return r.Layout.Validate()
}

// LogValue logs only a safe summary: the room, how many destinations and
// on-air sessions, and whether an overlay is set.
func (r StreamStart) LogValue() slog.Value {
	return slog.GroupValue(slog.String("room", r.Room), slog.Int("destinations", len(r.Destinations)),
		slog.Int("on_air", len(r.Layout.OnAir)), slog.Bool("overlay", r.Layout.Overlay != ""))
}

// StreamUpdate changes what a running stream shows (on-air sessions and
// overlay). Destinations cannot be changed by an update: stop and start again.
type StreamUpdate struct {
	Room   string
	Layout StreamLayout
}

// Validate checks the room name and the layout.
func (r StreamUpdate) Validate() error {
	if !ValidRoomName(r.Room) {
		return NewError(KindInvalidRequest, "validate_stream_update", 0)
	}
	return r.Layout.Validate()
}

// LiveStreamer is the provider-neutral live streaming port: the provider
// composes the room and publishes it to RTMP destinations. Nothing it is
// given is stored by the port or its implementations.
//
// Errors are *Error. Besides the Transport kinds:
//   - KindStreamingNotAllowed: the provider account cannot live stream
//     (plan or feature not enabled); nothing changed.
//   - KindBadStreamKey and KindDestinationDropped: reported ASYNCHRONOUSLY by
//     the provider (a start is accepted before any RTMP connection is made),
//     so implementations surface them from provider events, not from Start.
//   - KindNotFound: the room is absent or hosts no call.
//
// A provider acceptance means "sent", not "live": confirmation also arrives
// as a provider event.
type LiveStreamer interface {
	StartStream(ctx context.Context, req StreamStart) error
	UpdateStream(ctx context.Context, req StreamUpdate) error
	// StopStream stops the room's stream. A room with no call or no stream
	// is success. It is idempotent in effect: callers may always retry it, and
	// should on KindUnknownOutcome.
	StopStream(ctx context.Context, room string) error
}
