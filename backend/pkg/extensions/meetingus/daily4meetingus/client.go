package daily4meetingus

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

const (
	// DefaultBaseURL is Daily's REST origin. Any other base URL is accepted only
	// for loopback hosts, so the bearer key cannot be pointed at another host.
	DefaultBaseURL = "https://api.daily.co/v1"
	// ResponseLimit bounds every response body read. A full presence page
	// (maxPresence = 240 entries of a show room) stays well under it.
	ResponseLimit = 128 * 1024

	defaultTimeout = 10 * time.Second
	maxTimeout     = 30 * time.Second
	defaultRetries = 2
	baseBackoff    = 200 * time.Millisecond
	maxBackoff     = 5 * time.Second
	maxRetryAfter  = 3600 // seconds; clamps a hostile Retry-After before it is multiplied
	maxEjectIDs    = p.MaxEjectIDs
	// maxPresence bounds one presence page. It is a sanity bound against a
	// runaway response, NOT a room-size check: Daily lists a departed
	// connection for ~30 s and one user id up to 3 times (rejoins and
	// displacement, measured 2026-11-13), so a full room with churn lists
	// far more entries than connections. 8 x the largest room cap
	// (p.MaxRoomConnections) leaves twice the observed 3 listings per
	// connection, plus headroom; entries are then de-duplicated by user id.
	maxPresence = 8 * p.MaxRoomConnections
)

