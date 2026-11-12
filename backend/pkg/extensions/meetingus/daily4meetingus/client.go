package daily4meetingus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

const (
	// ResponseLimit bounds every response body read.
	ResponseLimit = 64 * 1024

	defaultTimeout = 10 * time.Second
	defaultRetries = 2
	baseBackoff    = 200 * time.Millisecond
	maxBackoff     = 5 * time.Second
)

// Config configures a Client. All fields except Sleep, Timeout and Retries are required.
type Config struct {
	BaseURL    string // e.g. https://api.daily.co/v1 (http only for loopback hosts)
	APIKey     p.Secret
	HTTPClient *http.Client
	Now        func() time.Time
	Timeout    time.Duration                              // per attempt; 0 = 10s
	Retries    int                                        // idempotent reads only; 0 = 2, negative = none
	Sleep      func(context.Context, time.Duration) error // backoff wait; nil = timer-based
}

// Client implements provider4meetingus.Transport for Daily.
type Client struct {
	base    string
	key     p.Secret
	http    *http.Client
	now     func() time.Time
	timeout time.Duration
	retries int
	sleep   func(context.Context, time.Duration) error
}

var _ p.Transport = (*Client)(nil)

func invalidConfig() error { return p.NewError(p.KindInvalidRequest, "new_client", 0) }

// New validates the configuration and builds a Client.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	key := cfg.APIKey.Reveal()
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname()))) ||
		key == "" || strings.ContainsAny(key, "\r\n \t") || cfg.HTTPClient == nil || cfg.Now == nil {
		return nil, invalidConfig()
	}
	hc := *cfg.HTTPClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &Client{base: strings.TrimRight(cfg.BaseURL, "/"), key: cfg.APIKey, http: &hc, now: cfg.Now,
		timeout: cfg.Timeout, retries: cfg.Retries, sleep: cfg.Sleep}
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

// statusError maps an HTTP status to a typed error without reading the body.
func statusError(op string, res *http.Response) *p.Error {
	e := p.NewError(p.KindInvalidRequest, op, res.StatusCode)
	switch {
	case res.StatusCode == http.StatusNotFound:
		e.Kind = p.KindNotFound
	case res.StatusCode == http.StatusConflict:
		e.Kind = p.KindConflict
	case res.StatusCode == http.StatusTooManyRequests:
		e.Kind = p.KindRateLimited
		if secs, err := strconv.Atoi(strings.TrimSpace(res.Header.Get("Retry-After"))); err == nil && secs > 0 {
			e.RetryAfter = time.Duration(secs) * time.Second
		}
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		e.Kind = p.KindUnauthorised
	case res.StatusCode >= 500 || res.StatusCode == http.StatusRequestTimeout || res.StatusCode >= 300 && res.StatusCode < 400:
		e.Kind = p.KindUnavailable
	}
	return e
}

// once performs one HTTP attempt. Errors never include the key, the URL or any body.
func (c *Client) once(ctx context.Context, op, method, path string, payload []byte, out any) *p.Error {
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
		return p.NewError(p.KindUnavailable, op, 0)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return statusError(op, res)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, ResponseLimit+1))
	if err != nil || len(data) > ResponseLimit || json.Unmarshal(data, out) != nil {
		return p.NewError(p.KindUnavailable, op, res.StatusCode)
	}
	return nil
}

// do runs once and retries only when idempotent (reads), honouring retry-after.
func (c *Client) do(ctx context.Context, op, method, path string, body any, out any, idempotent bool) error {
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body) // fixed, always-encodable request types
	}
	for attempt := 0; ; attempt++ {
		e := c.once(ctx, op, method, path, payload, out)
		if e == nil {
			return nil
		}
		if !idempotent || attempt >= c.retries || (e.Kind != p.KindUnavailable && e.Kind != p.KindRateLimited) {
			return e
		}
		delay := baseBackoff << attempt
		if e.RetryAfter > delay {
			delay = e.RetryAfter
		}
		if delay > maxBackoff || c.sleep(ctx, delay) != nil {
			return e
		}
	}
}

type roomConfig struct {
	Exp       *int64          `json:"exp"`
	Max       *int            `json:"max_participants"`
	Eject     *bool           `json:"eject_at_room_exp"`
	Unique    *bool           `json:"enforce_unique_user_ids"`
	Recording json.RawMessage `json:"enable_recording"`
}

type roomJSON struct {
	Name    string     `json:"name"`
	Privacy string     `json:"privacy"`
	URL     string     `json:"url"`
	Config  roomConfig `json:"config"`
}

func mismatch(op string) error { return p.NewError(p.KindMismatch, op, 0) }

