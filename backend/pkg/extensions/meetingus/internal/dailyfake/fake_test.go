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
	roomName = "grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD"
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

const okPerms = `{"hasPresence":true,"canSend":true,"canReceive":{"base":true},"canAdmin":false}`

func mint(t *testing.T, f *Fake, room, user string, nbf, exp int64) string {
	t.Helper()
	st, body, _ := call(t, f, "POST", "/v1/meeting-tokens",
		`{"properties":{"room_name":"`+room+`","user_id":"`+user+`","nbf":`+strconv.FormatInt(nbf, 10)+`,"exp":`+strconv.FormatInt(exp, 10)+`,"permissions":`+okPerms+`}}`)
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
	if _, err := f.Join(roomName, FakeToken(roomName, "abcdefghijklmnopqrstuvwxyz012345-1", 1800000000, 1800000060, 1)); err != nil {
		t.Fatal(err)
	}
	replay("presence")
	replay("set_room_expiry")
	replay("eject")
	replay("ban_no_call") // nobody is in the call: 404, nothing recorded
	if _, err := f.Join(roomName, mint(t, f, roomName, "abcdefghijklmnopqrstuvwxyz012345-2", 1800000000, 1800000060)); err != nil {
		t.Fatal(err)
	}
	replay("eject_not_live") // the ejected session is no longer live: 200, nothing ejected
	replay("ban")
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
		{"GET", "/v2/rooms/x", ""}, {"PATCH", "/v1/rooms", ""}, {"GET", "/v1/nothing", ""}, {"POST", "/v1/rooms/x/y", ""},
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
	call(t, f, "POST", "/v1/rooms", createBody("grpt-other0123456789012345678901234567890123", 1800003600, 12, false))
	now := t0.Unix()
	if _, err := f.Join(roomName, "nope"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatal(err)
	}
	tok := mint(t, f, roomName, "alias-a", now, now+120)
	if _, err := f.Join("grpt-other0123456789012345678901234567890123", tok); !errors.Is(err, ErrWrongRoom) {
		t.Fatal(err)
	}
	future := mint(t, f, roomName, "alias-a", now+60, now+120)
	if _, err := f.Join(roomName, future); !errors.Is(err, ErrTokenNotYetValid) {
		t.Fatal(err)
	}
	ghost := mint(t, f, "grpt-ghost0123456789012345678901234567890123", "alias-a", now, now+120)
	if _, err := f.Join("grpt-ghost0123456789012345678901234567890123", ghost); !errors.Is(err, ErrRoomNotFound) {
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
	if st, _, _ := call(t, f, "GET", "/v1/rooms/"+roomName+"/presence", ""); st != 404 {
		t.Fatal(st)
	}
}

func TestUniqueUserIDs(t *testing.T) {
	f, _ := newFake(WithDuplicateUserBehaviour(DuplicateRefused))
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
	f.Inject("GET", "/v1/rooms/", Fault{Body: "{bad"})
	if _, b, _ := call(t, f, "GET", "/v1/rooms/"+roomName, ""); b != "{bad" {
		t.Fatal(b)
	}
	// Body is honoured together with a non-applied Status too
	f.Inject("GET", "/v1/rooms/", Fault{Status: 503, Body: "RAW"})
	if st, b, _ := call(t, f, "GET", "/v1/rooms/"+roomName, ""); st != 503 || b != "RAW" {
		t.Fatal(st, b)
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

func tokenBody(room, user, extra, perms string) string {
	if perms != "" {
		perms = `,"permissions":` + perms
	}
	return `{"properties":{"room_name":"` + room + `","user_id":"` + user + `","nbf":1800000000,"exp":1800000060` + extra + perms + `}}`
}

func TestTokenRightsRefused(t *testing.T) {
	f, _ := newFake()
	for _, extra := range []string{`,"is_owner":true`, `,"enable_recording":"cloud"`, `,"enable_recording":true`, `,"enable_recording_ui":true`,
		`,"start_cloud_recording":true`, `,"auto_start_transcription":true`} {
		if st, b, _ := call(t, f, "POST", "/v1/meeting-tokens", tokenBody(roomName, "alias-1", extra, okPerms)); st != 400 {
			t.Fatal(extra, st, b)
		}
	}
	for _, perms := range []string{
		`{"hasPresence":true,"canSend":true,"canReceive":{"base":true},"canAdmin":true}`,
		`{"hasPresence":true,"canSend":true,"canReceive":{"base":true},"canAdmin":["transcription"]}`,
		`{"hasPresence":false,"canSend":true,"canReceive":{"base":true}}`, // hidden participant
		`{"canSend":true,"canReceive":{"base":true}}`,
		`{"hasPresence":true,"canSend":false,"canReceive":{"base":true}}`,
		`{"hasPresence":true,"canReceive":{"base":true}}`,
		`{"hasPresence":true,"canSend":true,"canReceive":{"base":false}}`,
		`{"hasPresence":true,"canSend":true}`,
		``, // absent
	} {
		if st, b, _ := call(t, f, "POST", "/v1/meeting-tokens", tokenBody(roomName, "alias-1", "", perms)); st != 400 {
			t.Fatal(perms, st, b)
		}
	}
	off := `,"is_owner":false,"enable_recording":false,"enable_recording_ui":"","start_cloud_recording":null,"auto_start_transcription":false`
	if st, b, _ := call(t, f, "POST", "/v1/meeting-tokens", tokenBody(roomName, "alias-1", off, okPerms)); st != 200 {
		t.Fatal(st, b)
	}
}

func TestRoomPermissionsRefusedAtCreate(t *testing.T) {
	f, _ := newFake()
	for _, perms := range []string{`{"hasPresence":false,"canSend":true}`, `{"hasPresence":true,"canSend":false}`, `{"canSend":true}`,
		`{"hasPresence":true,"canSend":true,"canAdmin":true}`, `"nope"`} {
		b := `{"name":"` + roomName + `","privacy":"private","properties":{"exp":1800003600,"permissions":` + perms + `}}`
		if st, body, _ := call(t, f, "POST", "/v1/rooms", b); st != 400 {
			t.Fatal(perms, st, body)
		}
	}
}

func TestRecordingStateMachineIsExplicit(t *testing.T) {
	f, _ := newFake()
	if _, err := f.RecordingStateOf(roomName); !errors.Is(err, ErrRoomNotFound) {
		t.Fatal(err)
	}
	if err := f.TransitionRecording(roomName, RecordingStarting); !errors.Is(err, ErrRoomNotFound) {
		t.Fatal(err)
	}
	call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 5, true))
	if st, _ := f.RecordingStateOf(roomName); st != RecordingOff {
		t.Fatal(st)
	}
	for _, to := range []RecordingState{RecordingRecording, RecordingStopping} {
		if err := f.TransitionRecording(roomName, to); !errors.Is(err, ErrBadRecordingTransition) {
			t.Fatal(to, err)
		}
	}
	for _, to := range []RecordingState{RecordingStarting, RecordingRecording} {
		if err := f.TransitionRecording(roomName, to); err != nil {
			t.Fatal(to, err)
		}
	}
	// while recording, nothing a client can read says so: room config and presence are unchanged
	_, body, _ := call(t, f, "GET", "/v1/rooms/"+roomName, "")
	if !bytes.Contains([]byte(body), []byte(`"enable_recording":""`)) || bytes.Contains([]byte(body), []byte("recording\":\"recording")) {
		t.Fatal(body)
	}
	if _, pb, _ := call(t, f, "GET", "/v1/rooms/"+roomName+"/presence", ""); pb != `{"data":[],"total_count":0}` {
		t.Fatal(pb)
	}
	if st, _ := f.RecordingStateOf(roomName); st != RecordingRecording {
		t.Fatal(st)
	}
	for _, to := range []RecordingState{RecordingStopping, RecordingUnknown, RecordingStopping, RecordingOff} {
		if err := f.TransitionRecording(roomName, to); err != nil {
			t.Fatal(to, err)
		}
	}
}

func TestExpiredRoomsRetained(t *testing.T) {
	f, clk := newFake(WithExpiredRoomsRetained())
	call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 5, true))
	now := t0.Unix()
	tok := mint(t, f, roomName, "alias-a-1", now, now+10000)
	if _, err := f.Join(roomName, tok); err != nil {
		t.Fatal(err)
	}
	clk.Add(2 * time.Hour)
	if f.RoomCount() != 0 {
		t.Fatal("expired room counted live")
	}
	if st, body, _ := call(t, f, "GET", "/v1/rooms/"+roomName, ""); st != 200 || !bytes.Contains([]byte(body), []byte(`"exp":1800003600`)) {
		t.Fatal("retained room unreadable", st, body)
	}
	if _, body, _ := call(t, f, "GET", "/v1/rooms/"+roomName+"/presence", ""); !bytes.Contains([]byte(body), []byte(`"total_count":0`)) {
		t.Fatal("sessions not ejected", body)
	}
	if _, err := f.Join(roomName, tok); !errors.Is(err, ErrRoomExpired) {
		t.Fatal(err)
	}
	if st, _, _ := call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800010000, 5, true)); st != 400 {
		t.Fatal("name still taken", st)
	}
	// an update REOPENS a retained expired room: exactly what the client must prevent
	if st, _, _ := call(t, f, "POST", "/v1/rooms/"+roomName, `{"properties":{"exp":1800020000}}`); st != 200 || f.RoomCount() != 1 {
		t.Fatal("reopen", st)
	}
}

