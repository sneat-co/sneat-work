// Package dailyfake is an in-process fake of the Daily REST endpoints used by
// daily4meetingus (rooms, meeting tokens, presence, eject/ban, expiry update). It
// lives under meetingus/internal so the compiler stops other modules importing
// it; a guard test also fails if any non-test package imports it. Everything
// is driven by an injected clock, and no network is ever used.
//
// Shapes are PROVISIONAL (see ../testdata/README.md).
package dailyfake

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Errors returned by Join, mirroring why Daily would refuse a connection.
var (
	ErrTokenInvalid     = errors.New("dailyfake: unknown token")
	ErrWrongRoom        = errors.New("dailyfake: token is for another room")
	ErrTokenNotYetValid = errors.New("dailyfake: token not yet valid")
	ErrTokenExpired     = errors.New("dailyfake: token expired")
	ErrRoomNotFound     = errors.New("dailyfake: room not found or expired")
	ErrRoomFull         = errors.New("dailyfake: room is full")
	ErrDuplicateUser    = errors.New("dailyfake: duplicate user id")
	ErrRoomExpired      = errors.New("dailyfake: room expired")
	ErrBanned           = errors.New("dailyfake: user id is banned from the room")
	ErrNoSession        = errors.New("dailyfake: unknown session")
	errResponseLost     = errors.New("dailyfake: response lost")
)

// Fault scripts one misbehaviour for the next matching request.
//
//	Status only            reject with Status; the request is NOT applied
//	Apply + Status         apply the request, then answer Status (e.g. 409 on create)
//	Drop                   apply the request, then fail at the transport (lost response)
//	Body                   replace the response body (after applying)
type Fault struct {
	Status     int
	RetryAfter int // seconds, sent as the Retry-After header
	Apply      bool
	Drop       bool
	Body       string
}

type faultRule struct {
	method, prefix string
	fault          Fault
}

type room struct {
	name      string
	privacy   string
	exp       int64
	max       int
	eject     bool
	unique    bool
	recording json.RawMessage
	transcr   json.RawMessage
	perms     json.RawMessage
	banned    map[string]bool
	sessions  []*session // live connections
	// departed: ended connections presence still lists until left+lag
	// (Daily keeps a departure listed for ~30 s, measured 2026-11-13).
	departed []*session
	recState RecordingState
}

// RecordingState is the fake's explicit room-level recording state. It is NOT
// reflected in the room config (enable_recording), presence or tokens, so a
// test can never read "not recording" from room config by accident.
type RecordingState string

const (
	RecordingOff       RecordingState = "off"
	RecordingStarting  RecordingState = "starting"
	RecordingRecording RecordingState = "recording"
	RecordingStopping  RecordingState = "stopping"
	RecordingUnknown   RecordingState = "unknown"
)

// ErrBadRecordingTransition is returned for a transition the machine forbids.
var ErrBadRecordingTransition = errors.New("dailyfake: illegal recording transition")

var recordingTransitions = map[RecordingState][]RecordingState{
	RecordingOff:       {RecordingStarting},
	RecordingStarting:  {RecordingRecording, RecordingOff, RecordingUnknown},
	RecordingRecording: {RecordingStopping, RecordingUnknown},
	RecordingStopping:  {RecordingOff, RecordingUnknown},
	RecordingUnknown:   {RecordingOff, RecordingRecording, RecordingStopping},
}

// RecordingStateOf returns a room's explicit recording state.
func (f *Fake) RecordingStateOf(roomName string) (RecordingState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purge()
	r, ok := f.rooms[roomName]
	if !ok {
		return "", ErrRoomNotFound
	}
	return r.recState, nil
}

// TransitionRecording drives the recording state machine; only explicit test
// calls (and, later, future port methods) move it.
func (f *Fake) TransitionRecording(roomName string, to RecordingState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purge()
	r, ok := f.rooms[roomName]
	if !ok {
		return ErrRoomNotFound
	}
	if !slices.Contains(recordingTransitions[r.recState], to) {
		return ErrBadRecordingTransition
	}
	r.recState = to
	return nil
}

