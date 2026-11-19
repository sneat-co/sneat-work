package daily4meetingus

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

const (
	room    = "grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD"
	aliasA  = "abcdefghijklmnopqrstuvwxyz012345"
	aliasB  = "bcdefghijklmnopqrstuvwxyz0123456"
	ghost   = "grpt-ghost01234567890123456789012345678901234"
	legacy  = "0123456789abcdef0123456789abcdef"
	baseURL = "http://127.0.0.1/v1"
	apiKey  = "fake-api-key"
)

var (
	t0      = time.Unix(1800000000, 0)
	roomEnd = time.Unix(1800003600, 0)
)

type rt func(*http.Request) (*http.Response, error)

func (f rt) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func resp(status int, body string, hdr ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(hdr); i += 2 {
		h.Set(hdr[i], hdr[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

type errBody struct{}

func (errBody) Read([]byte) (int, error) { return 0, errors.New("boom") }

func cfg(h http.RoundTripper) Config {
	return Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "fake.daily.test", APIKey: p.NewSecret(apiKey), HTTPClient: &http.Client{Transport: h},
		Now: func() time.Time { return t0 }, Retries: -1}
}

func al(t *testing.T, s string) p.Alias {
	t.Helper()
	a, err := p.ParseAlias(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mk(t *testing.T, c Config) *Client {
	t.Helper()
	cl, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func wantKind(t *testing.T, err error, k p.Kind) {
	t.Helper()
	_ = kindErr(t, err, k)
}

func kindErr(t *testing.T, err error, k p.Kind) *p.Error {
	t.Helper()
	var e *p.Error
	if !errors.As(err, &e) || e.Kind != k {
		t.Fatalf("error %v, want kind %s", err, k)
	}
	return e
}

// ---- fixtures -------------------------------------------------------------

type fixture struct {
	Provisional bool   `json:"provisional"`
	Name        string `json:"name"`
	Request     struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
	} `json:"request"`
	Response struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	} `json:"response"`
}

func loadFixture(t *testing.T, name string) fixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	if !fx.Provisional || fx.Name != name {
		t.Fatalf("fixture %s must be provisional and named", name)
	}
	return fx
}

func normalise(t *testing.T, raw []byte) string {
	t.Helper()
	var v any
	if len(bytes.TrimSpace(raw)) == 0 {
		return "null"
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("not json: %s", raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// serving returns a transport that demands exactly the fixture's request and serves its response.
func serving(t *testing.T, fx fixture) rt {
	return func(r *http.Request) (*http.Response, error) {
		t.Helper()
		if r.Method != fx.Request.Method || r.URL.Path != fx.Request.Path || r.URL.Host != "127.0.0.1" {
			t.Fatalf("%s: request %s %s", fx.Name, r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer "+apiKey {
			t.Fatal("auth header")
		}
		if _, ok := r.Context().Deadline(); !ok {
			t.Fatal("no deadline")
		}
		var got []byte
		if r.Body != nil {
			got, _ = io.ReadAll(r.Body)
		}
		if g, w := normalise(t, got), normalise(t, fx.Request.Body); g != w {
			t.Fatalf("%s: request body\n got: %s\nwant: %s", fx.Name, g, w)
		}
		return resp(fx.Response.Status, string(fx.Response.Body)), nil
	}
}

func TestContractRoom(t *testing.T) {
	profile := p.GroupProfile(roomEnd)
	for _, name := range []string{"create_room", "get_room"} {
		fx := loadFixture(t, name)
		c := mk(t, cfg(serving(t, fx)))
		var got p.Room
		var err error
		if name == "create_room" {
			got, err = c.EnsureRoom(context.Background(), room, profile)
		} else {
			got, err = c.GetRoom(context.Background(), room)
		}
		if err != nil || got.Name != room || got.URL != "https://fake.daily.test/"+room || !got.Profile.Equal(profile) {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
	}
	// the documented duplicate answer (400) reads the room back and succeeds
	dup := loadFixture(t, "create_room_duplicate")
	get := loadFixture(t, "get_room")
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return serving(t, dup)(r)
		}
		return serving(t, get)(r)
	})))
	if _, err := c.EnsureRoom(context.Background(), room, profile); err != nil {
		t.Fatal(err)
	}
	fx := loadFixture(t, "delete_room")
	if err := mk(t, cfg(serving(t, fx))).CloseRoom(context.Background(), room); err != nil {
		t.Fatal(err)
	}
}

func TestContractExpiryEjectBan(t *testing.T) {
	ctx := context.Background()
	exp := loadFixture(t, "set_room_expiry")
	get := loadFixture(t, "get_room")
	get.Response.Body = exp.Response.Body // the readback after the update shows the new expiry
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return serving(t, exp)(r)
		}
		return serving(t, get)(r)
	})))
	got, err := c.SetRoomExpiry(ctx, room, time.Unix(1800007200, 0))
	if err != nil || got.Profile.ExpiresAt.Unix() != 1800007200 {
		t.Fatal(got, err)
	}
	if err := mk(t, cfg(serving(t, loadFixture(t, "eject")))).Eject(ctx, room, "fake-session-1"); err != nil {
		t.Fatal(err)
	}
	if err := mk(t, cfg(serving(t, loadFixture(t, "ban")))).Ban(ctx, room, aliasA+"-1"); err != nil {
		t.Fatal(err)
	}
	// observed 2026-11-13: a stale session id is 200 with nothing ejected;
	// a ban with nobody in the call is 404 (nothing recorded)
	if err := mk(t, cfg(serving(t, loadFixture(t, "eject_not_live")))).Eject(ctx, room, "fake-session-1"); !errors.Is(err, p.ErrNotLive) ||
		p.UnknownOutcome(err) || p.DefinitelyNotApplied(err) {
		t.Fatal(err)
	}
	if err := mk(t, cfg(serving(t, loadFixture(t, "ban_no_call")))).Ban(ctx, room, aliasA+"-1"); !errors.Is(err, p.ErrNotFound) {
		t.Fatal(err)
	}
	// a 200 without ejectedIds says nothing about what happened
	if err := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(200, `{}`), nil }))).Eject(ctx, room, "fake-session-1"); !p.UnknownOutcome(err) {
		t.Fatal(err)
	}
}

func TestContractTokenAndPresence(t *testing.T) {
	fx := loadFixture(t, "meeting_token")
	c := mk(t, cfg(serving(t, fx)))
	cred, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)})
	if err != nil || cred.Reveal() != "fake.eyJyIjoiZ3JwdC1hYmNkZWZnaGlqa2xtbm9wcXJzdHV2d3h5ejAxMjM0NTY3ODlBQkNEIiwidSI6ImFiY2RlZmdoaWprbG1ub3BxcnN0dXZ3eHl6MDEyMzQ1LTEiLCJuYmYiOjE4MDAwMDAwMDAsImV4cCI6MTgwMDAwMDA2MCwianRpIjoxfQ.sig-1" || !cred.ExpiresAt().Equal(t0.Add(time.Minute)) {
		t.Fatal(cred, err)
	}
	fx = loadFixture(t, "presence")
	c = mk(t, cfg(serving(t, fx)))
	list, err := c.Presence(context.Background(), room)
	if err != nil || len(list) != 1 || list[0].SessionID != "fake-session-1" || list[0].Alias.String() != aliasA || list[0].Slot != 1 || list[0].UserID != aliasA+"-1" || !list[0].JoinedAt.Equal(t0) {
		t.Fatal(list, err)
	}
}

// ---- construction ---------------------------------------------------------