func TestDuplicateUserBehaviours(t *testing.T) {
	f, clk := newFake() // displacement is the default, as on Daily
	call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 2, true))
	tok := mint(t, f, roomName, "alias-a-1", t0.Unix(), t0.Unix()+60)
	first, err := f.Join(roomName, tok)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.Join(roomName, tok) // displaces the first
	if err != nil || second == first {
		t.Fatal(second, err)
	}
	if err := f.Leave(first); !errors.Is(err, ErrNoSession) {
		t.Fatal("first session must be gone", err)
	}
	// presence lags the displacement: both sessions are listed for ~30 s
	_, body, _ := call(t, f, "GET", "/v1/rooms/"+roomName+"/presence", "")
	if !bytes.Contains([]byte(body), []byte(`"total_count":2`)) {
		t.Fatal(body)
	}
	clk.Add(DefaultPresenceLag)
	_, body, _ = call(t, f, "GET", "/v1/rooms/"+roomName+"/presence", "")
	if !bytes.Contains([]byte(body), []byte(`"total_count":1`)) {
		t.Fatal(body)
	}
}

// Daily, 2026-11-13: an ended connection stays in presence for ~30 s; joins
// show at once; a ban with nobody in the call records nothing; bans end
// with the call; a DELETE after the room expired still answers 200.
func TestRealDailyBehaviours(t *testing.T) {
	f, clk := newFake()
	call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 5, true))
	now := t0.Unix()
	a, _ := f.Join(roomName, mint(t, f, roomName, "alias-a-1", now, now+600))
	if f.Live(roomName) != 1 || f.Live("nope") != 0 {
		t.Fatal("live count")
	}
	listed := func() int {
		_, body, _ := call(t, f, "GET", "/v1/rooms/"+roomName+"/presence", "")
		return bytes.Count([]byte(body), []byte(`"userId"`))
	}
	if err := f.Leave(a); err != nil || listed() != 1 {
		t.Fatal("a departure leaves presence at once", err)
	}
	if st, _, _ := call(t, f, "POST", "/v1/rooms/"+roomName+"/eject", `{"user_ids":["alias-a-1"],"ban":true}`); st != 404 {
		t.Fatal("ban with no call", st)
	}
	if _, err := f.Join(roomName, mint(t, f, roomName, "alias-a-1", now, now+600)); err != nil {
		t.Fatal("a ban with no call was recorded", err)
	}
	clk.Add(DefaultPresenceLag)
	if listed() != 1 {
		t.Fatal("the departure is still listed after the lag")
	}
	// a ban in a call holds while the call lasts, and ends with it
	if st, _, _ := call(t, f, "POST", "/v1/rooms/"+roomName+"/eject", `{"user_ids":["alias-a-1"],"ban":true}`); st != 200 {
		t.Fatal(st)
	}
	b, _ := f.Join(roomName, mint(t, f, roomName, "alias-b-1", now, now+600))
	if _, err := f.Join(roomName, mint(t, f, roomName, "alias-a-1", now, now+600)); !errors.Is(err, ErrBanned) {
		t.Fatal(err)
	}
	_ = f.Leave(b)
	if _, err := f.Join(roomName, mint(t, f, roomName, "alias-a-1", now, now+600)); err != nil {
		t.Fatal("a ban outlived its call", err)
	}
	// an expired room: GET 404, DELETE 200 once
	clk.Add(time.Unix(1800003600, 0).Sub(clk.Now()))
	if st, _, _ := call(t, f, "GET", "/v1/rooms/"+roomName, ""); st != 404 {
		t.Fatal(st)
	}
	if st, _, _ := call(t, f, "DELETE", "/v1/rooms/"+roomName, ""); st != 200 {
		t.Fatal(st)
	}
	if st, _, _ := call(t, f, "DELETE", "/v1/rooms/"+roomName, ""); st != 404 {
		t.Fatal(st)
	}
	// WithPresenceLag(0) drops departures at once
	g, _ := newFake(WithPresenceLag(0))
	call(t, g, "POST", "/v1/rooms", createBody(roomName, 1800003600, 5, true))
	s, _ := g.Join(roomName, mint(t, g, roomName, "alias-a-1", now, now+600))
	_ = g.Leave(s)
	if _, body, _ := call(t, g, "GET", "/v1/rooms/"+roomName+"/presence", ""); !bytes.Contains([]byte(body), []byte(`"total_count":0`)) {
		t.Fatal(body)
	}
}