type session struct {
	id, user, room, meeting string
	joined, left            time.Time
}

type claims struct {
	room, user string
	nbf, exp   int64
}

// Fake is the fake Daily service and an http.RoundTripper.
type Fake struct {
	mu        sync.Mutex
	now       func() time.Time
	apiKey    string
	domain    string
	dupStatus int
	dupUser   DuplicateBehaviour
	retain    bool
	rooms     map[string]*room
	tokens    map[string]claims
	faults    []faultRule
	tokSeq    int
	sesSeq    int
	hookKey   []byte
	hooks     []Webhook
	hookSeq   int
	lag       time.Duration
	expired   map[string]bool // names of rooms removed at their expiry (DELETE still answers 200)
}

// DefaultPresenceLag is how long the fake's presence keeps listing an ended
// connection, as real Daily does (28.8-33.6 s measured 2026-11-13; joins
// show at once). 34 s: just over the worst measured case, so tests run at
// the edge rather than below it.
const DefaultPresenceLag = 34 * time.Second

// WithPresenceLag sets how long presence lists an ended connection (0: drop
// it at once, unlike Daily).
func WithPresenceLag(d time.Duration) Option { return func(f *Fake) { f.lag = d } }

// Webhook is one signed webhook delivery the fake emitted (PROVISIONAL Daily
// shape and signing, see ../../daily4meetingus/testdata/README.md).
type Webhook struct {
	Body   []byte
	Header http.Header
}

// DisplayName is the user_name the fake puts in every participant event, the
// way Daily echoes a display name: the room must never store it.
const DisplayName = "Fake Display Name"

// WithWebhooks makes the fake emit a signed participant.joined event on every
// join and a participant.left event (with duration) on every leave, eject,
// displacement and room expiry, queued until TakeWebhooks. key is the raw
// signing key (the configured secret is its standard base64).
func WithWebhooks(key []byte) Option { return func(f *Fake) { f.hookKey = key } }

// TakeWebhooks returns and clears the queued webhook deliveries, oldest first.
func (f *Fake) TakeWebhooks() []Webhook {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.hooks
	f.hooks = nil
	return out
}

