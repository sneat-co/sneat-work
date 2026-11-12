// Package dailyfake is an in-process fake of the Daily REST endpoints used by
// daily4meetingus (rooms, meeting tokens, presence). It is TEST-ONLY: a guard
// test fails if any non-test package outside this one imports it. Everything
// is driven by an injected clock, and no network is ever used.
//
// Shapes are PROVISIONAL (see ../testdata/README.md).
package dailyfake

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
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
	sessions  []*session
}

type session struct {
	id, user, room, meeting string
	joined                  time.Time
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
	rooms     map[string]*room
	tokens    map[string]claims
	faults    []faultRule
	tokSeq    int
	sesSeq    int
}

// Option customises a Fake.
type Option func(*Fake)

// WithAPIKey sets the accepted bearer key (default "fake-api-key").
func WithAPIKey(k string) Option { return func(f *Fake) { f.apiKey = k } }

// WithDuplicateStatus sets the status for a duplicate room name (default 400,
// which real Daily is PROVISIONALLY believed to use; 409 is the alternative).
func WithDuplicateStatus(s int) Option { return func(f *Fake) { f.dupStatus = s } }

// New builds a Fake driven by now.
func New(now func() time.Time, opts ...Option) *Fake {
	f := &Fake{now: now, apiKey: "fake-api-key", domain: "fake.daily.test", dupStatus: http.StatusBadRequest,
		rooms: map[string]*room{}, tokens: map[string]claims{}}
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
	return len(f.rooms)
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
	for _, s := range r.sessions {
		if r.unique && s.user == c.user {
			return "", ErrDuplicateUser
		}
	}
	if len(r.sessions) >= r.max {
		return "", ErrRoomFull
	}
	f.sesSeq++
	s := &session{id: "fake-session-" + strconv.Itoa(f.sesSeq), user: c.user, room: roomName,
		meeting: "fake-meeting-1", joined: f.now()}
	r.sessions = append(r.sessions, s)
	return s.id, nil
}

// Leave disconnects a session.
func (f *Fake) Leave(sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rooms {
		for i, s := range r.sessions {
			if s.id == sessionID {
				r.sessions = append(r.sessions[:i], r.sessions[i+1:]...)
				return nil
			}
		}
	}
	return ErrNoSession
}

// purge removes expired rooms, ejecting everyone. Caller holds the lock.
func (f *Fake) purge() {
	now := f.now().Unix()
	for n, r := range f.rooms {
		if r.exp <= now {
			delete(f.rooms, n)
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
		if fault != nil && fault.Body != "" {
			out = []byte(fault.Body)
		}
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
	switch {
	case ok && method == http.MethodPost && rest == "rooms":
		return f.createRoom(in)
	case ok && method == http.MethodGet && strings.HasPrefix(rest, "rooms/"):
		return f.getRoom(strings.TrimPrefix(rest, "rooms/"))
	case ok && method == http.MethodDelete && strings.HasPrefix(rest, "rooms/"):
		return f.deleteRoom(strings.TrimPrefix(rest, "rooms/"))
	case ok && method == http.MethodPost && rest == "meeting-tokens":
		return f.mintToken(in)
	case ok && method == http.MethodGet && rest == "presence":
		return f.presence()
	}
	return apiError(http.StatusNotFound, "no such route")
}

type roomConfigJSON struct {
	Exp       int64           `json:"exp"`
	Max       int             `json:"max_participants"`
	Eject     bool            `json:"eject_at_room_exp"`
	Unique    bool            `json:"enforce_unique_user_ids"`
	Recording json.RawMessage `json:"enable_recording,omitempty"`
}

type roomJSON struct {
	Name    string         `json:"name"`
	Privacy string         `json:"privacy"`
	URL     string         `json:"url"`
	Config  roomConfigJSON `json:"config"`
}

func (f *Fake) roomJSON(r *room) roomJSON {
	cfg := roomConfigJSON{Exp: r.exp, Max: r.max, Eject: r.eject, Unique: r.unique, Recording: r.recording}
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
		} `json:"properties"`
	}
	if json.Unmarshal(in, &req) != nil || req.Name == "" || req.Properties.Exp <= f.now().Unix() {
		return apiError(http.StatusBadRequest, "invalid room request")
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
		eject: req.Properties.Eject, unique: req.Properties.Unique, recording: rec}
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
	if _, ok := f.rooms[name]; !ok {
		return apiError(http.StatusNotFound, "room not found")
	}
	delete(f.rooms, name)
	return reply(http.StatusOK, map[string]any{"deleted": true, "name": name})
}

func (f *Fake) mintToken(in []byte) (int, []byte) {
	var req struct {
		Properties struct {
			Room  string `json:"room_name"`
			User  string `json:"user_id"`
			Nbf   int64  `json:"nbf"`
			Exp   int64  `json:"exp"`
			Owner bool   `json:"is_owner"`
		} `json:"properties"`
	}
	if json.Unmarshal(in, &req) != nil || req.Properties.Room == "" || req.Properties.Exp == 0 {
		return apiError(http.StatusBadRequest, "invalid token request")
	}
	f.tokSeq++
	tok := "fake-token-" + strconv.Itoa(f.tokSeq)
	f.tokens[tok] = claims{room: req.Properties.Room, user: req.Properties.User, nbf: req.Properties.Nbf, exp: req.Properties.Exp}
	return reply(http.StatusOK, map[string]string{"token": tok})
}

func (f *Fake) presence() (int, []byte) {
	type entry struct {
		ID      string `json:"id"`
		UserID  string `json:"userId"`
		Room    string `json:"room"`
		Join    string `json:"joinTime"`
		Meeting string `json:"mtgSessionId"`
	}
	out := map[string][]entry{}
	names := make([]string, 0, len(f.rooms))
	for n := range f.rooms {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, s := range f.rooms[n].sessions {
			out[n] = append(out[n], entry{s.id, s.user, n, s.joined.UTC().Format("2006-01-02T15:04:05.000Z"), s.meeting})
		}
	}
	return reply(http.StatusOK, out)
}
