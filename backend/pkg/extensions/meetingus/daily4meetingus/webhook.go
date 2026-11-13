package daily4meetingus

// Daily webhook verification and parsing. PROVISIONAL: the signing scheme
// (headers, "timestamp.compact-json" HMAC-SHA256 with a base64 secret) and the
// envelope fields are seeded from the frozen daily4commitius webhook and
// Daily's public documentation as remembered, NOT from live captures (see
// testdata/README.md, questions 25-33). A live correction changes this file
// only: the feed depends on provider4meetingus.WebhookVerifier and EventParser.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"time"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Webhook header names (PROVISIONAL).
const (
	WebhookTimestampHeader = "X-Webhook-Timestamp" // Unix milliseconds
	WebhookSignatureHeader = "X-Webhook-Signature" // base64(HMAC-SHA256(key, timestamp + "." + compact body))
)

// Webhook verifier bounds.
const (
	DefaultWebhookTolerance = 5 * time.Minute
	MaxWebhookTolerance     = 5 * time.Minute
	minWebhookKeyLen        = 32
)

// WebhookSecret is one webhook signing secret of a provider account, as the
// provider issues it (standard base64 of at least 32 bytes). Several secrets
// of one account may be configured at once while a secret is rotated.
type WebhookSecret struct {
	Account string
	Secret  p.Secret
}

type webhookKey struct {
	account string
	key     []byte
}

// WebhookVerifier implements provider4meetingus.WebhookVerifier for Daily.
type WebhookVerifier struct {
	keys      []webhookKey
	tolerance time.Duration
}

var _ p.WebhookVerifier = (*WebhookVerifier)(nil)

var webhookAccountPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// NewWebhookVerifier builds a verifier over at least one secret. A zero
// tolerance means DefaultWebhookTolerance. Malformed, short or repeated
// secrets, malformed account names and a tolerance outside (0,
// MaxWebhookTolerance] are refused.
func NewWebhookVerifier(secrets []WebhookSecret, tolerance time.Duration) (*WebhookVerifier, error) {
	if tolerance == 0 {
		tolerance = DefaultWebhookTolerance
	}
	if len(secrets) == 0 || tolerance < 0 || tolerance > MaxWebhookTolerance {
		return nil, invalidConfig()
	}
	v := &WebhookVerifier{tolerance: tolerance}
	seen := map[string]bool{}
	for _, s := range secrets {
		key, err := base64.StdEncoding.Strict().DecodeString(s.Secret.Reveal())
		if err != nil || len(key) < minWebhookKeyLen || !webhookAccountPattern.MatchString(s.Account) || seen[string(key)] {
			return nil, invalidConfig()
		}
		seen[string(key)] = true
		v.keys = append(v.keys, webhookKey{account: s.Account, key: key})
	}
	return v, nil
}

// Verify authenticates one delivery: exactly one timestamp and one signature
// header, a canonical decimal millisecond timestamp within the tolerance of
// now, and an HMAC that matches one configured secret (every secret is tried,
// compared in constant time). It returns the account of the matching secret.
func (v *WebhookVerifier) Verify(body []byte, header http.Header, now time.Time) (string, error) {
	ts, sig := header.Values(WebhookTimestampHeader), header.Values(WebhookSignatureHeader)
	if len(ts) != 1 || len(sig) != 1 {
		return "", p.ErrUnauthenticated
	}
	ms, err := strconv.ParseInt(ts[0], 10, 64)
	if err != nil || strconv.FormatInt(ms, 10) != ts[0] {
		return "", p.ErrUnauthenticated
	}
	// bounds compared without subtracting the untrusted value (no overflow)
	at, tol := now.UnixMilli(), v.tolerance.Milliseconds()
	if ms < at-tol || ms > at+tol {
		return "", p.ErrUnauthenticated
	}
	supplied, err := base64.StdEncoding.Strict().DecodeString(sig[0])
	if err != nil || len(supplied) != sha256.Size {
		return "", p.ErrUnauthenticated
	}
	var compact bytes.Buffer
	if json.Compact(&compact, body) != nil {
		return "", p.ErrUnauthenticated
	}
	account := ""
	for _, k := range v.keys {
		if hmac.Equal(SignWebhook(k.key, ts[0], compact.Bytes()), supplied) && account == "" {
			account = k.account
		}
	}
	if account == "" {
		return "", p.ErrUnauthenticated
	}
	return account, nil
}

// SignWebhook is the Daily webhook MAC: HMAC-SHA256(key, timestamp + "." +
// compact JSON body). Exported for the verifier's tests and fixtures.
func SignWebhook(key []byte, timestamp string, compactBody []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(timestamp + "."))
	mac.Write(compactBody)
	return mac.Sum(nil)
}