// SignWebhook signs body as Daily does (PROVISIONAL): X-Webhook-Timestamp is
// Unix milliseconds of at, X-Webhook-Signature is base64(HMAC-SHA256(key,
// timestamp + "." + compact body)). The body is sent as given.
func SignWebhook(key []byte, at time.Time, body []byte) Webhook {
	ts := strconv.FormatInt(at.UnixMilli(), 10)
	var compact bytes.Buffer
	if json.Compact(&compact, body) != nil {
		compact.Reset()
		compact.Write(body)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(ts + "."))
	mac.Write(compact.Bytes())
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("X-Webhook-Timestamp", ts)
	h.Set("X-Webhook-Signature", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return Webhook{Body: body, Header: h}
}

func unixSeconds(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

// emit queues a participant event of s (caller holds the lock).
func (f *Fake) emit(typ string, s *session) {
	if f.hookKey == nil {
		return
	}
	f.hookSeq++
	now := f.now()
	payload := map[string]any{"room": s.room, "user_id": s.user, "user_name": DisplayName, "session_id": s.id,
		"joined_at": unixSeconds(s.joined)}
	if typ == "participant.left" {
		payload["duration"] = unixSeconds(now) - unixSeconds(s.joined)
	}
	body, _ := json.Marshal(map[string]any{"version": "1.0.0", "type": typ, "id": "fake-evt-" + strconv.Itoa(f.hookSeq),
		"event_ts": unixSeconds(now), "payload": payload})
	f.hooks = append(f.hooks, SignWebhook(f.hookKey, now, body))
}

// Option customises a Fake.
type Option func(*Fake)

// WithAPIKey sets the accepted bearer key (default "fake-api-key").
func WithAPIKey(k string) Option { return func(f *Fake) { f.apiKey = k } }

// WithDuplicateStatus sets the status for a duplicate room name (default 400,
// which real Daily is PROVISIONALLY believed to use; 409 is the alternative).
func WithDuplicateStatus(s int) Option { return func(f *Fake) { f.dupStatus = s } }

// DuplicateBehaviour is what a second join with an already-connected provider
// user id does while enforce_unique_user_ids is on. Real Daily behaviour is
// measured on 2026-11-13 (the newer connection wins); both are modelled.
type DuplicateBehaviour int

const (
	// DuplicateDisplaces: the earlier session is ejected and the new one
	// joins (default: real Daily, 2026-11-13: "Duplicate user_id" to the
	// older tab 12 ms after the newer one joined).
	DuplicateDisplaces DuplicateBehaviour = iota
	DuplicateRefused                      // the second join is refused (not Daily's behaviour)
)

// WithDuplicateUserBehaviour sets the unique-user-id behaviour.
func WithDuplicateUserBehaviour(b DuplicateBehaviour) Option { return func(f *Fake) { f.dupUser = b } }

// WithExpiredRoomsRetained makes expired rooms persist: they stay readable and
// updatable (so an update REOPENS them), joins are refused and sessions are
// ejected. Default: an expired room disappears (404). Which one Daily does is a
// PROVISIONAL question.
func WithExpiredRoomsRetained() Option { return func(f *Fake) { f.retain = true } }

// New builds a Fake driven by now.
func New(now func() time.Time, opts ...Option) *Fake {
	f := &Fake{now: now, apiKey: "fake-api-key", domain: "fake.daily.test", dupStatus: http.StatusBadRequest,
		rooms: map[string]*room{}, tokens: map[string]claims{}, lag: DefaultPresenceLag, expired: map[string]bool{}}
	for _, o := range opts {
		o(f)
	}
	return f
}

// APIKey is the bearer key the fake accepts.
func (f *Fake) APIKey() string { return f.apiKey }

// Client returns an *http.Client wired to the fake. Use any https base URL, e.g. https://api.fake.test/v1.
func (f *Fake) Client() *http.Client { return &http.Client{Transport: f} }

// Inject queues faults for requests whose method matches (empty = any) and
// whose path has the given prefix; each fault is consumed by one request.
func (f *Fake) Inject(method, pathPrefix string, faults ...Fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range faults {
		f.faults = append(f.faults, faultRule{method, pathPrefix, x})
	}
}

// RoomCount is the number of live rooms.
func (f *Fake) RoomCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purge()
	live := 0
	for _, r := range f.rooms {
		if r.exp > f.now().Unix() {
			live++
		}
	}
	return live
}

// Live is the number of live connections in a room as the provider sees
// them (presence lists ended ones for a while longer); 0 for no room.
func (f *Fake) Live(roomName string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purge()
	if r, ok := f.rooms[roomName]; ok {
		return len(r.sessions)
	}
	return 0
}

// Join connects a participant to a room with a token and returns the session id.
func (f *Fake) Join(roomName, token string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purge()
	c, ok := f.tokens[token]
	now := f.now().Unix()
	switch {
	case !ok:
		return "", ErrTokenInvalid
	case c.room != roomName:
		return "", ErrWrongRoom
	case now < c.nbf:
		return "", ErrTokenNotYetValid
	case now >= c.exp:
		return "", ErrTokenExpired
	}
	r, ok := f.rooms[roomName]
	if !ok {
		return "", ErrRoomNotFound
	}
	if r.exp <= now {
		return "", ErrRoomExpired
	}
	if r.banned[c.user] {
		return "", ErrBanned
	}
	if r.unique {
		for i, s := range r.sessions {
			if s.user != c.user {
				continue
			}
			if f.dupUser == DuplicateRefused {
				return "", ErrDuplicateUser
			}
			f.end(r, i)
			break
		}
	}
	if len(r.sessions) >= r.max {
		return "", ErrRoomFull
	}
	f.sesSeq++
	s := &session{id: "fake-session-" + strconv.Itoa(f.sesSeq), user: c.user, room: roomName,
		meeting: "fake-meeting-1", joined: f.now()}
	r.sessions = append(r.sessions, s)
	f.emit("participant.joined", s)
	return s.id, nil
}

// Leave disconnects a session.
func (f *Fake) Leave(sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rooms {
		for i, s := range r.sessions {
			if s.id == sessionID {
				f.end(r, i)
				return nil
			}
		}
	}
	return ErrNoSession
}

// end ends live session i of r: it leaves presence only after the lag, and
// when the last live connection ends the call ends and its bans are
// forgotten (PESSIMISTIC: whether a Daily ban outlives the call session was
// not measured; the room never relies on it). Caller holds the lock.
func (f *Fake) end(r *room, i int) {
	s := r.sessions[i]
	f.emit("participant.left", s)
	s.left = f.now()
	r.sessions = append(r.sessions[:i], r.sessions[i+1:]...)
	r.departed = append(r.departed, s)
	if len(r.sessions) == 0 {
		r.banned = map[string]bool{}
	}
}

// purge ejects everyone from expired rooms and removes them, unless expired
// rooms are retained. Caller holds the lock.
func (f *Fake) purge() {
	now := f.now().Unix()
	for n, r := range f.rooms {
		if r.exp > now {
			continue
		}
		for _, s := range r.sessions {
			f.emit("participant.left", s) // ejected at the room expiry
		}
		if f.retain {
			r.sessions, r.departed = nil, nil
		} else {
			delete(f.rooms, n)
			f.expired[n] = true
		}
	}
}

func (f *Fake) nextFault(method, path string) *Fault {
	for i, r := range f.faults {
		if (r.method == "" || r.method == method) && strings.HasPrefix(path, r.prefix) {
			f.faults = append(f.faults[:i], f.faults[i+1:]...)
			return &r.fault
		}
	}
	return nil
}

func reply(status int, v any) (int, []byte) {
	b, _ := json.Marshal(v)
	return status, b
}

func apiError(status int, info string) (int, []byte) {
	return reply(status, map[string]string{"error": "fake-error", "info": info})
}

// RoundTrip implements http.RoundTripper.
func (f *Fake) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	var in []byte
	if req.Body != nil {
		in, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	f.mu.Lock()
	fault := f.nextFault(req.Method, req.URL.Path)
	var status int
	var out []byte
	header := http.Header{"Content-Type": {"application/json"}}
	if fault != nil && fault.Status != 0 && !fault.Apply {
		status, out = apiError(fault.Status, "injected")
	} else {
		status, out = f.handle(req.Method, req.URL.Path, req.Header.Get("Authorization"), in)
		if fault != nil && fault.Drop {
			f.mu.Unlock()
			return nil, errResponseLost
		}
		if fault != nil && fault.Status != 0 {
			status, out = apiError(fault.Status, "injected after apply")
		}
	}
	if fault != nil && fault.Body != "" {
		out = []byte(fault.Body)
	}
	f.mu.Unlock()
	if fault != nil && fault.RetryAfter > 0 {
		header.Set("Retry-After", strconv.Itoa(fault.RetryAfter))
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header: header, Body: io.NopCloser(bytes.NewReader(out)), Request: req,
		ContentLength: int64(len(out)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}, nil
}

// handle routes one request. Caller holds the lock.
func (f *Fake) handle(method, path, auth string, in []byte) (int, []byte) {
	if auth != "Bearer "+f.apiKey {
		return apiError(http.StatusUnauthorized, "bad api key")
	}
	f.purge()
	rest, ok := strings.CutPrefix(path, "/v1/")
	parts := strings.Split(rest, "/")
	switch {
	case !ok:
	case method == http.MethodPost && rest == "rooms":
		return f.createRoom(in)
	case method == http.MethodGet && len(parts) == 2 && parts[0] == "rooms":
		return f.getRoom(parts[1])
	case method == http.MethodPost && len(parts) == 2 && parts[0] == "rooms":
		return f.updateRoom(parts[1], in)
	case method == http.MethodDelete && len(parts) == 2 && parts[0] == "rooms":
		return f.deleteRoom(parts[1])
	case method == http.MethodGet && len(parts) == 3 && parts[0] == "rooms" && parts[2] == "presence":
		return f.presence(parts[1])
	case method == http.MethodPost && len(parts) == 3 && parts[0] == "rooms" && parts[2] == "eject":
		return f.eject(parts[1], in)
	case method == http.MethodPost && rest == "meeting-tokens":
		return f.mintToken(in)
	}
	return apiError(http.StatusNotFound, "no such route")
}

type roomConfigJSON struct {
	Exp       int64           `json:"exp"`
	Max       int             `json:"max_participants"`
	Eject     bool            `json:"eject_at_room_exp"`
	Unique    bool            `json:"enforce_unique_user_ids"`
	Recording json.RawMessage `json:"enable_recording,omitempty"`
	Transcr   json.RawMessage `json:"enable_transcription_storage,omitempty"`
	Perms     json.RawMessage `json:"permissions,omitempty"`
}

type roomJSON struct {
	Name    string         `json:"name"`
	Privacy string         `json:"privacy"`
	URL     string         `json:"url"`
	Config  roomConfigJSON `json:"config"`
}

func (f *Fake) roomJSON(r *room) roomJSON {
	cfg := roomConfigJSON{Exp: r.exp, Max: r.max, Eject: r.eject, Unique: r.unique, Recording: r.recording, Transcr: r.transcr, Perms: r.perms}
	return roomJSON{Name: r.name, Privacy: r.privacy, URL: "https://" + f.domain + "/" + r.name, Config: cfg}
}

func (f *Fake) createRoom(in []byte) (int, []byte) {
	var req struct {
		Name       string `json:"name"`
		Privacy    string `json:"privacy"`
		Properties struct {
			Exp       int64           `json:"exp"`
			Max       int             `json:"max_participants"`
			Eject     bool            `json:"eject_at_room_exp"`
			Unique    bool            `json:"enforce_unique_user_ids"`
			Recording json.RawMessage `json:"enable_recording"`
			Transcr   json.RawMessage `json:"enable_transcription_storage"`
			Perms     json.RawMessage `json:"permissions"`
		} `json:"properties"`
	}
	if json.Unmarshal(in, &req) != nil || req.Name == "" || req.Properties.Exp <= f.now().Unix() {
		return apiError(http.StatusBadRequest, "invalid room request")
	}
	var perms struct {
		Presence *bool           `json:"hasPresence"`
		Send     *bool           `json:"canSend"`
		Admin    json.RawMessage `json:"canAdmin"`
	}
	if len(req.Properties.Perms) > 0 && (json.Unmarshal(req.Properties.Perms, &perms) != nil ||
		perms.Presence == nil || !*perms.Presence || perms.Send == nil || !*perms.Send || on(perms.Admin)) {
		return apiError(http.StatusBadRequest, "room permissions must give presence and send and no admin")
	}
	if _, dup := f.rooms[req.Name]; dup {
		return apiError(f.dupStatus, "a room named "+req.Name+" already exists")
	}
	if req.Privacy == "" {
		req.Privacy = "public"
	}
	if req.Properties.Max == 0 {
		req.Properties.Max = 200
	}
	// PROVISIONAL: Daily reports an explicitly disabled recording as "".
	rec := req.Properties.Recording
	if string(rec) == "false" {
		rec = json.RawMessage(`""`)
	}
	r := &room{name: req.Name, privacy: req.Privacy, exp: req.Properties.Exp, max: req.Properties.Max,
		eject: req.Properties.Eject, unique: req.Properties.Unique, recording: rec,
		transcr: req.Properties.Transcr, perms: req.Properties.Perms, banned: map[string]bool{}, recState: RecordingOff}
	f.rooms[r.name] = r
	return reply(http.StatusOK, f.roomJSON(r))
}

func (f *Fake) getRoom(name string) (int, []byte) {
	r, ok := f.rooms[name]
	if !ok {
		return apiError(http.StatusNotFound, "room not found")
	}
	return reply(http.StatusOK, f.roomJSON(r))
}

func (f *Fake) deleteRoom(name string) (int, []byte) {
	r, ok := f.rooms[name]
	if !ok && f.expired[name] { // Daily: after expiry GET is 404 but DELETE still 200 (2026-11-13)
		delete(f.expired, name)
		return reply(http.StatusOK, map[string]any{"deleted": true, "name": name})
	}
	if !ok {
		return apiError(http.StatusNotFound, "room not found")
	}
	for _, s := range r.sessions {
		f.emit("participant.left", s) // deleting a room disconnects everyone in it ("no-room", 2026-11-13)
	}
	delete(f.rooms, name)
	return reply(http.StatusOK, map[string]any{"deleted": true, "name": name})
}

// on reports whether a JSON right/flag is switched on (anything but absent/false/""/null/[]).
func on(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", "false", `""`, "[]":
		return false
	}
	return true
}

// FakeToken is the JWT-shaped token the fake mints: "fake.{payload}.sig-{seq}"
// where payload is unpadded base64url JSON {r, u, nbf, exp, jti}, like the
// standard claims a Daily meeting token carries (PROVISIONAL, README item 24).
func FakeToken(room, user string, nbf, exp int64, seq int) string {
	payload, _ := json.Marshal(struct {
		R   string `json:"r"`
		U   string `json:"u"`
		Nbf int64  `json:"nbf"`
		Exp int64  `json:"exp"`
		Jti int    `json:"jti"`
	}{room, user, nbf, exp, seq})
	return "fake." + base64.RawURLEncoding.EncodeToString(payload) + ".sig-" + strconv.Itoa(seq)
}

func (f *Fake) mintToken(in []byte) (int, []byte) {
	var req struct {
		Properties struct {
			Room        string          `json:"room_name"`
			User        string          `json:"user_id"`
			Nbf         int64           `json:"nbf"`
			Exp         int64           `json:"exp"`
			Owner       json.RawMessage `json:"is_owner"`
			Recording   json.RawMessage `json:"enable_recording"`
			RecordingUI json.RawMessage `json:"enable_recording_ui"`
			StartCloud  json.RawMessage `json:"start_cloud_recording"`
			Transcribe  json.RawMessage `json:"auto_start_transcription"`
			AudioOff    bool            `json:"start_audio_off"`
			VideoOff    bool            `json:"start_video_off"`
			Permissions struct {
				Presence *bool           `json:"hasPresence"`
				Send     *bool           `json:"canSend"`
				Receive  map[string]bool `json:"canReceive"`
				Admin    json.RawMessage `json:"canAdmin"`
			} `json:"permissions"`
		} `json:"properties"`
	}
	pr := &req.Properties
	if json.Unmarshal(in, &req) != nil || pr.Room == "" || pr.Exp == 0 {
		return apiError(http.StatusBadRequest, "invalid token request")
	}
	for _, right := range []json.RawMessage{pr.Owner, pr.Recording, pr.RecordingUI, pr.StartCloud, pr.Transcribe, pr.Permissions.Admin} {
		if on(right) {
			return apiError(http.StatusBadRequest, "owner, recording and admin rights are refused")
		}
	}
	// Our tokens must never hide a participant from presence or deafen them.
	// A sending token starts with camera and microphone on; only a view-only
	// token withholds send, and it starts with both off.
	if pm := pr.Permissions; pm.Presence == nil || !*pm.Presence || pm.Send == nil || !pm.Receive["base"] ||
		pr.AudioOff == *pm.Send || pr.VideoOff == *pm.Send {
		return apiError(http.StatusBadRequest, "tokens must grant presence, send (none for a view-only token) and receive")
	}
	f.tokSeq++
	tok := FakeToken(pr.Room, pr.User, pr.Nbf, pr.Exp, f.tokSeq)
	f.tokens[tok] = claims{room: pr.Room, user: pr.User, nbf: pr.Nbf, exp: pr.Exp}
	return reply(http.StatusOK, map[string]string{"token": tok})
}

func (f *Fake) updateRoom(name string, in []byte) (int, []byte) {
	r, ok := f.rooms[name]
	if !ok {
		return apiError(http.StatusNotFound, "room not found")
	}
	var req struct {
		Properties struct {
			Exp int64 `json:"exp"`
		} `json:"properties"`
	}
	if json.Unmarshal(in, &req) != nil || req.Properties.Exp <= f.now().Unix() {
		return apiError(http.StatusBadRequest, "invalid room update")
	}
	r.exp = req.Properties.Exp
	return reply(http.StatusOK, f.roomJSON(r))
}

// eject handles {"ids":[session ids]} and {"user_ids":[...],"ban":bool}.
func (f *Fake) eject(name string, in []byte) (int, []byte) {
	r, ok := f.rooms[name]
	if !ok {
		return apiError(http.StatusNotFound, "room not found")
	}
	var req struct {
		IDs     []string `json:"ids"`
		UserIDs []string `json:"user_ids"`
		Ban     bool     `json:"ban"`
	}
	if json.Unmarshal(in, &req) != nil || len(req.IDs)+len(req.UserIDs) == 0 {
		return apiError(http.StatusBadRequest, "invalid eject request")
	}
	if len(r.sessions) == 0 { // Daily, 2026-11-13: nothing is recorded (a ban included)
		return reply(http.StatusNotFound, map[string]string{"error": "not-found", "info": "room " + name + " does not seem to be hosting a call currently"})
	}
	ejected := []string{}
	// Daily lists only live sessions it ejected: a stale id is 200 with nothing ejected
	ban := req.Ban && len(req.UserIDs) > 0
	for i := 0; i < len(r.sessions); {
		if s := r.sessions[i]; slices.Contains(req.IDs, s.id) || slices.Contains(req.UserIDs, s.user) {
			ejected = append(ejected, s.id)
			f.end(r, i)
			continue
		}
		i++
	}
	if ban {
		for _, u := range req.UserIDs {
			r.banned[u] = true
		}
	}
	return reply(http.StatusOK, map[string]any{"ejectedIds": ejected})
}

func (f *Fake) presence(name string) (int, []byte) {
	r, ok := f.rooms[name]
	if !ok {
		return apiError(http.StatusNotFound, "room not found")
	}
	type entry struct {
		ID      string `json:"id"`
		UserID  string `json:"userId"`
		Room    string `json:"room"`
		Join    string `json:"joinTime"`
		Meeting string `json:"mtgSessionId"`
	}
	now := f.now()
	kept := r.departed[:0]
	for _, s := range r.departed {
		if now.Before(s.left.Add(f.lag)) {
			kept = append(kept, s)
		}
	}
	r.departed = kept
	listed := append(append([]*session(nil), r.departed...), r.sessions...)
	slices.SortStableFunc(listed, func(a, b *session) int { return a.joined.Compare(b.joined) })
	data := make([]entry, 0, len(listed))
	for _, s := range listed {
		data = append(data, entry{s.id, s.user, name, s.joined.UTC().Format("2006-01-02T15:04:05.000Z"), s.meeting})
	}
	return reply(http.StatusOK, map[string]any{"total_count": len(data), "data": data})
}