func TestNew(t *testing.T) {
	good := cfg(http.DefaultTransport)
	bad := []func(*Config){
		func(c *Config) { c.BaseURL = "://x" },
		func(c *Config) { c.BaseURL = "https://" },
		func(c *Config) { c.BaseURL = "http://api.daily.co/v1" },
		func(c *Config) { c.BaseURL = "https://api.daily.co.evil.test/v1" },
		func(c *Config) { c.BaseURL = "ftp://127.0.0.1/v1" },
		func(c *Config) { c.RoomHost = "" },
		func(c *Config) { c.RoomHost = "evil.test" },
		func(c *Config) { c.RoomHost = "a.daily.co.evil.test" },
		func(c *Config) { c.Timeout = time.Minute },
		func(c *Config) { c.BaseURL = "https://u:p@api.daily.co" },
		func(c *Config) { c.BaseURL = "https://api.daily.co?x=1" },
		func(c *Config) { c.APIKey = p.NewSecret("") },
		func(c *Config) { c.APIKey = p.NewSecret("a b") },
		func(c *Config) { c.HTTPClient = nil },
		func(c *Config) { c.Now = nil },
	}
	for i, f := range bad {
		c := good
		f(&c)
		_, err := New(c)
		if e := kindErr(t, err, p.KindInvalidRequest); strings.Contains(err.Error(), apiKey) || e.Op != "new_client" {
			t.Fatal(i, err)
		}
	}
	for _, u := range []string{"", DefaultBaseURL, "http://localhost:8080/v1/", "https://127.0.0.1/v1", "http://[::1]:9/v1"} {
		c := good
		c.BaseURL = u
		if _, err := New(c); err != nil {
			t.Fatal(u, err)
		}
	}
	c := mk(t, Config{Mode: p.ModeTest, RoomHost: "x.daily.co", APIKey: p.NewSecret("k"), HTTPClient: &http.Client{}, Now: func() time.Time { return t0 }})
	if c.base != DefaultBaseURL || c.timeout != defaultTimeout || c.retries != defaultRetries || c.sleep == nil {
		t.Fatal("defaults")
	}
	c = mk(t, Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "x.daily.co", APIKey: p.NewSecret("k"), HTTPClient: &http.Client{}, Now: func() time.Time { return t0 }, Timeout: time.Second, Retries: -1})
	if c.timeout != time.Second || c.retries != 0 {
		t.Fatal("custom")
	}
	// the caller's http.Client is not mutated
	hc := &http.Client{}
	mk(t, Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "x.daily.co", APIKey: p.NewSecret("k"), HTTPClient: hc, Now: func() time.Time { return t0 }})
	if hc.CheckRedirect != nil {
		t.Fatal("mutated caller client")
	}
}

func TestSleepTimer(t *testing.T) {
	if err := sleepTimer(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepTimer(ctx, time.Hour); err == nil {
		t.Fatal("canceled")
	}
}

// ---- error mapping and transport behaviour --------------------------------

func TestStatusMapping(t *testing.T) {
	cases := []struct {
		status int
		hdr    []string
		kind   p.Kind
		retry  time.Duration
	}{
		{404, nil, p.KindNotFound, 0}, {409, nil, p.KindConflict, 0},
		{429, []string{"Retry-After", "3"}, p.KindRateLimited, 3 * time.Second},
		{429, []string{"Retry-After", "soon"}, p.KindRateLimited, 0},
		{429, []string{"Retry-After", "9999999999"}, p.KindRateLimited, time.Hour},
		{429, []string{"Retry-After", "-5"}, p.KindRateLimited, 0},
		{401, nil, p.KindUnauthorised, 0}, {403, nil, p.KindUnauthorised, 0},
		{500, nil, p.KindUnavailable, 0}, {408, nil, p.KindUnavailable, 0}, {302, nil, p.KindUnavailable, 0},
		{400, nil, p.KindInvalidRequest, 0}, {422, nil, p.KindInvalidRequest, 0},
	}
	for _, tc := range cases {
		c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) {
			return resp(tc.status, "SECRET-BODY "+apiKey, tc.hdr...), nil
		})))
		_, err := c.GetRoom(context.Background(), room)
		e := kindErr(t, err, tc.kind)
		if e.Status != tc.status || e.RetryAfter != tc.retry || strings.Contains(err.Error(), "SECRET-BODY") || strings.Contains(err.Error(), apiKey) {
			t.Fatalf("%d: %+v %v", tc.status, e, err)
		}
	}
}

func TestMutationFailuresAreUnknownOutcome(t *testing.T) {
	for name, r := range map[string]rt{
		"5xx":       func(*http.Request) (*http.Response, error) { return resp(503, ""), nil },
		"408":       func(*http.Request) (*http.Response, error) { return resp(408, ""), nil },
		"transport": func(*http.Request) (*http.Response, error) { return nil, errors.New("reset") },
		"badjson":   func(*http.Request) (*http.Response, error) { return resp(200, "{"), nil },
	} {
		c := mk(t, cfg(r))
		err := c.CloseRoom(context.Background(), room)
		wantKind(t, err, p.KindUnknownOutcome)
		if !p.UnknownOutcome(err) || p.DefinitelyNotApplied(err) {
			t.Fatal(name)
		}
	}
	// definite refusals of a mutation are NOT unknown
	c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(422, ""), nil })))
	err := c.CloseRoom(context.Background(), room)
	if !p.DefinitelyNotApplied(err) || p.UnknownOutcome(err) {
		t.Fatal(err)
	}
}

func TestTransportBodyAndJSONFailures(t *testing.T) {
	huge := strings.Repeat("x", ResponseLimit+1)
	for name, r := range map[string]rt{
		"transport": func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial http://127.0.0.1 Bearer " + apiKey)
		},
		"readerr": func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(errBody{})}, nil
		},
		"oversize": func(*http.Request) (*http.Response, error) { return resp(200, huge), nil },
		"badjson":  func(*http.Request) (*http.Response, error) { return resp(200, "{"+apiKey), nil },
	} {
		_, err := mk(t, cfg(r)).GetRoom(context.Background(), room)
		wantKind(t, err, p.KindUnavailable)
		if strings.Contains(err.Error(), apiKey) || strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatal(name, err)
		}
	}
}

func TestDeadlineIsApplied(t *testing.T) {
	c := cfg(rt(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}))
	c.Timeout = 10 * time.Millisecond
	_, err := mk(t, c).GetRoom(context.Background(), room)
	wantKind(t, err, p.KindUnavailable)
}

func TestRedirectNotFollowed(t *testing.T) {
	n := 0
	c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) {
		n++
		return resp(302, "", "Location", "https://evil.test/"), nil
	})))
	_, err := c.GetRoom(context.Background(), room)
	wantKind(t, err, p.KindUnavailable)
	if n != 1 {
		t.Fatal(n)
	}
}

func TestRetriesOnlyIdempotentReads(t *testing.T) {
	var sleeps []time.Duration
	var mu sync.Mutex
	n := 0
	transport := rt(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		switch n {
		case 1:
			return resp(503, ""), nil
		case 2:
			return resp(429, "", "Retry-After", "2"), nil
		}
		return resp(200, `{"token":"x"}`), nil
	})
	c := cfg(transport)
	c.Retries = 3
	c.Sleep = func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }
	cl := mk(t, c)
	if _, err := doJSON[json.RawMessage](cl, context.Background(), "t", http.MethodGet, "/x", nil, true); err != nil || n != 3 {
		t.Fatal(err, n)
	}
	// first wait is the 200ms backoff; second honours Retry-After (2s > 400ms)
	if len(sleeps) != 2 || sleeps[0] != baseBackoff || sleeps[1] != 2*time.Second {
		t.Fatal(sleeps)
	}
	// mutations are never retried
	n = 0
	if _, err := doJSON[json.RawMessage](cl, context.Background(), "t", http.MethodPost, "/x", nil, false); err == nil || n != 1 {
		t.Fatal(err, n)
	}
	// non-retryable kinds are not retried even for reads
	n = 0
	nr := cfg(rt(func(*http.Request) (*http.Response, error) { n++; return resp(401, ""), nil }))
	nr.Retries = 3
	if _, err := doJSON[json.RawMessage](mk(t, nr), context.Background(), "t", http.MethodGet, "/x", nil, true); err == nil || n != 1 {
		t.Fatal(err, n)
	}
}

func TestRetryLimitsAndSleepFailure(t *testing.T) {
	n := 0
	always := rt(func(*http.Request) (*http.Response, error) { n++; return resp(503, ""), nil })
	c := cfg(always)
	c.Retries = 2
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	_, err := mk(t, c).GetRoom(context.Background(), room)
	wantKind(t, err, p.KindUnavailable)
	if n != 3 {
		t.Fatal("attempts", n)
	}
	// retry-after beyond the cap is returned, not slept
	n = 0
	long := cfg(rt(func(*http.Request) (*http.Response, error) { n++; return resp(429, "", "Retry-After", "60"), nil }))
	long.Retries = 2
	long.Sleep = func(context.Context, time.Duration) error { t.Fatal("must not sleep"); return nil }
	_, err = mk(t, long).GetRoom(context.Background(), room)
	if e := kindErr(t, err, p.KindRateLimited); e.RetryAfter != time.Minute || n != 1 {
		t.Fatal(e, n)
	}
	// a failing sleep (context done) stops retrying
	n = 0
	f := cfg(always)
	f.Retries = 2
	f.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	_, err = mk(t, f).GetRoom(context.Background(), room)
	wantKind(t, err, p.KindUnavailable)
}

// ---- API behaviour against the fake ---------------------------------------

func fakeClient(t *testing.T, opts ...dailyfake.Option) (*Client, *dailyfake.Fake, *time.Time) {
	t.Helper()
	now := t0
	var mu sync.Mutex
	f := dailyfake.New(func() time.Time { mu.Lock(); defer mu.Unlock(); return now }, opts...)
	c := mk(t, Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "fake.daily.test", APIKey: p.NewSecret(f.APIKey()), HTTPClient: f.Client(),
		Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }, Retries: -1})
	return c, f, &now
}