func TestEjectBanAndExpiryUpdate(t *testing.T) {
	f, clk := newFake()
	call(t, f, "POST", "/v1/rooms", createBody(roomName, 1800003600, 5, true))
	now := t0.Unix()
	tok := mint(t, f, roomName, "alias-a-1", now, now+60)
	other := mint(t, f, roomName, "alias-b-1", now, now+60)
	s1, _ := f.Join(roomName, tok)
	s2, _ := f.Join(roomName, other)
	// eject ends the session only; a rejoin is possible
	if st, body, _ := call(t, f, "POST", "/v1/rooms/"+roomName+"/eject", `{"ids":["`+s1+`"]}`); st != 200 || !bytes.Contains([]byte(body), []byte(s1)) {
		t.Fatal(st, body)
	}
	if _, err := f.Join(roomName, tok); err != nil {
		t.Fatal("rejoin after plain eject", err)
	}
	// ban ends sessions of that user and refuses any rejoin, even with a fresh token
	if st, _, _ := call(t, f, "POST", "/v1/rooms/"+roomName+"/eject", `{"user_ids":["alias-a-1"],"ban":true}`); st != 200 {
		t.Fatal(st)
	}
	fresh := mint(t, f, roomName, "alias-a-1", now, now+60)
	if _, err := f.Join(roomName, fresh); !errors.Is(err, ErrBanned) {
		t.Fatal(err)
	}
	if err := f.Leave(s2); err != nil { // the other user was untouched
		t.Fatal(err)
	}
	// invalid / missing
	for _, c := range [][2]string{{"/v1/rooms/" + roomName + "/eject", "{"}, {"/v1/rooms/" + roomName + "/eject", "{}"}} {
		if st, _, _ := call(t, f, "POST", c[0], c[1]); st != 400 {
			t.Fatal(c, st)
		}
	}
	if st, _, _ := call(t, f, "POST", "/v1/rooms/nope/eject", `{"ids":["x"]}`); st != 404 {
		t.Fatal(st)
	}
	// expiry update moves the eject time
	if st, _, _ := call(t, f, "POST", "/v1/rooms/"+roomName, `{"properties":{"exp":1800007200}}`); st != 200 {
		t.Fatal(st)
	}
	clk.Add(90 * time.Minute)
	if f.RoomCount() != 1 {
		t.Fatal("room ejected at the old expiry")
	}
	clk.Add(time.Hour)
	if f.RoomCount() != 0 {
		t.Fatal("room not ejected at the new expiry")
	}
	for _, c := range [][2]string{{"/v1/rooms/nope", `{"properties":{"exp":1800007200}}`}} {
		if st, _, _ := call(t, f, "POST", c[0], c[1]); st != 404 {
			t.Fatal(c, st)
		}
	}
	g, _ := newFake()
	call(t, g, "POST", "/v1/rooms", createBody(roomName, 1800003600, 5, true))
	for _, b := range []string{"{", `{"properties":{"exp":5}}`} {
		if st, _, _ := call(t, g, "POST", "/v1/rooms/"+roomName, b); st != 400 {
			t.Fatal(b, st)
		}
	}
}