// roomHostPattern admits Daily domains; *.daily.test is the reserved,
// never-resolving test domain used by the fake.
var roomHostPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.daily\.(co|test)$`)

// Config configures a Client. Mode, HTTPClient, Now and RoomHost are required.
// A Client of one Mode only ever touches generic group rooms ("grpl-"/"grpt-")
// of that mode; every method refuses any other room name before any HTTP call,
// so it cannot reach a legacy mentorship room on the same account.
type Config struct {
	Mode       p.Mode // ModeLive or ModeTest
	BaseURL    string // empty = DefaultBaseURL; otherwise loopback only (tests)
	RoomHost   string // exact host of room URLs, e.g. mycompany.daily.co
	APIKey     p.Secret
	HTTPClient *http.Client
	Now        func() time.Time
	Timeout    time.Duration                              // per attempt; 0 = 10s, max 30s
	Retries    int                                        // idempotent reads only; 0 = 2, negative = none
	Sleep      func(context.Context, time.Duration) error // backoff wait; nil = timer-based
	// Logger receives one safe summary line per live-stream call (never a
	// destination URL or key); nil = no logging.
	Logger *slog.Logger
}

// Client implements provider4meetingus.Transport for Daily.
type Client struct {
	mode     p.Mode
	base     string
	roomHost string
	key      p.Secret
	http     *http.Client
	now      func() time.Time
	timeout  time.Duration
	retries  int
	sleep    func(context.Context, time.Duration) error
	log      *slog.Logger
}

var _ p.Transport = (*Client)(nil)

// group reports whether name is a generic group room name of this client's mode.
func (c *Client) group(name string) bool {
	m, ok := p.ParseGroupRoomName(name)
	return ok && m == c.mode
}

func invalidConfig() error { return p.NewError(p.KindInvalidRequest, "new_client", 0) }

// New validates the configuration and builds a Client.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	u, err := url.Parse(cfg.BaseURL)
	key := cfg.APIKey.Reveal()
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(cfg.BaseURL != DefaultBaseURL && (u.Scheme != "http" && u.Scheme != "https" || !isLoopback(u.Hostname()))) ||
		(cfg.Mode != p.ModeLive && cfg.Mode != p.ModeTest) || !roomHostPattern.MatchString(cfg.RoomHost) || cfg.Timeout > maxTimeout ||
		key == "" || strings.ContainsAny(key, "\r\n \t") || cfg.HTTPClient == nil || cfg.Now == nil {
		return nil, invalidConfig()
	}
	hc := *cfg.HTTPClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &Client{mode: cfg.Mode, base: strings.TrimRight(cfg.BaseURL, "/"), roomHost: cfg.RoomHost, key: cfg.APIKey, http: &hc, now: cfg.Now,
		timeout: cfg.Timeout, retries: cfg.Retries, sleep: cfg.Sleep, log: cfg.Logger}
	if c.timeout <= 0 {
		c.timeout = defaultTimeout
	}
	if c.retries == 0 {
		c.retries = defaultRetries
	} else if c.retries < 0 {
		c.retries = 0
	}
	if c.sleep == nil {
		c.sleep = sleepTimer
	}
	return c, nil
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func sleepTimer(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// failure is the kind for an outcome we cannot determine: unknown for a
// mutation (it may have been applied), unavailable for a read.
func failure(op string, status int, mutation bool) *p.Error {
	if mutation {
		return p.NewError(p.KindUnknownOutcome, op, status)
	}
	return p.NewError(p.KindUnavailable, op, status)
}

// statusError maps an HTTP status to a typed error without reading the body.
func statusError(op string, res *http.Response, mutation bool) *p.Error {
	e := p.NewError(p.KindInvalidRequest, op, res.StatusCode)
	switch {
	case res.StatusCode == http.StatusNotFound:
		e.Kind = p.KindNotFound
	case res.StatusCode == http.StatusConflict:
		e.Kind = p.KindConflict
	case res.StatusCode == http.StatusTooManyRequests:
		e.Kind = p.KindRateLimited
		if secs, err := strconv.Atoi(strings.TrimSpace(res.Header.Get("Retry-After"))); err == nil && secs > 0 {
			e.RetryAfter = time.Duration(min(secs, maxRetryAfter)) * time.Second
		}
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		e.Kind = p.KindUnauthorised
	case res.StatusCode >= 500 || res.StatusCode == http.StatusRequestTimeout || res.StatusCode >= 300 && res.StatusCode < 400:
		return failure(op, res.StatusCode, mutation)
	}
	return e
}

// once performs one HTTP attempt into out. Errors never include the key, the URL or any body.
func (c *Client) once(ctx context.Context, op, method, path string, payload []byte, out any, mutation bool) *p.Error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+c.key.Reveal())
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return failure(op, 0, mutation)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096)) // let the connection be reused
		return statusError(op, res, mutation)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, ResponseLimit+1))
	if err != nil || len(data) > ResponseLimit || json.Unmarshal(data, out) != nil {
		return failure(op, res.StatusCode, mutation)
	}
	return nil
}

// doJSON runs once and retries only when idempotent (reads), honouring
// retry-after. Every attempt decodes into a FRESH value, so a partially decoded
// failed attempt can never leak fields into the next one.
func doJSON[T any](c *Client, ctx context.Context, op, method, path string, body any, idempotent bool) (T, error) {
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body) // fixed, always-encodable request types
	}
	for attempt := 0; ; attempt++ {
		var out T
		e := c.once(ctx, op, method, path, payload, &out, !idempotent)
		if e == nil {
			return out, nil
		}
		if !idempotent || attempt >= c.retries || (e.Kind != p.KindUnavailable && e.Kind != p.KindRateLimited) {
			return *new(T), e
		}
		delay := baseBackoff << attempt
		if e.RetryAfter > delay {
			delay = e.RetryAfter
		}
		if delay > maxBackoff || c.sleep(ctx, delay) != nil {
			return *new(T), e
		}
	}
}

func isOff(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", "false", `""`, "[]":
		return true
	}
	return false
}

type permsJSON struct {
	Presence *bool           `json:"hasPresence"`
	Send     *bool           `json:"canSend"`
	Receive  json.RawMessage `json:"canReceive"`
	Admin    json.RawMessage `json:"canAdmin"`
}

// ok: presence, send and receive.base all true, and no admin right of any kind.
func (pj permsJSON) ok() bool {
	var recv map[string]bool
	return pj.Presence != nil && *pj.Presence && pj.Send != nil && *pj.Send && isOff(pj.Admin) &&
		json.Unmarshal(pj.Receive, &recv) == nil && recv["base"]
}

type roomConfig struct {
	Exp           *int64          `json:"exp"`
	Max           *int            `json:"max_participants"`
	Eject         *bool           `json:"eject_at_room_exp"`
	Unique        *bool           `json:"enforce_unique_user_ids"`
	Recording     json.RawMessage `json:"enable_recording"`
	Transcription json.RawMessage `json:"enable_transcription_storage"`
	Permissions   *permsJSON      `json:"permissions"`
}

type roomJSON struct {
	Name    string     `json:"name"`
	Privacy string     `json:"privacy"`
	URL     string     `json:"url"`
	Config  roomConfig `json:"config"`
}

func mismatch(op string) error { return p.NewError(p.KindMismatch, op, 0) }

// room converts a response to a Room, failing closed:
//   - the URL must be https on exactly the configured room host with path /name;
//   - exp, max_participants and eject_at_room_exp must be present;
//   - transcription storage must be off or absent, and room-level permissions,
//     when present, must grant presence/send/receive and no admin right
//     (absent permissions are Daily's defaults: PROVISIONAL, see README);
//   - missing, null or unknown recording state reads as recording ENABLED.
func (c *Client) room(r roomJSON, op, name string) (p.Room, error) {
	u, err := url.Parse(r.URL)
	if r.Name != name || err != nil || u.Scheme != "https" || u.Host != c.roomHost || u.User != nil ||
		u.Path != "/"+name || u.RawPath != "" || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" ||
		r.Config.Exp == nil || r.Config.Max == nil || r.Config.Eject == nil ||
		!isOff(r.Config.Transcription) || (r.Config.Permissions != nil && !r.Config.Permissions.ok()) {
		return p.Room{}, mismatch(op)
	}
	rec := string(bytes.TrimSpace(r.Config.Recording))
	return p.Room{Name: name, URL: r.URL, Profile: p.RoomProfile{
		Private:              r.Privacy == "private",
		MaxConnections:       *r.Config.Max,
		ExpiresAt:            time.Unix(*r.Config.Exp, 0).UTC(),
		EjectAtExpiry:        *r.Config.Eject,
		RecordingEnabled:     rec != "false" && rec != `""`,
		EnforceUniqueUserIDs: r.Config.Unique != nil && *r.Config.Unique,
	}}, nil
}

func (c *Client) getRoom(ctx context.Context, op, name string) (p.Room, error) {
	r, err := doJSON[roomJSON](c, ctx, op, http.MethodGet, "/rooms/"+name, nil, true)
	if err != nil {
		return p.Room{}, err
	}
	return c.room(r, op, name)
}

// GetRoom reads a room back as configured at the provider. A room that is not
// safe (see room) is a KindMismatch.
func (c *Client) GetRoom(ctx context.Context, name string) (p.Room, error) {
	if !c.group(name) {
		return p.Room{}, p.NewError(p.KindInvalidRequest, "get_room", 0)
	}
	return c.getRoom(ctx, "get_room", name)
}

type tokenPermissions struct {
	Presence bool            `json:"hasPresence"`
	Send     bool            `json:"canSend"`
	Receive  map[string]bool `json:"canReceive"`
	Admin    bool            `json:"canAdmin"`
}

func participantPermissions() tokenPermissions {
	return tokenPermissions{Presence: true, Send: true, Receive: map[string]bool{"base": true}}
}

// viewerPermissions is a view-only token's: present and receiving, never
// sending (Daily accepts canSend as a bool or a list of media; false sends
// nothing).
func viewerPermissions() tokenPermissions {
	p := participantPermissions()
	p.Send = false
	return p
}

type createProps struct {
	Exp           int64            `json:"exp"`
	Max           int              `json:"max_participants"`
	Eject         bool             `json:"eject_at_room_exp"`
	Unique        bool             `json:"enforce_unique_user_ids"`
	Recording     bool             `json:"enable_recording"`
	Transcription bool             `json:"enable_transcription_storage"`
	Permissions   tokenPermissions `json:"permissions"`
}

type createBody struct {
	Name       string      `json:"name"`
	Privacy    string      `json:"privacy"`
	Properties createProps `json:"properties"`
}

// EnsureRoom creates the room or, on conflict / unknown outcome / duplicate
// answer, reads it back and validates it against the profile. It never
// creates a second name and never adopts a room that differs.
func (c *Client) EnsureRoom(ctx context.Context, name string, profile p.RoomProfile) (p.Room, error) {
	const op = "ensure_room"
	if !c.group(name) {
		return p.Room{}, p.NewError(p.KindInvalidRequest, op, 0)
	}
	if err := profile.Validate(); err != nil {
		return p.Room{}, err
	}
	if err := p.ValidateExpiryAt(profile.ExpiresAt, c.now()); err != nil {
		return p.Room{}, err
	}
	body := createBody{Name: name, Privacy: "private", Properties: createProps{
		Exp: profile.ExpiresAt.Unix(), Max: profile.MaxConnections, Eject: profile.EjectAtExpiry,
		Unique: profile.EnforceUniqueUserIDs, Recording: profile.RecordingEnabled, Permissions: participantPermissions(),
	}}
	var lastErr error
	// mayHaveApplied: some earlier attempt answered "unknown" or "exists" (409,
	// or 400 as Daily's PROVISIONAL duplicate answer). From then on no error
	// may be reported as definitely-not-applied, even if a lagging readback
	// says 404 and a later create is refused (transport review m2).
	mayHaveApplied := false
	fail := func(err error) (p.Room, error) {
		if mayHaveApplied {
			return p.Room{}, p.NewError(p.KindUnknownOutcome, op, p.StatusOf(err))
		}
		return p.Room{}, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		r, err := doJSON[roomJSON](c, ctx, op, http.MethodPost, "/rooms", body, false)
		if err == nil {
			room, err := c.room(r, op, name)
			if err != nil {
				return p.Room{}, err
			}
			return verifyProfile(room, profile, op)
		}
		// Daily may answer a duplicate name with 400 (PROVISIONAL), so 400 also reads back.
		if k := p.KindOf(err); k != p.KindConflict && k != p.KindUnknownOutcome && p.StatusOf(err) != http.StatusBadRequest {
			return fail(err)
		}
		mayHaveApplied = true
		room, gerr := c.getRoom(ctx, op+".readback", name)
		switch {
		case gerr == nil:
			return verifyProfile(room, profile, op)
		case errors.Is(gerr, p.ErrMismatch):
			return p.Room{}, gerr // a room exists and is unsafe or different: not retryable
		case errors.Is(gerr, p.ErrNotFound):
			lastErr = err // nothing is visible: create once more
		default:
			// A conflict or duplicate answer says the room exists or may exist and the
			// readback failed: never report "not applied".
			return p.Room{}, p.NewError(p.KindUnknownOutcome, op+".readback", 0)
		}
	}
	return fail(lastErr)
}

func verifyProfile(room p.Room, want p.RoomProfile, op string) (p.Room, error) {
	if !room.Profile.Equal(want) {
		return p.Room{}, mismatch(op)
	}
	return room, nil
}

// SetRoomExpiry moves the room's expiry. It reads the room FIRST: an absent
// room, or one whose expiry is at or before now, is refused with KindNotFound
// (an expired room cannot be reopened), and a room that is not a safe group
// profile is a KindMismatch; in those cases nothing is written. The update body
// carries only exp (PROVISIONAL). After the write the room is read back and its
// FULL profile must equal the pre-read profile with the new expiry; a failed
// readback is KindUnknownOutcome and a different profile is KindMismatch. The
// caller's value is validated against now only (at most MaxRoomLifetime ahead);
// bounding repeated extensions is the caller's policy.
func (c *Client) SetRoomExpiry(ctx context.Context, name string, exp time.Time) (p.Room, error) {
	const op = "set_room_expiry"
	if !c.group(name) {
		return p.Room{}, p.NewError(p.KindInvalidRequest, op, 0)
	}
	if err := p.ValidateExpiryAt(exp, c.now()); err != nil {
		return p.Room{}, err
	}
	before, err := c.getRoom(ctx, op+".read", name)
	if err != nil {
		return p.Room{}, err
	}
	if !before.Profile.ExpiresAt.After(c.now()) {
		return p.Room{}, p.NewError(p.KindNotFound, op+".closed", 0)
	}
	want := before.Profile
	want.ExpiresAt = exp
	if want.Validate() != nil {
		return p.Room{}, mismatch(op)
	}
	body := struct {
		Properties struct {
			Exp int64 `json:"exp"`
		} `json:"properties"`
	}{}
	body.Properties.Exp = exp.Unix()
	if _, err := doJSON[json.RawMessage](c, ctx, op, http.MethodPost, "/rooms/"+name, body, false); err != nil {
		return p.Room{}, err
	}
	room, err := c.getRoom(ctx, op+".readback", name)
	if err != nil {
		if errors.Is(err, p.ErrMismatch) {
			return p.Room{}, err
		}
		return p.Room{}, p.NewError(p.KindUnknownOutcome, op+".readback", 0)
	}
	return verifyProfile(room, want, op)
}

// CloseRoom deletes the room. An already-absent room is success.
func (c *Client) CloseRoom(ctx context.Context, name string) error {
	if !c.group(name) {
		return p.NewError(p.KindInvalidRequest, "close_room", 0)
	}
	_, err := doJSON[json.RawMessage](c, ctx, "close_room", http.MethodDelete, "/rooms/"+name, nil, false)
	if errors.Is(err, p.ErrNotFound) {
		return nil
	}
	return err
}

type tokenProps struct {
	Room        string `json:"room_name"`
	UserID      string `json:"user_id"`
	NotBefore   int64  `json:"nbf"`
	Exp         int64  `json:"exp"`
	IsOwner     bool   `json:"is_owner"`
	Recording   bool   `json:"enable_recording"`
	RecordingUI bool   `json:"enable_recording_ui"`
	StartCloud  bool   `json:"start_cloud_recording"`
	Transcribe  bool   `json:"auto_start_transcription"`
	// StartAudioOff and StartVideoOff are sent only for a view-only token,
	// so a participant token's body is unchanged.
	StartAudioOff bool             `json:"start_audio_off,omitempty"`
	StartVideoOff bool             `json:"start_video_off,omitempty"`
	Permissions   tokenPermissions `json:"permissions"`
}

// entryTokenProps is the token body of req: a participant token, or for
// req.ViewOnly a viewer token (canSend false, camera and microphone off).
func entryTokenProps(req p.TokenRequest) tokenProps {
	props := tokenProps{Room: req.Room, UserID: req.UserID(), NotBefore: req.NotBefore.Unix(), Exp: req.Expires.Unix(),
		Permissions: participantPermissions()}
	if req.ViewOnly {
		props.Permissions = viewerPermissions()
		props.StartAudioOff, props.StartVideoOff = true, true
	}
	return props
}

// IssueEntryToken mints a non-owner, no-recording participant token (a
// view-only token for req.ViewOnly) for the device slot user id
// "{alias}-{slot}". No display name is ever sent. The
// request is bounded by the injected clock (see TokenRequest.ValidateAt).
// It deliberately sends no eject_at_token_exp or eject_after_elapsed
// (PROVISIONAL: either would override the room timers).
func (c *Client) IssueEntryToken(ctx context.Context, req p.TokenRequest) (p.Credential, error) {
	const op = "issue_entry_token"
	now := c.now()
	req = req.WithDefaults(now)
	if !c.group(req.Room) {
		return p.Credential{}, p.NewError(p.KindInvalidRequest, op, 0)
	}
	if err := req.ValidateAt(now); err != nil {
		return p.Credential{}, err
	}
	body := struct {
		Properties tokenProps `json:"properties"`
	}{entryTokenProps(req)}
	resp, err := doJSON[struct {
		Token string `json:"token"`
	}](c, ctx, op, http.MethodPost, "/meeting-tokens", body, false)
	if err != nil {
		return p.Credential{}, err
	}
	if resp.Token == "" || strings.ContainsAny(resp.Token, "\r\n \t") {
		return p.Credential{}, p.NewError(p.KindUnknownOutcome, op, 0)
	}
	exp, ok := issuedExpiry(resp.Token)
	if !ok {
		// a token was minted but its issued expiry is unknown: never revealed (fail closed)
		return p.Credential{}, p.NewError(p.KindUnknownOutcome, op, 0)
	}
	return p.NewIssuedCredential(resp.Token, exp), nil
}

// issuedExpiry reads the `exp` claim (Unix seconds) from a JWT-shaped token
// without verifying it: the provider signed it, we only need the instant it
// actually issued (PROVISIONAL, testdata README item 24).
func issuedExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0).UTC(), true
}

type presenceJSON struct {
	ID       string    `json:"id"`
	UserID   string    `json:"userId"`
	Room     string    `json:"room"`
	JoinTime time.Time `json:"joinTime"`
}

// Presence lists connections in one room via GET /rooms/{name}/presence
// (shape {total_count, data[]}, confirmed 2026-11-13). The page is bounded
// and total_count must equal it, so a truncated list is never trusted. The
// list is conservative: departed connections stay listed for ~30 s, so it is
// de-duplicated by provider user id (the latest join wins: with unique user
// ids only the newest session of an id can be live) and is never a live count.
func (c *Client) Presence(ctx context.Context, room string) ([]p.PresentParticipant, error) {
	const op = "presence"
	if !c.group(room) {
		return nil, p.NewError(p.KindInvalidRequest, op, 0)
	}
	resp, err := doJSON[struct {
		Total *int           `json:"total_count"`
		Data  []presenceJSON `json:"data"`
	}](c, ctx, op, http.MethodGet, "/rooms/"+room+"/presence", nil, true)
	if err != nil {
		return nil, err
	}
	if resp.Total == nil || *resp.Total < len(resp.Data) {
		return nil, mismatch(op)
	}
	// more listed than one page (the provider's total, or our bound): a
	// churning member can list far more than the room holds (review 2
	// minor 3). Not a failure: the partial list with KindTruncated, which
	// callers read as "everyone shown".
	data, truncated := resp.Data, *resp.Total > len(resp.Data) || len(resp.Data) > maxPresence
	if len(data) > maxPresence {
		data = data[:maxPresence]
	}
	out := make([]p.PresentParticipant, 0, len(data))
	sessionOwners := make(map[string]string, len(data))
	at := map[string]int{} // user id -> index in out
	for _, x := range data {
		alias, slot, ok := p.SplitUserID(x.UserID)
		if x.Room != room || !p.ValidOpaqueID(x.ID) || !ok || x.JoinTime.Unix() <= 0 || x.JoinTime.Year() >= 2100 {
			return nil, mismatch(op)
		}
		// An ejection addresses the session ID. Reject conflicting ownership
		// before per-device deduplication can hide the earlier row.
		if owner, seen := sessionOwners[x.ID]; seen && owner != x.UserID {
			return nil, mismatch(op)
		}
		sessionOwners[x.ID] = x.UserID
		pp := p.PresentParticipant{SessionID: x.ID, UserID: x.UserID, Alias: alias, Slot: slot, JoinedAt: x.JoinTime}
		if i, dup := at[x.UserID]; dup {
			if x.JoinTime.After(out[i].JoinedAt) {
				out[i] = pp
			}
			continue
		}
		at[x.UserID] = len(out)
		out = append(out, pp)
	}
	if truncated {
		return out, p.NewError(p.KindTruncated, op, 0)
	}
	return out, nil
}

// Eject disconnects provider sessions (POST /rooms/{name}/eject {"ids":[...]}).
// It does not prevent a rejoin. Daily answers 200 {"ejectedIds":[...]} and
// lists only the sessions it ejected: a session that is not live (a departed
// or displaced one presence still lists) gets 200 with nothing ejected
// (measured 2026-11-13). So the answer is compared with the ids sent: all
// ejected is nil, any missing is KindNotLive, an answer without ejectedIds
// is KindUnknownOutcome. A room hosting no call answers 404 (KindNotFound).
func (c *Client) Eject(ctx context.Context, room string, providerSessionIDs ...string) error {
	const op = "eject"
	if !c.group(room) || len(providerSessionIDs) == 0 || len(providerSessionIDs) > maxEjectIDs {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	for _, id := range providerSessionIDs {
		if !p.ValidOpaqueID(id) {
			return p.NewError(p.KindInvalidRequest, op, 0)
		}
	}
	resp, err := doJSON[struct {
		Ejected *[]string `json:"ejectedIds"`
	}](c, ctx, op, http.MethodPost, "/rooms/"+room+"/eject", map[string]any{"ids": providerSessionIDs}, false)
	switch {
	case err != nil:
		return err
	case resp.Ejected == nil:
		return p.NewError(p.KindUnknownOutcome, op, http.StatusOK)
	}
	for _, id := range providerSessionIDs {
		if !slices.Contains(*resp.Ejected, id) {
			return p.NewError(p.KindNotLive, op, http.StatusOK)
		}
	}
	return nil
}

// Ban ejects one provider user id (one device slot) and asks Daily to refuse
// its rejoin (POST /rooms/{name}/eject {"user_ids":[id],"ban":true}). Measured
// 2026-11-13: in a call, 200 {"ejectedIds":[...]} (empty when the id was not
// connected) and a fresh-token rejoin is refused; with no call in progress,
// 404 "does not seem to be hosting a call currently" (KindNotFound) and
// NOTHING is recorded: the banned user then joins normally. A ban is
// therefore "nothing to ban now" on 404, and never durable state: the room
// refuses revoked people at entry itself. The id must be exactly
// UserID(alias, slot).
func (c *Client) Ban(ctx context.Context, room, userID string) error {
	const op = "ban"
	if _, _, ok := p.SplitUserID(userID); !ok || !c.group(room) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	_, err := doJSON[json.RawMessage](c, ctx, op, http.MethodPost, "/rooms/"+room+"/eject",
		map[string]any{"user_ids": []string{userID}, "ban": true}, false)
	return err
}

const banBatch = 33

// BanAlias bans every device slot 1..MaxDeviceSlot of the alias, in batches of
// banBatch user ids. Every batch is attempted. BanResult.Unconfirmed lists the
// slots of failed batches; the error is KindUnknownOutcome if any failed batch
// may have been applied, otherwise the first definite error. Bans are
// idempotent, so the whole call may be repeated.
func (c *Client) BanAlias(ctx context.Context, room string, alias p.Alias) (p.BanResult, error) {
	const op = "ban_alias"
	if _, err := p.ParseAlias(alias.String()); err != nil || !c.group(room) {
		return p.BanResult{}, p.NewError(p.KindInvalidRequest, op, 0)
	}
	var res p.BanResult
	var first, unknown error
	for from := 1; from <= p.MaxDeviceSlot; from += banBatch {
		to := min(from+banBatch-1, p.MaxDeviceSlot)
		ids := make([]string, 0, to-from+1)
		for slot := from; slot <= to; slot++ {
			ids = append(ids, p.UserID(alias, slot))
		}
		_, err := doJSON[json.RawMessage](c, ctx, op, http.MethodPost, "/rooms/"+room+"/eject",
			map[string]any{"user_ids": ids, "ban": true}, false)
		if err == nil {
			continue
		}
		for slot := from; slot <= to; slot++ {
			res.Unconfirmed = append(res.Unconfirmed, slot)
		}
		if p.UnknownOutcome(err) {
			unknown = err
		} else if first == nil {
			first = err
		}
	}
	if unknown != nil {
		return res, unknown
	}
	return res, first
}