func TestEnsureRoomHappyAndIdempotent(t *testing.T) {
	c, f, _ := fakeClient(t)
	profile := p.GroupProfile(roomEnd)
	r1, err := c.EnsureRoom(context.Background(), room, profile)
	if err != nil || !r1.Profile.Equal(profile) {
		t.Fatal(r1, err)
	}
	r2, err := c.EnsureRoom(context.Background(), room, profile) // duplicate (400) -> readback
	if err != nil || r2 != r1 || f.RoomCount() != 1 {
		t.Fatal(r2, err, f.RoomCount())
	}
	g, _, _ := fakeClient(t, dailyfake.WithDuplicateStatus(409))
	for i := 0; i < 2; i++ {
		if _, err := g.EnsureRoom(context.Background(), room, profile); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEnsureRoomValidation(t *testing.T) {
	c, f, now := fakeClient(t)
	ctx := context.Background()
	_, err := c.EnsureRoom(ctx, "bad", p.GroupProfile(roomEnd))
	wantKind(t, err, p.KindInvalidRequest)
	bad := p.GroupProfile(roomEnd)
	bad.RecordingEnabled = true
	_, err = c.EnsureRoom(ctx, room, bad)
	wantKind(t, err, p.KindInvalidProfile)
	_, err = c.EnsureRoom(ctx, room, p.GroupProfile(t0.Add(p.MaxRoomLifetime+time.Second)))
	wantKind(t, err, p.KindInvalidProfile)
	*now = roomEnd // expiry not after the clock
	_, err = c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd))
	wantKind(t, err, p.KindInvalidProfile)
	if f.RoomCount() != 0 {
		t.Fatal("created a room for an invalid request")
	}
}

func TestEnsureRoomUnknownOutcomeResolvesByReadback(t *testing.T) {
	profile := p.GroupProfile(roomEnd)
	for name, fault := range map[string]dailyfake.Fault{
		"lost response":    {Drop: true},
		"conflict applied": {Status: 409, Apply: true},
		"5xx after apply":  {Status: 503, Apply: true},
		"bad body applied": {Body: "{"},
		"400 after apply":  {Status: 400, Apply: true},
	} {
		c, f, _ := fakeClient(t)
		f.Inject("POST", "/v1/rooms", fault)
		got, err := c.EnsureRoom(context.Background(), room, profile)
		if err != nil || got.Name != room || f.RoomCount() != 1 {
			t.Fatalf("%s: %v rooms=%d", name, err, f.RoomCount())
		}
	}
}

func TestEnsureRoomFailureModes(t *testing.T) {
	profile := p.GroupProfile(roomEnd)
	ctx := context.Background()
	// 5xx not applied: readback finds nothing, original unavailable error returned, nothing created
	c, f, _ := fakeClient(t)
	f.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 503}, dailyfake.Fault{Status: 503})
	_, err := c.EnsureRoom(ctx, room, profile)
	wantKind(t, err, p.KindUnknownOutcome) // a 5xx on a mutation may have been applied
	if f.RoomCount() != 0 {
		t.Fatal("room")
	}
	// rate limited and unauthorised are returned directly, no readback
	f.Inject("", "/v1/rooms", dailyfake.Fault{Status: 429, RetryAfter: 9})
	_, err = c.EnsureRoom(ctx, room, profile)
	if e := kindErr(t, err, p.KindRateLimited); e.RetryAfter != 9*time.Second {
		t.Fatal(e)
	}
	f.Inject("", "/v1/rooms", dailyfake.Fault{Status: 401})
	_, err = c.EnsureRoom(ctx, room, profile)
	wantKind(t, err, p.KindUnauthorised)
	// an existing room that differs is never adopted
	other := p.GroupProfile(roomEnd)
	other.MaxConnections = 5
	if _, err := c.EnsureRoom(ctx, room, other); err != nil {
		t.Fatal(err)
	}
	_, err = c.EnsureRoom(ctx, room, profile)
	wantKind(t, err, p.KindMismatch)
	if f.RoomCount() != 1 {
		t.Fatal("second room created")
	}
	// the create response itself differing is a mismatch too
	bad := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) {
		return resp(200, `{"name":"other","privacy":"private"}`), nil
	})))
	_, err = bad.EnsureRoom(ctx, room, profile)
	wantKind(t, err, p.KindMismatch)
	// a public room is a mismatch
	pub := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) {
		return resp(200, `{"name":"`+room+`","privacy":"public","url":"https://fake.daily.test/`+room+`","config":{"exp":1800003600,"max_participants":12,"eject_at_room_exp":true,"enable_recording":""}}`), nil
	})))
	_, err = pub.EnsureRoom(ctx, room, profile)
	wantKind(t, err, p.KindMismatch)
}

func perms(presence, send, receive, admin string) string {
	return `{"hasPresence":` + presence + `,"canSend":` + send + `,"canReceive":` + receive + `,"canAdmin":` + admin + `}`
}

func TestRoomReadbackParsing(t *testing.T) {
	good := func(mod string) string {
		return `{"name":"` + room + `","privacy":"private","url":"https://fake.daily.test/` + room + `","config":{"exp":1800003600,"max_participants":12,"eject_at_room_exp":true` + mod + `}}`
	}
	read := func(body string) (p.Room, error) {
		return mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(200, body), nil }))).GetRoom(context.Background(), room)
	}
	// recording: false and "" are off; absent, null, "cloud" and true are ON (fail closed)
	for mod, on := range map[string]bool{`,"enable_recording":""`: false, `,"enable_recording":false`: false, ``: true,
		`,"enable_recording":null`: true, `,"enable_recording":"cloud"`: true, `,"enable_recording":true`: true} {
		r, err := read(good(mod))
		if err != nil || r.Profile.RecordingEnabled != on {
			t.Fatalf("%q: %v %v", mod, r.Profile.RecordingEnabled, err)
		}
	}
	if r, _ := read(good(`,"enforce_unique_user_ids":true,"enable_recording":""`)); !r.Profile.EnforceUniqueUserIDs {
		t.Fatal("unique")
	}
	// safe: transcription off in any spelling; permissions absent (Daily defaults) or explicitly participant-only
	for _, mod := range []string{`,"enable_transcription_storage":false,"enable_recording":""`, `,"enable_transcription_storage":null,"enable_recording":""`,
		`,"permissions":` + perms("true", "true", `{"base":true}`, `false`) + `,"enable_recording":""`,
		`,"permissions":` + perms("true", "true", `{"base":true}`, `[]`) + `,"enable_recording":""`} {
		if _, err := read(good(mod)); err != nil {
			t.Fatalf("%s: %v", mod, err)
		}
	}
	for _, body := range []string{
		strings.Replace(good(""), room+`","privacy`, `x","privacy`, 1),
		strings.Replace(good(""), `"exp":1800003600,`, ``, 1),
		strings.Replace(good(""), `"max_participants":12,`, ``, 1),
		strings.Replace(good(""), `,"eject_at_room_exp":true`, ``, 1),
		strings.Replace(good(""), `https://fake.daily.test/`, `http://x.test/`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`+room, `https://fake.daily.test/`+room+`?token=1`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`+room, `https://fake.daily.test/other`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`, `https://u@fake.daily.test/`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`, `https://evil.test/`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`, `https://fake.daily.test.evil.test/`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`+room, `https://fake.daily.test/opaque%2Droom-00000001`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`+room, `https:fake.daily.test/`+room, 1),
		good(`,"enable_transcription_storage":true`),
		good(`,"enable_transcription_storage":"cloud"`),
		good(`,"permissions":` + perms("true", "true", `{"base":true}`, `true`)),
		good(`,"permissions":` + perms("true", "true", `{"base":true}`, `["transcription"]`)),
		good(`,"permissions":` + perms("false", "true", `{"base":true}`, `false`)),
		good(`,"permissions":` + perms("true", "false", `{"base":true}`, `false`)),
		good(`,"permissions":` + perms("true", "true", `{"base":false}`, `false`)),
		good(`,"permissions":` + perms("true", "true", `{}`, `false`)),
		good(`,"permissions":` + perms("true", "true", `"all"`, `false`)),
		good(`,"permissions":{"canSend":true,"canReceive":{"base":true},"canAdmin":false}`),
		good(`,"permissions":{"hasPresence":true,"canReceive":{"base":true},"canAdmin":false}`),
		strings.Replace(good(""), `https://fake.daily.test/`+room, `https://fake.daily.test/`+room+`#f`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`, `https:///`, 1),
		strings.Replace(good(""), `https://fake.daily.test/`, `://`, 1),
	} {
		_, err := read(body)
		wantKind(t, err, p.KindMismatch)
	}
}

func TestGetAndCloseRoom(t *testing.T) {
	c, f, _ := fakeClient(t)
	ctx := context.Background()
	_, err := c.GetRoom(ctx, "bad")
	wantKind(t, err, p.KindInvalidRequest)
	_, err = c.GetRoom(ctx, room)
	wantKind(t, err, p.KindNotFound)
	if err := c.CloseRoom(ctx, "bad"); !errors.Is(err, p.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if err := c.CloseRoom(ctx, room); err != nil { // absent is success
		t.Fatal(err)
	}
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseRoom(ctx, room); err != nil || f.RoomCount() != 0 {
		t.Fatal(err)
	}
	f.Inject("DELETE", "/v1/rooms/", dailyfake.Fault{Status: 503})
	if err := c.CloseRoom(ctx, room); !errors.Is(err, p.ErrUnknownOutcome) {
		t.Fatal(err)
	}
}

func TestExpiredRoomDisappears(t *testing.T) {
	c, f, now := fakeClient(t)
	ctx := context.Background()
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	*now = roomEnd
	_, err := c.GetRoom(ctx, room)
	wantKind(t, err, p.KindNotFound)
	if f.RoomCount() != 0 {
		t.Fatal("room kept")
	}
}

// ---- secrets never escape -------------------------------------------------

func TestConcurrentEnsureRoomOneRoom(t *testing.T) {
	for _, dup := range []int{400, 409} {
		c, f, _ := fakeClient(t, dailyfake.WithDuplicateStatus(dup))
		var wg sync.WaitGroup
		errs := make([]error, 8)
		rooms := make([]p.Room, 8)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rooms[i], errs[i] = c.EnsureRoom(context.Background(), room, p.GroupProfile(roomEnd))
			}()
		}
		wg.Wait()
		for i := range errs {
			if errs[i] != nil || rooms[i] != rooms[0] {
				t.Fatal(i, errs[i])
			}
		}
		if f.RoomCount() != 1 {
			t.Fatal("rooms", f.RoomCount())
		}
	}
}

