package daily4meetingus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/daily4meetingus/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

const (
	room    = "opaque-room-00000001"
	baseURL = "https://api.fake.test/v1"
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
	return Config{BaseURL: baseURL, APIKey: p.NewSecret(apiKey), HTTPClient: &http.Client{Transport: h},
		Now: func() time.Time { return t0 }, Retries: -1}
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
		if r.Method != fx.Request.Method || r.URL.Path != fx.Request.Path || r.URL.Host != "api.fake.test" {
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

func TestContractTokenAndPresence(t *testing.T) {
	fx := loadFixture(t, "meeting_token")
	c := mk(t, cfg(serving(t, fx)))
	cred, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: "alias-0001a", NotBefore: t0, Expires: t0.Add(2 * time.Minute)})
	if err != nil || cred.Reveal() != "fake-token-1" {
		t.Fatal(cred, err)
	}
	fx = loadFixture(t, "presence")
	c = mk(t, cfg(serving(t, fx)))
	list, err := c.Presence(context.Background(), room)
	if err != nil || len(list) != 1 || list[0].SessionID != "fake-session-1" || list[0].Alias != "alias-0001a" || !list[0].JoinedAt.Equal(t0) {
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
	for _, u := range []string{"http://localhost:8080/v1/", "http://127.0.0.1/v1", "http://[::1]:9/v1"} {
		c := good
		c.BaseURL = u
		if _, err := New(c); err != nil {
			t.Fatal(u, err)
		}
	}
	c := mk(t, Config{BaseURL: baseURL, APIKey: p.NewSecret("k"), HTTPClient: &http.Client{}, Now: func() time.Time { return t0 }})
	if c.timeout != defaultTimeout || c.retries != defaultRetries || c.sleep == nil {
		t.Fatal("defaults")
	}
	c = mk(t, Config{BaseURL: baseURL, APIKey: p.NewSecret("k"), HTTPClient: &http.Client{}, Now: func() time.Time { return t0 }, Timeout: time.Second, Retries: -1})
	if c.timeout != time.Second || c.retries != 0 {
		t.Fatal("custom")
	}
	// the caller's http.Client is not mutated
	hc := &http.Client{}
	mk(t, Config{BaseURL: baseURL, APIKey: p.NewSecret("k"), HTTPClient: hc, Now: func() time.Time { return t0 }})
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

func TestTransportBodyAndJSONFailures(t *testing.T) {
	huge := strings.Repeat("x", ResponseLimit+1)
	for name, r := range map[string]rt{
		"transport": func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial https://api.fake.test Bearer " + apiKey)
		},
		"readerr": func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(errBody{})}, nil
		},
		"oversize": func(*http.Request) (*http.Response, error) { return resp(200, huge), nil },
		"badjson":  func(*http.Request) (*http.Response, error) { return resp(200, "{"+apiKey), nil },
	} {
		_, err := mk(t, cfg(r)).GetRoom(context.Background(), room)
		wantKind(t, err, p.KindUnavailable)
		if strings.Contains(err.Error(), apiKey) || strings.Contains(err.Error(), "api.fake.test") {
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
	var out json.RawMessage
	if err := cl.do(context.Background(), "t", http.MethodGet, "/x", nil, &out, true); err != nil || n != 3 {
		t.Fatal(err, n)
	}
	// first wait is the 200ms backoff; second honours Retry-After (2s > 400ms)
	if len(sleeps) != 2 || sleeps[0] != baseBackoff || sleeps[1] != 2*time.Second {
		t.Fatal(sleeps)
	}
	// mutations are never retried
	n = 0
	if err := cl.do(context.Background(), "t", http.MethodPost, "/x", nil, &out, false); err == nil || n != 1 {
		t.Fatal(err, n)
	}
	// non-retryable kinds are not retried even for reads
	n = 0
	nr := cfg(rt(func(*http.Request) (*http.Response, error) { n++; return resp(401, ""), nil }))
	nr.Retries = 3
	if err := mk(t, nr).do(context.Background(), "t", http.MethodGet, "/x", nil, &out, true); err == nil || n != 1 {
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
	c := mk(t, Config{BaseURL: baseURL, APIKey: p.NewSecret(f.APIKey()), HTTPClient: f.Client(),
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
	f.Inject("POST", "/v1/rooms", dailyfake.Fault{Status: 503})
	_, err := c.EnsureRoom(ctx, room, profile)
	wantKind(t, err, p.KindUnavailable)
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
		return resp(200, `{"name":"`+room+`","privacy":"public","url":"https://x.test/`+room+`","config":{"exp":1800003600,"max_participants":12,"eject_at_room_exp":true,"enable_recording":""}}`), nil
	})))
	_, err = pub.EnsureRoom(ctx, room, profile)
	wantKind(t, err, p.KindMismatch)
}