// A view-only token withholds send and starts with camera and microphone
// off; a sending token starts with both on. Any other mix is refused.
func TestViewOnlyTokenRules(t *testing.T) {
	const view = `{"hasPresence":true,"canSend":false,"canReceive":{"base":true},"canAdmin":false}`
	for _, tc := range []struct {
		extra, perms string
		status       int
	}{
		{`,"start_audio_off":true,"start_video_off":true`, view, 200},
		{``, okPerms, 200},
		{`,"start_audio_off":false,"start_video_off":false`, okPerms, 200},
		{``, view, 400},                           // send-less without media off
		{`,"start_audio_off":true`, view, 400},    // only the microphone off
		{`,"start_video_off":true`, view, 400},    // only the camera off
		{`,"start_audio_off":true`, okPerms, 400}, // a sender muted at join
		{`,"start_video_off":true`, okPerms, 400}, // a sender with the camera off at join
		{`,"start_audio_off":true,"start_video_off":true`, okPerms, 400},
	} {
		f, _ := newFake()
		if st, b, _ := call(t, f, "POST", "/v1/meeting-tokens", tokenBody(roomName, "alias-1", tc.extra, tc.perms)); st != tc.status {
			t.Fatal(tc.extra, tc.perms, st, b)
		}
	}
}

// The view-only fixture is served, and its token joins the room.
func TestViewerFixtureServedByFake(t *testing.T) {
	f, _ := newFake()
	for _, name := range []string{"create_room", "meeting_token_viewer"} {
		fx := loadFixture(t, name)
		st, got, _ := call(t, f, fx.Request.Method, fx.Request.Path, string(fx.Request.Body))
		if st != fx.Response.Status {
			t.Fatalf("%s: status %d (%s)", name, st, got)
		}
		sameJSON(t, []byte(got), fx.Response.Body)
	}
	if _, err := f.Join(roomName, FakeToken(roomName, "abcdefghijklmnopqrstuvwxyz012345-1", 1800000000, 1800000060, 1)); err != nil {
		t.Fatal(err)
	}
}