func TestIssueEntryTokenRules(t *testing.T) {
	c, f, now := fakeClient(t)
	ctx := context.Background()
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	req := p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)}
	cred, err := c.IssueEntryToken(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*p.TokenRequest){
		"over the cap": func(r *p.TokenRequest) { r.Expires = r.NotBefore.Add(3 * time.Minute) },
		"future-dated": func(r *p.TokenRequest) { r.NotBefore = t0.Add(time.Hour); r.Expires = r.NotBefore.Add(time.Minute) },
		"a year ahead": func(r *p.TokenRequest) {
			r.NotBefore = t0.Add(8760 * time.Hour)
			r.Expires = r.NotBefore.Add(2 * time.Minute)
		},
		"just past skew": func(r *p.TokenRequest) {
			r.NotBefore = t0.Add(6 * time.Second)
			r.Expires = r.NotBefore.Add(time.Minute)
		},
		"long expired": func(r *p.TokenRequest) { r.NotBefore = t0.Add(-time.Hour); r.Expires = r.NotBefore.Add(time.Minute) },
		"already expired": func(r *p.TokenRequest) {
			r.NotBefore = t0.Add(-100 * time.Second)
			r.Expires = r.NotBefore.Add(time.Minute)
		},
		"slot out of range": func(r *p.TokenRequest) { r.Slot = 0 },
	}
	for name, mod := range bad {
		r := req
		mod(&r)
		if _, err := c.IssueEntryToken(ctx, r); !errors.Is(err, p.ErrInvalidRequest) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	ok := req
	ok.NotBefore, ok.Expires = t0.Add(5*time.Second), t0.Add(65*time.Second) // within the skew
	if _, err := c.IssueEntryToken(ctx, ok); err != nil {
		t.Fatal(err)
	}
	// the fake honours the token: join works inside the window
	if _, err := f.Join(room, cred.Reveal()); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(time.Hour)
	if _, err := c.IssueEntryToken(ctx, req); !errors.Is(err, p.ErrInvalidRequest) {
		t.Fatal(err)
	}
	*now = t0
	// provider failures: a mutation answered 5xx is an unknown outcome
	f.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Status: 503})
	_, err = c.IssueEntryToken(ctx, req)
	wantKind(t, err, p.KindUnknownOutcome)
	for _, body := range []string{`{"token":""}`, `{"token":"a b"}`} {
		f.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Apply: true, Body: body})
		_, err = c.IssueEntryToken(ctx, req)
		wantKind(t, err, p.KindUnknownOutcome)
	}
}

func TestTokenRequestBodyAndDefaults(t *testing.T) {
	var sent map[string]map[string]any
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &sent)
		return resp(200, `{"token":"`+dailyfake.FakeToken(room, aliasA+"-2", t0.Unix(), t0.Unix()+60, 1)+`"}`), nil
	})))
	// zero NotBefore/Expires: now, and the 60 s default lifetime
	if _, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 2}); err != nil {
		t.Fatal(err)
	}
	props := sent["properties"]
	for k, want := range map[string]any{"is_owner": false, "enable_recording": false, "enable_recording_ui": false,
		"start_cloud_recording": false, "auto_start_transcription": false, "user_id": aliasA + "-2",
		"room_name": room, "nbf": float64(t0.Unix()), "exp": float64(t0.Unix() + 60)} {
		if props[k] != want {
			t.Fatalf("%s=%v", k, props[k])
		}
	}
	for _, k := range []string{"eject_at_token_exp", "eject_after_elapsed", "user_name", "start_audio_off", "start_video_off"} {
		if _, present := props[k]; present {
			t.Fatalf("%s must be omitted", k)
		}
	}
	if perms := props["permissions"].(map[string]any); perms["canAdmin"] != false || perms["canSend"] != true {
		t.Fatal("permissions", perms)
	}
}

func joinSlots(t *testing.T, c *Client, f *dailyfake.Fake, n int) []string {
	t.Helper()
	var ids []string
	for slot := 1; slot <= n; slot++ {
		cred, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: slot, NotBefore: t0, Expires: t0.Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		id, err := f.Join(room, cred.Reveal())
		if err != nil {
			t.Fatal(slot, err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestPresenceAndCap(t *testing.T) {
	c, f, now := fakeClient(t)
	ctx := context.Background()
	_, err := c.Presence(ctx, "bad")
	wantKind(t, err, p.KindInvalidRequest)
	_, err = c.Presence(ctx, room) // room does not exist
	wantKind(t, err, p.KindNotFound)
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	list, err := c.Presence(ctx, room)
	if err != nil || list == nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	joinSlots(t, c, f, 12) // one person on 12 devices: one provider user id per slot
	over, err := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: al(t, aliasB), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Join(room, over.Reveal()); !errors.Is(err, dailyfake.ErrRoomFull) {
		t.Fatal("13th connection", err)
	}
	// the same device slot again displaces the older connection (Daily,
	// 2026-11-13); presence lists both for ~30 s, de-duplicated to the newest
	*now = now.Add(time.Second)
	dup, _ := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)})
	newest, err := f.Join(room, dup.Reveal())
	if err != nil {
		t.Fatal("same device slot twice", err)
	}
	list, err = c.Presence(ctx, room)
	if err != nil || len(list) != 12 || list[0].Alias.String() != aliasA || list[0].Slot != 1 || list[0].SessionID != newest || list[11].Slot != 12 {
		t.Fatal(len(list), err, list[0])
	}
	f.Inject("GET", "/v1/rooms/", dailyfake.Fault{Status: 401})
	_, err = c.Presence(ctx, room)
	wantKind(t, err, p.KindUnauthorised)
}

func TestPresenceMismatches(t *testing.T) {
	serve := func(body string) *Client {
		return mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(200, body), nil })))
	}
	entry := func(mod func(m map[string]any)) string {
		m := map[string]any{"id": "s1", "userId": aliasA + "-1", "room": room, "joinTime": "2027-01-15T08:00:00Z"}
		mod(m)
		b, _ := json.Marshal(m)
		return string(b)
	}
	page := func(total string, entries ...string) string {
		return `{"total_count":` + total + `,"data":[` + strings.Join(entries, ",") + `]}`
	}
	many := make([]string, maxPresence+1)
	for i := range many {
		many[i] = entry(func(map[string]any) {})
	}
	for name, body := range map[string]string{
		"no total":                   `{"data":[]}`,
		"total below data":           page("0", entry(func(map[string]any) {})),
		"conflicting session owners": page("2", entry(func(map[string]any) {}), entry(func(m map[string]any) { m["userId"] = aliasB + "-1" })),
		"other room":                 page("1", entry(func(m map[string]any) { m["room"] = "other" })),
		"empty id":                   page("1", entry(func(m map[string]any) { m["id"] = "" })),
		"bad id":                     page("1", entry(func(m map[string]any) { m["id"] = "a b" })),
		"user not a slot":            page("1", entry(func(m map[string]any) { m["userId"] = "plain" })),
		"slot too big":               page("1", entry(func(m map[string]any) { m["userId"] = aliasA + "-100" })),
		"no join time":               page("1", entry(func(m map[string]any) { delete(m, "joinTime") })),
		"join time unix 0":           page("1", entry(func(m map[string]any) { m["joinTime"] = "1970-01-01T00:00:00Z" })),
		"join time 2100":             page("1", entry(func(m map[string]any) { m["joinTime"] = "2100-01-01T00:00:00Z" })),
	} {
		_, err := serve(body).Presence(context.Background(), room)
		if p.KindOf(err) != p.KindMismatch {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Review 2 minor 3: more listings than one page (our bound, or the
// provider's total above the page) is not a failure: the de-duplicated
// partial list with KindTruncated.
func TestPresenceTruncated(t *testing.T) {
	serve := func(body string) *Client {
		return mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(200, body), nil })))
	}
	entry := func(i int) string {
		return `{"id":"s` + strconv.Itoa(i) + `","userId":"` + aliasA + `-1","room":"` + room + `","joinTime":"2027-01-15T08:00:` + fmt.Sprintf("%02d", i%60) + `Z"}`
	}
	many := make([]string, maxPresence+1)
	for i := range many {
		many[i] = entry(i)
	}
	for name, body := range map[string]string{
		"over our bound":     `{"total_count":` + strconv.Itoa(len(many)) + `,"data":[` + strings.Join(many, ",") + `]}`,
		"provider paginated": `{"total_count":500,"data":[` + entry(1) + `]}`,
	} {
		got, err := serve(body).Presence(context.Background(), room)
		if !errors.Is(err, p.ErrTruncated) || len(got) != 1 {
			t.Fatalf("%s: %v %d", name, err, len(got))
		}
	}
}

