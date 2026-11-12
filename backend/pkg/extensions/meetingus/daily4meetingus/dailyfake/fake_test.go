package dailyfake

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"
)

const (
	roomName = "opaque-room-00000001"
	base     = "https://api.fake.test"
)

var t0 = time.Unix(1800000000, 0)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newFake(opts ...Option) (*Fake, *clock) {
	c := &clock{t: t0}
	return New(c.Now, opts...), c
}

func call(t *testing.T, f *Fake, method, path, body string) (int, string, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = bytes.NewReader([]byte(body))
	}
	req, _ := http.NewRequest(method, base+path, rd)
	req.Header.Set("Authorization", "Bearer "+f.APIKey())
	res, err := f.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func createBody(name string, exp int64, max int, unique bool) string {
	return `{"name":"` + name + `","privacy":"private","properties":{"exp":` + strconv.FormatInt(exp, 10) +
		`,"max_participants":` + strconv.Itoa(max) + `,"eject_at_room_exp":true,"enforce_unique_user_ids":` + strconv.FormatBool(unique) + `,"enable_recording":false}}`
}

func mint(t *testing.T, f *Fake, room, user string, nbf, exp int64) string {
	t.Helper()
	st, body, _ := call(t, f, "POST", "/v1/meeting-tokens",
		`{"properties":{"room_name":"`+room+`","user_id":"`+user+`","nbf":`+strconv.FormatInt(nbf, 10)+`,"exp":`+strconv.FormatInt(exp, 10)+`}}`)
	if st != 200 {
		t.Fatal(st, body)
	}
	const pre = `{"token":"`
	return body[len(pre) : len(body)-2]
}

func TestFixturesServedByFake(t *testing.T) {
	f, _ := newFake()
	replay := func(name string) {
		t.Helper()
		fx := loadFixture(t, name)
		body := ""
		if len(fx.Request.Body) > 0 && string(fx.Request.Body) != "null" {
			body = string(fx.Request.Body)
		}
		st, got, _ := call(t, f, fx.Request.Method, fx.Request.Path, body)
		if st != fx.Response.Status {
			t.Fatalf("%s: status %d want %d (%s)", name, st, fx.Response.Status, got)
		}
		sameJSON(t, []byte(got), fx.Response.Body)
	}
	replay("create_room")
	replay("get_room")
	replay("meeting_token")
	if _, err := f.Join(roomName, "fake-token-1"); err != nil {
		t.Fatal(err)
	}
	replay("presence")
	replay("create_room_duplicate")
	replay("delete_room")
}

func TestRoutingAuthAndValidation(t *testing.T) {
	f, _ := newFake(WithAPIKey("k"), WithDuplicateStatus(409))
	req, _ := http.NewRequest("GET", base+"/v1/presence", nil)
	res, _ := f.Client().Do(req)
	if res.StatusCode != 401 {
		t.Fatal(res.StatusCode)
	}
	g, _ := newFake()
	for _, c := range [][3]string{
		{"GET", "/v2/rooms/x", ""}, {"PATCH", "/v1/rooms", ""}, {"GET", "/v1/nothing", ""},
	} {
		if st, _, _ := call(t, g, c[0], c[1], c[2]); st != 404 {
			t.Fatal(c, st)
		}
	}
	for _, b := range []string{"{", `{"name":"","properties":{"exp":1800003600}}`, createBody(roomName, 5, 3, false)} {
		if st, _, _ := call(t, g, "POST", "/v1/rooms", b); st != 400 {
			t.Fatal(b, st)
		}
	}
	for _, b := range []string{"{", `{"properties":{"room_name":"","exp":1}}`, `{"properties":{"room_name":"r","exp":0}}`} {
		if st, _, _ := call(t, g, "POST", "/v1/meeting-tokens", b); st != 400 {
			t.Fatal(b, st)
		}
	}
	// defaults: public privacy, 200 max, no recording field
	st, body, _ := call(t, g, "POST", "/v1/rooms", `{"name":"plain-room-0000001","properties":{"exp":1800003600}}`)
	if st != 200 || !bytes.Contains([]byte(body), []byte(`"privacy":"public"`)) || !bytes.Contains([]byte(body), []byte(`"max_participants":200`)) {
		t.Fatal(st, body)
	}
	// 409 duplicate knob
	h, _ := newFake(WithDuplicateStatus(409))
	call(t, h, "POST", "/v1/rooms", createBody(roomName, 1800003600, 3, false))
	if st, _, _ := call(t, h, "POST", "/v1/rooms", createBody(roomName, 1800003600, 3, false)); st != 409 {
		t.Fatal(st)
	}
	for _, c := range [][2]string{{"GET", "/v1/rooms/missing"}, {"DELETE", "/v1/rooms/missing"}} {
		if st, _, _ := call(t, g, c[0], c[1], ""); st != 404 {
			t.Fatal(c, st)
		}
	}
}