// WebhookParser implements provider4meetingus.EventParser for Daily.
type WebhookParser struct{}

var _ p.EventParser = WebhookParser{}

var (
	webhookTypePattern = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)
	webhookIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	webhookUserPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// webhookKinds is the explicit allowlist (PROVISIONAL type names).
var webhookKinds = map[string]p.EventKind{
	"participant.joined":          p.EventJoined,
	"participant.left":            p.EventLeft,
	"meeting.started":             p.EventMeetingStarted,
	"meeting.ended":               p.EventMeetingEnded,
	"recording.started":           p.EventRecordingStarted,
	"recording.ready-to-download": p.EventRecordingStopped,
	"recording.error":             p.EventRecordingError,
}

type webhookEnvelope struct {
	ID      string  `json:"id"`
	Type    string  `json:"type"`
	Version string  `json:"version"`
	EventTS float64 `json:"event_ts"`
	Payload struct {
		Room        string   `json:"room"`
		UserID      string   `json:"user_id"`
		SessionID   string   `json:"session_id"`
		MeetingID   string   `json:"meeting_id"`
		RecordingID string   `json:"recording_id"`
		JoinedAt    float64  `json:"joined_at"`
		Duration    *float64 `json:"duration"`
	} `json:"payload"`
}

// ParseEvent reads a Daily webhook body. The exact verification envelope
// {"test":"test"} is EventVerification. Display names (user_name) and any
// other payload field are never read.
func (WebhookParser) ParseEvent(body []byte) p.Event {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return p.Event{Kind: p.EventUnknown, Problem: "json"}
	}
	if len(top) == 1 && string(top["test"]) == `"test"` {
		return p.Event{Kind: p.EventVerification}
	}
	var env webhookEnvelope
	decodeErr := json.Unmarshal(body, &env) // fills what it can even on a type error
	ev := p.Event{Kind: p.EventUnknown}
	if webhookTypePattern.MatchString(env.Type) {
		ev.Type = env.Type
		if k, ok := webhookKinds[env.Type]; ok {
			ev.Kind = k
		}
	}
	pl := env.Payload
	if p.ValidRoomName(pl.Room) {
		ev.Room = pl.Room
	}
	if webhookIDPattern.MatchString(env.ID) {
		ev.ID = env.ID
	}
	ev.At, _ = webhookTime(env.EventTS)
	problem := func(name string, bad bool) {
		if bad && ev.Problem == "" {
			ev.Problem = name
		}
	}
	problem("json", decodeErr != nil)
	problem("type", ev.Type == "")
	if ev.Kind == p.EventUnknown {
		return ev
	}
	problem("id", ev.ID == "")
	problem("version", env.Version != "1.0.0")
	problem("event_ts", ev.At.IsZero())
	problem("room", ev.Room == "")
	switch {
	case ev.Kind.Connection():
		joined, ok := webhookTime(pl.JoinedAt)
		problem("user_id", !webhookUserPattern.MatchString(pl.UserID))
		problem("session_id", !p.ValidOpaqueID(pl.SessionID))
		problem("joined_at", !ok)
		ev.UserID, ev.SessionID, ev.JoinedAt = pl.UserID, pl.SessionID, joined
		if ev.Kind == p.EventLeft {
			ev.LeftAt = ev.At
			if pl.Duration != nil {
				d := *pl.Duration
				problem("duration", d < 0 || math.IsNaN(d) || d > 86400)
				ev.LeftAt, ev.DurationKnown = joined.Add(time.Duration(math.Round(d*1000))*time.Millisecond), true
			}
		}
		if !p.ValidOpaqueID(ev.SessionID) || !webhookUserPattern.MatchString(ev.UserID) {
			ev.UserID, ev.SessionID = "", ""
		}
	case ev.Kind == p.EventMeetingStarted || ev.Kind == p.EventMeetingEnded:
		problem("meeting_id", !p.ValidOpaqueID(pl.MeetingID))
		if p.ValidOpaqueID(pl.MeetingID) {
			ev.MeetingID = pl.MeetingID
		}
	default: // recording events
		problem("recording_id", !p.ValidOpaqueID(pl.RecordingID))
		if p.ValidOpaqueID(pl.RecordingID) {
			ev.RecordingID = pl.RecordingID
		}
	}
	return ev
}

// webhookTime converts provider Unix seconds (with fractions) to a time with
// millisecond precision; values before 2001 or after 2200 are refused.
func webhookTime(sec float64) (time.Time, bool) {
	if !(sec >= 1e9 && sec < 7.3e9) {
		return time.Time{}, false
	}
	return time.UnixMilli(int64(math.Round(sec * 1000))).UTC(), true
}