func TestStaleDecodeDoesNotLeakAcrossRetries(t *testing.T) {
	n := 0
	c := cfg(rt(func(*http.Request) (*http.Response, error) {
		n++
		if n == 1 { // type error AFTER recording was decoded: encoding/json keeps the decoded fields
			return resp(200, `{"name":"`+room+`","privacy":5,"url":"https://fake.daily.test/`+room+`","config":{"exp":1800003600,"max_participants":12,"eject_at_room_exp":true,"enable_recording":""}}`), nil
		}
		return resp(200, `{"name":"`+room+`","privacy":"private","url":"https://fake.daily.test/`+room+`","config":{"exp":1800003600,"max_participants":12,"eject_at_room_exp":true}}`), nil
	}))
	c.Retries = 2
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	got, err := mk(t, c).GetRoom(context.Background(), room)
	if err != nil || n != 2 || !got.Profile.RecordingEnabled {
		t.Fatalf("recording must read as ENABLED (fail closed): %+v err=%v attempts=%d", got.Profile, err, n)
	}
}

func TestEnsureRoomReadbackMismatchIsNotRetryable(t *testing.T) {
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return resp(503, ""), nil
		}
		return resp(200, `{"name":"`+room+`","privacy":"private","url":"https://evil.test/`+room+`","config":{"exp":1800003600,"max_participants":12,"eject_at_room_exp":true,"enable_recording":""}}`), nil
	})))
	_, err := c.EnsureRoom(context.Background(), room, p.GroupProfile(roomEnd))
	wantKind(t, err, p.KindMismatch)
}

func TestSetRoomExpiry(t *testing.T) {
	c, f, now := fakeClient(t)
	ctx := context.Background()
	_, err := c.SetRoomExpiry(ctx, "bad", roomEnd)
	wantKind(t, err, p.KindInvalidRequest)
	_, err = c.SetRoomExpiry(ctx, room, t0.Add(p.MaxRoomLifetime+time.Second))
	wantKind(t, err, p.KindInvalidProfile)
	_, err = c.SetRoomExpiry(ctx, room, t0.Add(-time.Second))
	wantKind(t, err, p.KindInvalidProfile)
	_, err = c.SetRoomExpiry(ctx, room, roomEnd.Add(time.Hour)) // no such room
	wantKind(t, err, p.KindNotFound)
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	later := roomEnd.Add(time.Hour)
	got, err := c.SetRoomExpiry(ctx, room, later)
	if err != nil || !got.Profile.ExpiresAt.Equal(later) || !got.Profile.Equal(p.GroupProfile(later)) {
		t.Fatal(got, err)
	}
	*now = roomEnd.Add(time.Minute) // past the OLD expiry: the room is still there
	if f.RoomCount() != 1 {
		t.Fatal("expiry did not move")
	}
	*now = t0
	// pre-read unavailable: nothing was written, the read error is returned
	f.Inject("GET", "/v1/rooms/", dailyfake.Fault{Status: 503})
	_, err = c.SetRoomExpiry(ctx, room, later.Add(time.Hour))
	wantKind(t, err, p.KindUnavailable)
	// write lost
	f.Inject("POST", "/v1/rooms/", dailyfake.Fault{Drop: true})
	_, err = c.SetRoomExpiry(ctx, room, later.Add(2*time.Hour))
	wantKind(t, err, p.KindUnknownOutcome)
	// readback finds an unsafe room, or a different expiry
	unsafe := `{"name":"` + room + `","privacy":"private","url":"https://fake.daily.test/` + room + `","config":{"exp":%d,"max_participants":12,"eject_at_room_exp":true,"enable_recording":"cloud"}}`
	for _, exp := range []int64{later.Unix(), later.Unix() + 1} {
		body := strings.Replace(unsafe, "%d", strconv.FormatInt(exp, 10), 1)
		if exp != later.Unix() {
			body = strings.Replace(body, `"cloud"`, `""`, 1)
		}
		m := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				return resp(200, "{}"), nil
			}
			return resp(200, body), nil
		})))
		_, err = m.SetRoomExpiry(ctx, room, later)
		wantKind(t, err, p.KindMismatch)
	}
}

func TestSetRoomExpiryUnsafeReadback(t *testing.T) {
	posts := 0
	m := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			posts++
			return resp(200, "{}"), nil
		}
		if posts == 0 {
			return resp(200, roomBody(roomEnd.Unix())), nil
		}
		return resp(200, roomBody(1800007200, [2]string{`"enable_recording":""`, `"enable_recording":"","enable_transcription_storage":true`})), nil
	})))
	_, err := m.SetRoomExpiry(context.Background(), room, time.Unix(1800007200, 0))
	wantKind(t, err, p.KindMismatch)
}

func TestEjectAndBan(t *testing.T) {
	c, f, now := fakeClient(t)
	ctx := context.Background()
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	ids := joinSlots(t, c, f, 2)
	for _, bad := range [][]string{nil, {"a b"}, make([]string, 101)} {
		if err := c.Eject(ctx, room, bad...); !errors.Is(err, p.ErrInvalidRequest) {
			t.Fatal(bad, err)
		}
	}
	if err := c.Eject(ctx, "bad", ids[0]); !errors.Is(err, p.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if err := c.Eject(ctx, room, ids[0]); err != nil {
		t.Fatal(err)
	}
	// the ejected session is no longer live (presence still lists it for
	// ~30 s): ejecting it again is not_live, the live one is ejected
	if err := c.Eject(ctx, room, ids[0], ids[1]); !errors.Is(err, p.ErrNotLive) {
		t.Fatal(err)
	}
	if list, _ := c.Presence(ctx, room); len(list) != 2 {
		t.Fatal("presence lags departures", list)
	}
	ids = joinSlots(t, c, f, 1)
	*now = now.Add(dailyfake.DefaultPresenceLag)
	if list, _ := c.Presence(ctx, room); len(list) != 1 || list[0].SessionID != ids[0] {
		t.Fatal("eject did not end exactly those sessions", list)
	}
	if err := c.Eject(ctx, ghost, ids[0]); !errors.Is(err, p.ErrNotFound) {
		t.Fatal(err)
	}
	// ban in a call: a FRESH token cannot rejoin while the call lasts
	if err := c.Ban(ctx, "bad", aliasA+"-2"); !errors.Is(err, p.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if err := c.Ban(ctx, room, "not-a-slot"); !errors.Is(err, p.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if err := c.Ban(ctx, room, aliasA+"-2"); err != nil {
		t.Fatal(err)
	}
	fresh, _ := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 2, NotBefore: t0, Expires: t0.Add(time.Minute)})
	if _, err := f.Join(room, fresh.Reveal()); !errors.Is(err, dailyfake.ErrBanned) {
		t.Fatal(err)
	}
	// the last connection is banned out: the call ends; a ban with nobody in
	// the call is 404 and records nothing (the user then joins normally)
	if err := c.Ban(ctx, room, aliasA+"-1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Ban(ctx, room, aliasA+"-2"); !errors.Is(err, p.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := f.Join(room, fresh.Reveal()); err != nil {
		t.Fatal("a 404 ban was recorded", err)
	}
	// lost response: unknown outcome, never "applied or not" guessed
	f.Inject("POST", "/v1/rooms/", dailyfake.Fault{Drop: true})
	if err := c.Ban(ctx, room, aliasA+"-1"); !p.UnknownOutcome(err) {
		t.Fatal(err)
	}
}

func TestFakeRefusesOwnerRecordingTokens(t *testing.T) {
	// the client never asks for them, but a regression that did would be caught by the fake
	f := dailyfake.New(func() time.Time { return t0 })
	h := rt(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(bytes.Replace(b, []byte(`"is_owner":false`), []byte(`"is_owner":true`), 1)))
		return f.RoundTrip(r)
	})
	c := mk(t, Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "fake.daily.test", APIKey: p.NewSecret(f.APIKey()), HTTPClient: &http.Client{Transport: h},
		Now: func() time.Time { return t0 }, Retries: -1})
	_, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1})
	wantKind(t, err, p.KindInvalidRequest)
}