func TestJoinRulesAndCap(t *testing.T) {
	f, clk := newFake()
	call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 12, false))
	call(t, f, "POST", "/v1/rooms", createBody("other-room-00000002", 1800003600, 12, false))
	now := t0.Unix()
	if _, err := f.Join(roomName, "nope"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatal(err)
	}
	tok := mint(t, f, roomName, "alias-a", now, now+120)
	if _, err := f.Join("other-room-00000002", tok); !errors.Is(err, ErrWrongRoom) {
		t.Fatal(err)
	}
	future := mint(t, f, roomName, "alias-a", now+60, now+120)
	if _, err := f.Join(roomName, future); !errors.Is(err, ErrTokenNotYetValid) {
		t.Fatal(err)
	}
	ghost := mint(t, f, "ghost-room-00000003", "alias-a", now, now+120)
	if _, err := f.Join("ghost-room-00000003", ghost); !errors.Is(err, ErrRoomNotFound) {
		t.Fatal(err)
	}
	// 12 connections from the same alias (multi-device): all allowed; the 13th refused.
	var ids []string
	for i := 0; i < 12; i++ {
		id, err := f.Join(roomName, tok)
		if err != nil {
			t.Fatal(i, err)
		}
		ids = append(ids, id)
	}
	if _, err := f.Join(roomName, tok); !errors.Is(err, ErrRoomFull) {
		t.Fatal(err)
	}
	if err := f.Leave(ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := f.Leave(ids[0]); !errors.Is(err, ErrNoSession) {
		t.Fatal(err)
	}
	if _, err := f.Join(roomName, tok); err != nil {
		t.Fatal("slot freed", err)
	}
	// expiry of the token
	clk.Add(121 * time.Second)
	if _, err := f.Join(roomName, tok); !errors.Is(err, ErrTokenExpired) {
		t.Fatal(err)
	}
	// room expiry ejects everyone and removes the room
	clk.Add(time.Hour)
	if f.RoomCount() != 0 {
		t.Fatal("rooms")
	}
	if st, _, _ := call(t, f, "GET", "/v1/rooms/"+roomName, ""); st != 404 {
		t.Fatal(st)
	}
	if _, body, _ := call(t, f, "GET", "/v1/presence", ""); body != "{}" {
		t.Fatal(body)
	}
}

func TestUniqueUserIDs(t *testing.T) {
	f, _ := newFake()
	call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 5, true))
	now := t0.Unix()
	a := mint(t, f, roomName, "alias-a", now, now+120)
	b := mint(t, f, roomName, "alias-b", now, now+120)
	if _, err := f.Join(roomName, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Join(roomName, a); !errors.Is(err, ErrDuplicateUser) {
		t.Fatal(err)
	}
	if _, err := f.Join(roomName, b); err != nil {
		t.Fatal(err)
	}
}

func TestFaults(t *testing.T) {
	f, _ := newFake()
	// rejected, not applied
	f.Inject("POST", "/v1/rooms", Fault{Status: 503}, Fault{Status: 429, RetryAfter: 7})
	if st, _, _ := call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 3, false)); st != 503 || f.RoomCount() != 0 {
		t.Fatal(st)
	}
	st, _, h := call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 3, false))
	if st != 429 || h.Get("Retry-After") != "7" {
		t.Fatal(st, h)
	}
	// applied then 409
	f.Inject("", "/v1/rooms", Fault{Status: 409, Apply: true})
	if st, _, _ := call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 3, false)); st != 409 || f.RoomCount() != 1 {
		t.Fatal(st)
	}
	// lost response, applied
	f.Inject("DELETE", "/v1/rooms/", Fault{Drop: true})
	req, _ := http.NewRequest("DELETE", base+"/v1/rooms/"+roomName, nil)
	req.Header.Set("Authorization", "Bearer "+f.APIKey())
	if _, err := f.Client().Do(req); !errors.Is(err, errResponseLost) || f.RoomCount() != 0 {
		t.Fatal(err)
	}
	// body override; non-matching method rule is skipped
	f.Inject("POST", "/v1/rooms", Fault{Body: "not json"})
	f.Inject("GET", "/v1/presence", Fault{Body: "{bad"})
	if _, b, _ := call(t, f, "GET", "/v1/presence", ""); b != "{bad" {
		t.Fatal(b)
	}
	if _, b, _ := call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 3, false)); b != "not json" {
		t.Fatal(b)
	}
	// canceled context
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ = http.NewRequestWithContext(ctx, "GET", base+"/v1/presence", nil)
	if _, err := f.Client().Do(req); err == nil {
		t.Fatal("expected cancel")
	}
}

func TestConcurrentEnsureOneRoom(t *testing.T) {
	f, _ := newFake()
	var wg sync.WaitGroup
	statuses := make([]int, 8)
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i], _, _ = call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 12, false))
		}()
	}
	wg.Wait()
	ok := 0
	for _, s := range statuses {
		if s == 200 {
			ok++
		}
	}
	if ok != 1 || f.RoomCount() != 1 {
		t.Fatal(statuses, f.RoomCount())
	}
	tok := mint(t, f, roomName, "alias-a", t0.Unix(), t0.Unix()+120)
	var granted sync.WaitGroup
	var mu sync.Mutex
	joined, full := 0, 0
	for i := 0; i < 20; i++ {
		granted.Add(1)
		go func() {
			defer granted.Done()
			_, err := f.Join(roomName, tok)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				joined++
			} else if errors.Is(err, ErrRoomFull) {
				full++
			}
		}()
	}
	granted.Wait()
	if joined != 12 || full != 8 {
		t.Fatal(joined, full)
	}
}