// room converts a response to a Room. Missing exp/max/eject or an unrecognised
// room URL is a mismatch. Missing, null or unknown recording state is read as
// recording ENABLED (fail closed); only false or "" means off.
func (r roomJSON) room(op, name string) (p.Room, error) {
	u, err := url.Parse(r.URL)
	if r.Name != name || err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		u.Path != "/"+name || u.RawQuery != "" || u.Fragment != "" ||
		r.Config.Exp == nil || r.Config.Max == nil || r.Config.Eject == nil {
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
	var r roomJSON
	if err := c.do(ctx, op, http.MethodGet, "/rooms/"+name, nil, &r, true); err != nil {
		return p.Room{}, err
	}
	return r.room(op, name)
}

// GetRoom reads a room back as configured at the provider.
func (c *Client) GetRoom(ctx context.Context, name string) (p.Room, error) {
	if !p.ValidRoomName(name) {
		return p.Room{}, p.NewError(p.KindInvalidRequest, "get_room", 0)
	}
	return c.getRoom(ctx, "get_room", name)
}

type createProps struct {
	Exp       int64 `json:"exp"`
	Max       int   `json:"max_participants"`
	Eject     bool  `json:"eject_at_room_exp"`
	Unique    bool  `json:"enforce_unique_user_ids"`
	Recording bool  `json:"enable_recording"`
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
	if !p.ValidRoomName(name) {
		return p.Room{}, p.NewError(p.KindInvalidRequest, op, 0)
	}
	if err := profile.Validate(); err != nil {
		return p.Room{}, err
	}
	if !profile.ExpiresAt.After(c.now()) {
		return p.Room{}, p.NewError(p.KindInvalidProfile, op, 0)
	}
	var r roomJSON
	err := c.do(ctx, op, http.MethodPost, "/rooms", createBody{Name: name, Privacy: "private", Properties: createProps{
		Exp: profile.ExpiresAt.Unix(), Max: profile.MaxConnections, Eject: profile.EjectAtExpiry,
		Unique: profile.EnforceUniqueUserIDs, Recording: profile.RecordingEnabled,
	}}, &r, false)
	var room p.Room
	if err == nil {
		room, err = r.room(op, name)
		if err != nil {
			return p.Room{}, err
		}
	} else {
		var e *p.Error
		errors.As(err, &e)
		// Daily may answer a duplicate name with 400 (PROVISIONAL), so 400 also reads back.
		if e.Kind != p.KindConflict && e.Kind != p.KindUnavailable && e.Status != http.StatusBadRequest {
			return p.Room{}, err
		}
		var gerr error
		if room, gerr = c.getRoom(ctx, op+".readback", name); gerr != nil {
			return p.Room{}, err
		}
	}
	if !room.Profile.Equal(profile) {
		return p.Room{}, mismatch(op)
	}
	return room, nil
}

// CloseRoom deletes the room. An already-absent room is success.
func (c *Client) CloseRoom(ctx context.Context, name string) error {
	if !p.ValidRoomName(name) {
		return p.NewError(p.KindInvalidRequest, "close_room", 0)
	}
	var ignored json.RawMessage
	err := c.do(ctx, "close_room", http.MethodDelete, "/rooms/"+name, nil, &ignored, false)
	if errors.Is(err, p.ErrNotFound) {
		return nil
	}
	return err
}

type tokenPermissions struct {
	Presence bool            `json:"hasPresence"`
	Send     bool            `json:"canSend"`
	Receive  map[string]bool `json:"canReceive"`
	Admin    bool            `json:"canAdmin"`
}

type tokenProps struct {
	Room        string           `json:"room_name"`
	UserID      string           `json:"user_id"`
	NotBefore   int64            `json:"nbf"`
	Exp         int64            `json:"exp"`
	IsOwner     bool             `json:"is_owner"`
	Recording   bool             `json:"enable_recording"`
	RecordingUI bool             `json:"enable_recording_ui"`
	StartCloud  bool             `json:"start_cloud_recording"`
	Transcribe  bool             `json:"auto_start_transcription"`
	Permissions tokenPermissions `json:"permissions"`
}

// IssueEntryToken mints a non-owner, no-recording participant token valid for
// at most p.MaxTokenLifetime. It deliberately sends no eject_at_token_exp or
// eject_after_elapsed (PROVISIONAL: either would override the room timers).
func (c *Client) IssueEntryToken(ctx context.Context, req p.TokenRequest) (p.Credential, error) {
	const op = "issue_entry_token"
	if err := req.Validate(); err != nil {
		return p.Credential{}, err
	}
	if !req.Expires.After(c.now()) {
		return p.Credential{}, p.NewError(p.KindInvalidRequest, op, 0)
	}
	body := struct {
		Properties tokenProps `json:"properties"`
	}{tokenProps{Room: req.Room, UserID: req.Alias, NotBefore: req.NotBefore.Unix(), Exp: req.Expires.Unix(),
		Permissions: tokenPermissions{Presence: true, Send: true, Receive: map[string]bool{"base": true}}}}
	var resp struct {
		Token string `json:"token"`
	}
	if err := c.do(ctx, op, http.MethodPost, "/meeting-tokens", body, &resp, false); err != nil {
		return p.Credential{}, err
	}
	if resp.Token == "" || strings.ContainsAny(resp.Token, "\r\n \t") {
		return p.Credential{}, p.NewError(p.KindUnavailable, op, 0)
	}
	return p.NewCredential(resp.Token), nil
}

type presenceJSON struct {
	ID       string    `json:"id"`
	UserID   string    `json:"userId"`
	Room     string    `json:"room"`
	JoinTime time.Time `json:"joinTime"`
}

// Presence lists live connections in one room.
func (c *Client) Presence(ctx context.Context, room string) ([]p.PresentParticipant, error) {
	const op = "presence"
	if !p.ValidRoomName(room) {
		return nil, p.NewError(p.KindInvalidRequest, op, 0)
	}
	var all map[string]json.RawMessage
	if err := c.do(ctx, op, http.MethodGet, "/presence", nil, &all, true); err != nil {
		return nil, err
	}
	out := []p.PresentParticipant{}
	raw, ok := all[room]
	if !ok {
		return out, nil
	}
	var list []presenceJSON
	if json.Unmarshal(raw, &list) != nil {
		return nil, mismatch(op)
	}
	for _, x := range list {
		if x.Room != room || x.ID == "" || !p.ValidAlias(x.UserID) || x.JoinTime.IsZero() {
			return nil, mismatch(op)
		}
		out = append(out, p.PresentParticipant{SessionID: x.ID, Alias: x.UserID, JoinedAt: x.JoinTime})
	}
	return out, nil
}