// ---- secrets never escape -------------------------------------------------

func TestNoSecretsInErrors(t *testing.T) {
	const key = "super-secret-api-key"
	f := dailyfake.New(func() time.Time { return t0 }, dailyfake.WithAPIKey(key))
	c := mk(t, Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "fake.daily.test", APIKey: p.NewSecret(key), HTTPClient: f.Client(), Now: func() time.Time { return t0 }, Retries: -1})
	ctx := context.Background()
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	treq := p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)}
	cred, err := c.IssueEntryToken(ctx, treq)
	if err != nil {
		t.Fatal(err)
	}
	token := cred.Reveal()
	var errs []error
	for _, status := range []int{400, 401, 404, 409, 429, 503} {
		for _, call := range []func() error{
			func() error { _, e := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); return e },
			func() error { _, e := c.GetRoom(ctx, room); return e },
			func() error { return c.CloseRoom(ctx, ghost) },
			func() error { _, e := c.IssueEntryToken(ctx, treq); return e },
			func() error { _, e := c.Presence(ctx, room); return e },
			func() error { _, e := c.SetRoomExpiry(ctx, room, roomEnd.Add(time.Hour)); return e },
			func() error { return c.Eject(ctx, room, "session-1") },
			func() error { return c.Ban(ctx, room, aliasA+"-1") },
		} {
			// the raw body is served on EVERY error status, so a leak would show
			f.Inject("", "/v1/", dailyfake.Fault{Status: status, Body: "RAW-BODY " + key + " " + token})
			errs = append(errs, call())
		}
	}
	f.Inject("", "/v1/", dailyfake.Fault{Drop: true})
	_, e := c.GetRoom(ctx, room)
	errs = append(errs, e)
	served := 0
	for _, err := range errs {
		if err == nil {
			continue
		}
		served++
		for _, s := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err), fmt.Sprintf("%v", fmt.Errorf("wrap: %w", err))} {
			for _, bad := range []string{key, token, "RAW-BODY", "127.0.0.1", "Bearer"} {
				if strings.Contains(s, bad) {
					t.Fatalf("error leaks %q: %s", bad, s)
				}
			}
		}
	}
	if served < 40 {
		t.Fatal("too few error paths exercised", served)
	}
	for _, s := range []string{fmt.Sprintf("%v", p.NewSecret(key)), fmt.Sprintf("%+v", cred), fmt.Sprintf("%#v", cred)} {
		if strings.Contains(s, key) || strings.Contains(s, token) {
			t.Fatal(s)
		}
	}
}

// ---- no wall clock --------------------------------------------------------

// wallClockUses reports selectors that read or schedule against the wall clock,
// whether called (time.Now()) or passed as a value (Now: time.Now).
func wallClockUses(t *testing.T, name, src string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	banned := map[string]bool{"Now": true, "Since": true, "Until": true, "After": true, "Tick": true, "AfterFunc": true}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && banned[sel.Sel.Name] {
				found = append(found, "time."+sel.Sel.Name)
			}
		}
		return true
	})
	return found
}

func TestWallClockCheckerSeesCallsAndValues(t *testing.T) {
	for src, want := range map[string]int{
		"package x\nimport \"time\"\nvar a = time.Now()\n":                                        1,
		"package x\nimport \"time\"\nvar a = struct{ N func() time.Time }{time.Now}\n":            1,
		"package x\nimport \"time\"\nvar a = time.Since\nvar b = time.After\nvar c = time.Tick\n": 3,
		"package x\nimport \"time\"\nvar a = time.Second\nfunc f(t time.Time) { t.After(t) }\n":   0,
	} {
		if got := wallClockUses(t, "x.go", src); len(got) != want {
			t.Fatalf("%q: %v", src, got)
		}
	}
}

func TestSourceNeverReadsWallClock(t *testing.T) {
	checked := 0
	for _, dir := range []string{".", "../provider4meetingus", "../internal/dailyfake"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			if uses := wallClockUses(t, e.Name(), string(b)); len(uses) > 0 {
				t.Fatalf("%s uses %v; use the injected clock", filepath.Join(dir, e.Name()), uses)
			}
			checked++
		}
	}
	if checked < 6 {
		t.Fatal("sources not found", checked)
	}
}

// roomBody renders a room response with overridable fields.
func roomBody(exp int64, mods ...[2]string) string {
	b := `{"name":"` + room + `","privacy":"private","url":"https://fake.daily.test/` + room + `","config":{"exp":` + strconv.FormatInt(exp, 10) +
		`,"max_participants":12,"eject_at_room_exp":true,"enforce_unique_user_ids":true,"enable_recording":""}}`
	for _, m := range mods {
		b = strings.Replace(b, m[0], m[1], 1)
	}
	return b
}

func TestSetRoomExpiryFullProfileReadback(t *testing.T) {
	later := roomEnd.Add(time.Hour)
	for name, mod := range map[string][2]string{
		"public":         {`"privacy":"private"`, `"privacy":"public"`},
		"larger cap":     {`"max_participants":12`, `"max_participants":200`},
		"eject off":      {`"eject_at_room_exp":true`, `"eject_at_room_exp":false`},
		"unique off":     {`"enforce_unique_user_ids":true`, `"enforce_unique_user_ids":false`},
		"recording on":   {`"enable_recording":""`, `"enable_recording":"cloud"`},
		"recording gone": {`,"enable_recording":""`, ``},
		"other expiry":   {`"exp":` + strconv.FormatInt(later.Unix(), 10), `"exp":` + strconv.FormatInt(later.Unix()+1, 10)},
	} {
		posts := 0
		c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				posts++
				return resp(200, "{}"), nil
			}
			if posts == 0 { // the pre-read: a good, open room
				return resp(200, roomBody(roomEnd.Unix())), nil
			}
			return resp(200, roomBody(later.Unix(), mod)), nil
		})))
		_, err := c.SetRoomExpiry(context.Background(), room, later)
		if p.KindOf(err) != p.KindMismatch || posts != 1 {
			t.Fatalf("%s: %v posts=%d", name, err, posts)
		}
	}
	// readback unavailable after an accepted write: unknown outcome
	posts := 0
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			posts++
			return resp(200, "{}"), nil
		}
		if posts == 0 {
			return resp(200, roomBody(roomEnd.Unix())), nil
		}
		return resp(503, ""), nil
	})))
	_, err := c.SetRoomExpiry(context.Background(), room, later)
	wantKind(t, err, p.KindUnknownOutcome)
	// success returns the full profile
	posts = 0
	ok := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			posts++
			return resp(200, "{}"), nil
		}
		return resp(200, roomBody(map[bool]int64{false: roomEnd.Unix(), true: later.Unix()}[posts > 0])), nil
	})))
	got, err := ok.SetRoomExpiry(context.Background(), room, later)
	if err != nil || !got.Profile.Equal(p.GroupProfile(later)) {
		t.Fatal(got, err)
	}
}

func TestSetRoomExpiryNeverWritesToClosedOrDifferentRooms(t *testing.T) {
	later := t0.Add(2 * time.Hour)
	for name, retained := range map[string]bool{"expired rooms disappear": false, "expired rooms persist": true} {
		var opts []dailyfake.Option
		if retained {
			opts = append(opts, dailyfake.WithExpiredRoomsRetained())
		}
		c, f, now := fakeClient(t, opts...)
		ctx := context.Background()
		if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
			t.Fatal(err)
		}
		*now = roomEnd.Add(time.Minute) // the epoch is closed
		// a POST would reopen a retained room: make any write fail the test
		f.Inject("POST", "/v1/rooms/", dailyfake.Fault{Status: 500, Body: "WRITE-ATTEMPTED"})
		_, err := c.SetRoomExpiry(ctx, room, now.Add(time.Hour))
		if p.KindOf(err) != p.KindNotFound || p.StatusOf(err) == 500 {
			t.Fatalf("%s: %v", name, err)
		}
		_ = later
	}
	// a room that is not a safe group profile is never written to
	posts := 0
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			posts++
		}
		return resp(200, roomBody(roomEnd.Unix(), [2]string{`"privacy":"private"`, `"privacy":"public"`})), nil
	})))
	_, err := c.SetRoomExpiry(context.Background(), room, roomEnd.Add(time.Hour))
	wantKind(t, err, p.KindMismatch)
	if posts != 0 {
		t.Fatal("wrote to a differing room")
	}
}