func TestRoomReadbackParsing(t *testing.T) {
	good := func(mod string) string {
		return `{"name":"` + room + `","privacy":"private","url":"https://x.test/` + room + `","config":{"exp":1800003600,"max_participants":12,"eject_at_room_exp":true` + mod + `}}`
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
	for _, body := range []string{
		strings.Replace(good(""), room+`","privacy`, `x","privacy`, 1),
		strings.Replace(good(""), `"exp":1800003600,`, ``, 1),
		strings.Replace(good(""), `"max_participants":12,`, ``, 1),
		strings.Replace(good(""), `,"eject_at_room_exp":true`, ``, 1),
		strings.Replace(good(""), `https://x.test/`, `http://x.test/`, 1),
		strings.Replace(good(""), `https://x.test/`+room, `https://x.test/`+room+`?token=1`, 1),
		strings.Replace(good(""), `https://x.test/`+room, `https://x.test/other`, 1),
		strings.Replace(good(""), `https://x.test/`, `https://u@x.test/`, 1),
		strings.Replace(good(""), `https://x.test/`+room, `https://x.test/`+room+`#f`, 1),
		strings.Replace(good(""), `https://x.test/`, `https:///`, 1),
		strings.Replace(good(""), `https://x.test/`, `://`, 1),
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
	if err := c.CloseRoom(ctx, room); !errors.Is(err, p.ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestIssueEntryTokenRules(t *testing.T) {
	c, f, now := fakeClient(t)
	ctx := context.Background()
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	req := p.TokenRequest{Room: room, Alias: "alias-0001a", NotBefore: t0, Expires: t0.Add(2 * time.Minute)}
	cred, err := c.IssueEntryToken(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	// 3 minutes is over the port cap
	long := req
	long.Expires = t0.Add(3 * time.Minute)
	_, err = c.IssueEntryToken(ctx, long)
	wantKind(t, err, p.KindInvalidRequest)
	// already expired relative to the injected clock
	*now = t0.Add(time.Hour)
	_, err = c.IssueEntryToken(ctx, req)
	wantKind(t, err, p.KindInvalidRequest)
	*now = t0
	// the fake honours the token: join works inside the window and not outside
	if _, err := f.Join(room, cred.Reveal()); err != nil {
		t.Fatal(err)
	}
	// provider failures
	f.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Status: 503})
	_, err = c.IssueEntryToken(ctx, req)
	wantKind(t, err, p.KindUnavailable)
	for _, body := range []string{`{"token":""}`, `{"token":"a b"}`} {
		f.Inject("POST", "/v1/meeting-tokens", dailyfake.Fault{Apply: true, Body: body})
		_, err = c.IssueEntryToken(ctx, req)
		wantKind(t, err, p.KindUnavailable)
	}
}

func TestTokenRequestBody(t *testing.T) {
	var sent map[string]map[string]any
	c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &sent)
		return resp(200, `{"token":"tok-1"}`), nil
	})))
	_, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: "alias-1", NotBefore: t0, Expires: t0.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	props := sent["properties"]
	for k, want := range map[string]any{"is_owner": false, "enable_recording": false, "enable_recording_ui": false,
		"start_cloud_recording": false, "auto_start_transcription": false, "user_id": "alias-1", "room_name": room} {
		if props[k] != want {
			t.Fatalf("%s=%v", k, props[k])
		}
	}
	for _, k := range []string{"eject_at_token_exp", "eject_after_elapsed"} {
		if _, present := props[k]; present {
			t.Fatalf("%s must be omitted", k)
		}
	}
	if props["permissions"].(map[string]any)["canAdmin"] != false {
		t.Fatal("admin")
	}
}