func TestGroupRoomModeIsEnforcedBeforeAnyRequest(t *testing.T) {
	requests := 0
	c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { requests++; return resp(200, "{}"), nil })))
	live := strings.Replace(room, "grpt-", "grpl-", 1)
	tooShort := room[:len(room)-1]
	ctx := context.Background()
	for _, name := range []string{legacy, live, tooShort, "", "bad", strings.ToUpper(room)} {
		ops := map[string]func() error{
			"ensure": func() error { _, e := c.EnsureRoom(ctx, name, p.GroupProfile(roomEnd)); return e },
			"get":    func() error { _, e := c.GetRoom(ctx, name); return e },
			"close":  func() error { return c.CloseRoom(ctx, name) },
			"expiry": func() error { _, e := c.SetRoomExpiry(ctx, name, roomEnd); return e },
			"token": func() error {
				_, e := c.IssueEntryToken(ctx, p.TokenRequest{Room: name, Alias: al(t, aliasA), Slot: 1})
				return e
			},
			"presence": func() error { _, e := c.Presence(ctx, name); return e },
			"eject":    func() error { return c.Eject(ctx, name, "s1") },
			"ban":      func() error { return c.Ban(ctx, name, aliasA+"-1") },
			"banalias": func() error { _, e := c.BanAlias(ctx, name, al(t, aliasA)); return e },
		}
		for op, call := range ops {
			if err := call(); !errors.Is(err, p.ErrInvalidRequest) || !p.DefinitelyNotApplied(err) {
				t.Fatalf("%s %q: %v", op, name, err)
			}
		}
	}
	if requests != 0 {
		t.Fatalf("%d requests left the client for foreign room names", requests)
	}
	// a live client refuses test rooms the same way, and accepts its own
	l := cfg(rt(func(*http.Request) (*http.Response, error) { requests++; return resp(404, ""), nil }))
	l.Mode = p.ModeLive
	lc := mk(t, l)
	if _, err := lc.GetRoom(ctx, room); !errors.Is(err, p.ErrInvalidRequest) || requests != 0 {
		t.Fatal(err, requests)
	}
	if _, err := lc.GetRoom(ctx, live); !errors.Is(err, p.ErrNotFound) || requests != 1 {
		t.Fatal(err, requests)
	}
	for _, mode := range []p.Mode{"", "other"} {
		bad := cfg(http.DefaultTransport)
		bad.Mode = mode
		if _, err := New(bad); !errors.Is(err, p.ErrInvalidRequest) {
			t.Fatal(mode, err)
		}
	}
}

func TestEnsureRoomReadbackOutcomes(t *testing.T) {
	good := roomBody(roomEnd.Unix())
	for name, tc := range map[string]struct {
		create, readback int
		want             p.Kind
	}{
		"409 then readback 503": {409, 503, p.KindUnknownOutcome},
		"400 then readback 503": {400, 503, p.KindUnknownOutcome},
		"409 then readback 429": {409, 429, p.KindUnknownOutcome},
		"409 then readback 401": {409, 401, p.KindUnknownOutcome},
		"503 then readback 503": {503, 503, p.KindUnknownOutcome},
		// an "exists" answer followed by a lagging 404 readback may still have applied (review m2)
		"409 then readback 404x2": {409, 404, p.KindUnknownOutcome},
		"400 then readback 404x2": {400, 404, p.KindUnknownOutcome},
		"503 then readback 404x2": {503, 404, p.KindUnknownOutcome},
	} {
		creates := 0
		c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				creates++
				return resp(tc.create, ""), nil
			}
			return resp(tc.readback, ""), nil
		})))
		_, err := c.EnsureRoom(context.Background(), room, p.GroupProfile(roomEnd))
		if p.KindOf(err) != tc.want {
			t.Fatalf("%s: %v", name, err)
		}
		if tc.readback == 404 && creates != 2 {
			t.Fatalf("%s: create must be retried exactly once, got %d", name, creates)
		}
		if tc.readback != 404 && creates != 1 {
			t.Fatalf("%s: creates=%d", name, creates)
		}
	}
	// a room that vanished between conflict and readback is created on the retry
	n := 0
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		n++
		switch n {
		case 1:
			return resp(409, ""), nil
		case 2:
			return resp(404, ""), nil
		}
		return resp(200, good), nil
	})))
	if got, err := c.EnsureRoom(context.Background(), room, p.GroupProfile(roomEnd)); err != nil || got.Name != room || n != 3 {
		t.Fatal(got, err, n)
	}
}

// TestEnsureRoomNeverReportsNotAppliedAfterMaybeApplied: once any attempt may
// have applied, no later definite answer can turn the result into "not applied"
// (transport review m2).
func TestEnsureRoomNeverReportsNotAppliedAfterMaybeApplied(t *testing.T) {
	for name, seq := range map[string][]int{
		"503 404 400 404": {503, 404, 400, 404},
		"503 404 429":     {503, 404, 429},
		"409 404 401":     {409, 404, 401},
		"400 404 422":     {400, 404, 422},
	} {
		n := 0
		c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
			st := seq[n]
			n++
			return resp(st, ""), nil
		})))
		_, err := c.EnsureRoom(context.Background(), room, p.GroupProfile(roomEnd))
		if !p.UnknownOutcome(err) || p.DefinitelyNotApplied(err) || n != len(seq) {
			t.Fatalf("%s: %v (requests %d)", name, err, n)
		}
	}
	// a definite refusal of the FIRST create is still definite
	c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(429, ""), nil })))
	if _, err := c.EnsureRoom(context.Background(), room, p.GroupProfile(roomEnd)); !p.DefinitelyNotApplied(err) {
		t.Fatal(err)
	}
}

// TestOutcomeKindTable enumerates (operation x response) -> kind, and checks the
// DefinitelyNotApplied / UnknownOutcome labelling is consistent for every cell.
func TestOutcomeKindTable(t *testing.T) {
	type resp3 struct {
		name   string
		status int // 0 = transport error, -1 = 200 with undecodable body
		hdr    []string
	}
	responses := []resp3{
		{"400", 400, nil}, {"401", 401, nil}, {"403", 403, nil}, {"404", 404, nil}, {"409", 409, nil}, {"422", 422, nil},
		{"429", 429, []string{"Retry-After", "2"}}, {"408", 408, nil}, {"500", 500, nil}, {"503", 503, nil}, {"302", 302, nil},
		{"transport", 0, nil}, {"badjson", -1, nil},
	}
	unknownish := map[string]bool{"408": true, "500": true, "503": true, "302": true, "transport": true, "badjson": true}
	definite := map[string]p.Kind{"400": p.KindInvalidRequest, "401": p.KindUnauthorised, "403": p.KindUnauthorised, "404": p.KindNotFound,
		"409": p.KindConflict, "422": p.KindInvalidRequest, "429": p.KindRateLimited}
	ctx := context.Background()
	alias := al(t, aliasA)
	ops := []struct {
		name     string
		mutation bool
		call     func(c *Client) error
		// exceptions overriding the generic expectation, keyed by response name
		special map[string]p.Kind
		nilOn   map[string]bool
	}{
		{"get", false, func(c *Client) error { _, e := c.GetRoom(ctx, room); return e }, nil, nil},
		{"presence", false, func(c *Client) error { _, e := c.Presence(ctx, room); return e }, nil, nil},
		{"close", true, func(c *Client) error { return c.CloseRoom(ctx, room) }, nil, map[string]bool{"404": true}},
		{"token", true, func(c *Client) error {
			_, e := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: alias, Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)})
			return e
		}, nil, nil},
		{"eject", true, func(c *Client) error { return c.Eject(ctx, room, "s1") }, nil, nil},
		{"ban", true, func(c *Client) error { return c.Ban(ctx, room, p.UserID(alias, 1)) }, nil, nil},
		{"banalias", true, func(c *Client) error { _, e := c.BanAlias(ctx, room, alias); return e }, nil, nil},
		// create: 400/409 and unknown outcomes read back (answered the same way here), and a failed readback is unknown
		{"ensure", true, func(c *Client) error { _, e := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); return e },
			map[string]p.Kind{"400": p.KindUnknownOutcome, "409": p.KindUnknownOutcome}, nil},
		// the pre-read is a read: failures are returned as read failures, nothing was written
		{"expiry", true, func(c *Client) error { _, e := c.SetRoomExpiry(ctx, room, roomEnd); return e },
			map[string]p.Kind{"408": p.KindUnavailable, "500": p.KindUnavailable, "503": p.KindUnavailable, "302": p.KindUnavailable,
				"transport": p.KindUnavailable, "badjson": p.KindUnavailable}, nil},
	}
	for _, op := range ops {
		for _, r := range responses {
			c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) {
				switch r.status {
				case 0:
					return nil, errors.New("reset")
				case -1:
					return resp(200, "{"), nil
				}
				return resp(r.status, "", r.hdr...), nil
			})))
			err := op.call(c)
			if op.nilOn[r.name] {
				if err != nil {
					t.Fatalf("%s/%s: %v", op.name, r.name, err)
				}
				continue
			}
			want, ok := op.special[r.name]
			switch {
			case ok:
			case unknownish[r.name] && op.mutation:
				want = p.KindUnknownOutcome
			case unknownish[r.name]:
				want = p.KindUnavailable
			default:
				want = definite[r.name]
			}
			if got := p.KindOf(err); got != want {
				t.Fatalf("%s/%s: kind %q, want %q (%v)", op.name, r.name, got, want, err)
			}
			// labelling consistency: a definite refusal is never "unknown", an unknown outcome is never "definitely not applied"
			if p.DefinitelyNotApplied(err) != (want != p.KindUnknownOutcome && want != p.KindUnavailable && want != p.KindMismatch) ||
				p.UnknownOutcome(err) != (want == p.KindUnknownOutcome) {
				t.Fatalf("%s/%s: inconsistent labels for %q", op.name, r.name, want)
			}
		}
	}
}

func TestBanAlias(t *testing.T) {
	c, f, _ := fakeClient(t)
	ctx := context.Background()
	alias := al(t, aliasA)
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.BanAlias(ctx, room, p.Alias{}); !errors.Is(err, p.ErrInvalidRequest) {
		t.Fatal(err)
	}
	// minted before the ban: tokens for several slots
	var creds []p.Credential
	for _, slot := range []int{1, 50, 99} {
		cr, err := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: alias, Slot: slot, NotBefore: t0, Expires: t0.Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		creds = append(creds, cr)
	}
	// nobody in the call: every batch is 404, nothing is recorded
	if res, err := c.BanAlias(ctx, room, alias); !errors.Is(err, p.ErrNotFound) || len(res.Unconfirmed) != p.MaxDeviceSlot {
		t.Fatal(res, err)
	}
	// another alias keeps a call in progress from now on, and is untouched
	other, _ := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: al(t, aliasB), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)})
	otherID, err := f.Join(room, other.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Join(room, creds[0].Reveal()); err != nil {
		t.Fatal(err)
	}
	res, err := c.BanAlias(ctx, room, alias)
	if err != nil || len(res.Unconfirmed) != 0 {
		t.Fatal(res, err)
	}
	for i, cr := range creds {
		if _, err := f.Join(room, cr.Reveal()); !errors.Is(err, dailyfake.ErrBanned) {
			t.Fatalf("slot token %d joined after BanAlias: %v", i, err)
		}
	}
	if list, _ := c.Presence(ctx, room); !slices.ContainsFunc(list, func(pp p.PresentParticipant) bool { return pp.SessionID == otherID }) {
		t.Fatal("another alias was ejected", list)
	}
	// partial failure: the middle batch (slots 34..66) is lost, the others confirmed
	f.Inject("POST", "/v1/rooms/", dailyfake.Fault{Status: 200, Apply: true, Body: "{}"}, dailyfake.Fault{Drop: true}, dailyfake.Fault{Status: 200, Apply: true, Body: "{}"})
	res, err = c.BanAlias(ctx, room, alias)
	if !p.UnknownOutcome(err) || len(res.Unconfirmed) != 33 || res.Unconfirmed[0] != 34 || res.Unconfirmed[32] != 66 {
		t.Fatal(res, err)
	}
	// a definite refusal in one batch and unknown in another: unknown wins; only definite: the first error
	f.Inject("POST", "/v1/rooms/", dailyfake.Fault{Status: 422}, dailyfake.Fault{Status: 503}, dailyfake.Fault{Status: 401})
	res, err = c.BanAlias(ctx, room, alias)
	if !p.UnknownOutcome(err) || len(res.Unconfirmed) != 99 {
		t.Fatal(res, err)
	}
	f.Inject("POST", "/v1/rooms/", dailyfake.Fault{Status: 422}, dailyfake.Fault{Status: 401}, dailyfake.Fault{})
	res, err = c.BanAlias(ctx, room, alias)
	if p.KindOf(err) != p.KindInvalidRequest || !p.DefinitelyNotApplied(err) || len(res.Unconfirmed) != 66 {
		t.Fatal(res, err)
	}
}

func TestBanRejectsNonRoundTrippingUserIDs(t *testing.T) {
	requests := 0
	c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { requests++; return resp(200, "{}"), nil })))
	for _, id := range []string{aliasA + "-01", aliasA + "-+1", aliasA + "--1", aliasA + "-0", aliasA + "-100", aliasA} {
		if err := c.Ban(context.Background(), room, id); !errors.Is(err, p.ErrInvalidRequest) {
			t.Fatal(id, err)
		}
	}
	if requests != 0 {
		t.Fatal("request sent")
	}
}

func TestIssuedExpiryIsReadFromTheToken(t *testing.T) {
	f := dailyfake.New(func() time.Time { return t0 })
	c := mk(t, Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "fake.daily.test", APIKey: p.NewSecret(f.APIKey()), HTTPClient: f.Client(), Now: func() time.Time { return t0 }, Retries: -1})
	ctx := context.Background()
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	treq := p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute)}
	// the provider issuing a different exp than asked is reported as issued
	other := dailyfake.FakeToken(room, aliasA+"-1", t0.Unix(), t0.Add(90*time.Second).Unix(), 99)
	f.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Body: `{"token":"` + other + `"}`})
	cred, err := c.IssueEntryToken(ctx, treq)
	if err != nil || !cred.ExpiresAt().Equal(t0.Add(90*time.Second)) {
		t.Fatal(cred.ExpiresAt(), err)
	}
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, tok := range map[string]string{
		"opaque":     "opaque-token",
		"two parts":  "a." + b64(`{"exp":1}`),
		"bad base64": "a.!!!.c",
		"not json":   "a." + b64("nope") + ".c",
		"no exp":     "a." + b64(`{"r":"x"}`) + ".c",
		"zero exp":   "a." + b64(`{"exp":0}`) + ".c",
		"string exp": "a." + b64(`{"exp":"1"}`) + ".c",
		"padded b64": "a." + base64.URLEncoding.EncodeToString([]byte(`{"exp":18}`)) + ".c",
		"negative":   "a." + b64(`{"exp":-5}`) + ".c",
	} {
		f.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Body: `{"token":"` + tok + `"}`})
		if _, err := c.IssueEntryToken(ctx, treq); p.KindOf(err) != p.KindUnknownOutcome {
			t.Error(name, err)
		}
	}
}

// PR 77 r2 JWT probe: odd tokens never panic; only an integer exp > 0 is read
// (an implausible one is then refused by the room core's token cap, never revealed).
func TestIssuedExpiryEdgeCases(t *testing.T) {
	b := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	valid := time.Unix(1800000060, 0).UTC()
	for tok, want := range map[string]time.Time{
		"":                                      {},
		"a.b":                                   {},
		"a.b.c.d":                               {},
		"h." + b(`{"exp":1e30}`) + ".s":         {},
		"h." + b(`{"exp":"1800000000"}`) + ".s": {},
		"h." + b(`{"exp":-5}`) + ".s":           {},
		"h." + b(`{"exp":1800000060.5}`) + ".s": {},
		"h." + b(`[`) + ".s":                    {},
		"h." + base64.URLEncoding.EncodeToString([]byte(`{"exp":1800000061 }`)) + ".s": {},
		"h." + b(`{"exp":9223372036854775807}`) + ".s":                                 time.Unix(9223372036854775807, 0).UTC(),
		"h." + b(`{"exp":1800000060,"exp":1}`) + ".s":                                  time.Unix(1, 0).UTC(),
		"h." + b(`{"exp":1800000060}`) + ".s":                                          valid,
	} {
		exp, ok := issuedExpiry(tok)
		if ok != !want.IsZero() || !exp.Equal(want) {
			t.Errorf("%q -> %v %v, want %v", tok, exp, ok, want)
		}
	}
}