func TestPresenceAndCap(t *testing.T) {
	c, f, _ := fakeClient(t)
	ctx := context.Background()
	_, err := c.Presence(ctx, "bad")
	wantKind(t, err, p.KindInvalidRequest)
	list, err := c.Presence(ctx, room)
	if err != nil || list == nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	cred, err := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: "alias-one", NotBefore: t0, Expires: t0.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ { // one person on 12 devices (unique ids off)
		if _, err := f.Join(room, cred.Reveal()); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := f.Join(room, cred.Reveal()); !errors.Is(err, dailyfake.ErrRoomFull) {
		t.Fatal("13th connection", err)
	}
	list, err = c.Presence(ctx, room)
	if err != nil || len(list) != 12 || list[0].Alias != "alias-one" {
		t.Fatal(len(list), err)
	}
	f.Inject("GET", "/v1/presence", dailyfake.Fault{Status: 401})
	_, err = c.Presence(ctx, room)
	wantKind(t, err, p.KindUnauthorised)
}

func TestPresenceMismatches(t *testing.T) {
	serve := func(body string) *Client {
		return mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(200, body), nil })))
	}
	for _, body := range []string{
		`{"` + room + `":"nope"}`,
		`{"` + room + `":[{"id":"s","userId":"a","room":"other","joinTime":"2027-01-15T08:00:00Z"}]}`,
		`{"` + room + `":[{"id":"","userId":"a","room":"` + room + `","joinTime":"2027-01-15T08:00:00Z"}]}`,
		`{"` + room + `":[{"id":"s","userId":"bad id","room":"` + room + `","joinTime":"2027-01-15T08:00:00Z"}]}`,
		`{"` + room + `":[{"id":"s","userId":"a","room":"` + room + `"}]}`,
	} {
		_, err := serve(body).Presence(context.Background(), room)
		wantKind(t, err, p.KindMismatch)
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

func TestNoSecretsInErrors(t *testing.T) {
	const key = "super-secret-api-key"
	f := dailyfake.New(func() time.Time { return t0 }, dailyfake.WithAPIKey(key))
	c := mk(t, Config{BaseURL: baseURL, APIKey: p.NewSecret(key), HTTPClient: f.Client(), Now: func() time.Time { return t0 }, Retries: -1})
	ctx := context.Background()
	if _, err := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); err != nil {
		t.Fatal(err)
	}
	cred, err := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: "alias-one", NotBefore: t0, Expires: t0.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	token := cred.Reveal()
	var errs []error
	for _, status := range []int{400, 401, 404, 409, 429, 503} {
		for _, call := range []func() error{
			func() error { _, e := c.EnsureRoom(ctx, room, p.GroupProfile(roomEnd)); return e },
			func() error { _, e := c.GetRoom(ctx, room); return e },
			func() error { return c.CloseRoom(ctx, "closed-room-0000000") },
			func() error {
				_, e := c.IssueEntryToken(ctx, p.TokenRequest{Room: room, Alias: "alias-one", NotBefore: t0, Expires: t0.Add(time.Minute)})
				return e
			},
			func() error { _, e := c.Presence(ctx, room); return e },
		} {
			f.Inject("", "/v1/", dailyfake.Fault{Status: status, Body: "RAW-BODY " + key + " " + token})
			errs = append(errs, call())
		}
	}
	f.Inject("", "/v1/", dailyfake.Fault{Drop: true})
	_, e := c.GetRoom(ctx, room)
	errs = append(errs, e)
	for _, err := range errs {
		if err == nil {
			continue
		}
		for _, s := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err), fmt.Sprintf("%v", fmt.Errorf("wrap: %w", err))} {
			for _, bad := range []string{key, token, "RAW-BODY", "api.fake.test", "Bearer"} {
				if strings.Contains(s, bad) {
					t.Fatalf("error leaks %q: %s", bad, s)
				}
			}
		}
	}
	// the client itself never formats the key
	for _, s := range []string{fmt.Sprintf("%v", p.NewSecret(key)), fmt.Sprintf("%+v", cred), fmt.Sprintf("%#v", cred)} {
		if strings.Contains(s, key) || strings.Contains(s, token) {
			t.Fatal(s)
		}
	}
}

func TestSourceNeverReadsWallClock(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(e.Name())
		for _, banned := range []string{"time.Now(", "time.Since(", "time.Until("} {
			if strings.Contains(string(b), banned) {
				t.Fatalf("%s uses %s; use the injected clock", e.Name(), banned)
			}
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no sources")
	}
}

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
