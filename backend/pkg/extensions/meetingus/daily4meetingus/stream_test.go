package daily4meetingus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Stream secrets used by every test here. None of them may ever appear in a
// log line, an error, or any request other than the start request body.
const (
	rtmpHost   = "ingest.example.test"
	rtmpSecret = "url-path-secret-4b1"
	rtmpURL    = "rtmps://" + rtmpHost + ":443/live/" + rtmpSecret
	rtmpKey    = "sk-PRIVATE-9Zx-31"
	rtmpKey2   = "sk-PRIVATE-other-77"
	mark       = "🎙️ AskStage.tv  @chan"
	// instanceID is UUIDv5(URL namespace, "meetingus-live-stream:"+room),
	// computed independently (Python uuid.uuid5).
	instanceID = "d20fd424-648c-5294-a86e-b29767cb5185"
)

func secretsIn(s string) []string {
	var found []string
	for _, x := range []string{rtmpKey, rtmpKey2, rtmpSecret, rtmpHost} {
		if strings.Contains(s, x) {
			found = append(found, x)
		}
	}
	return found
}

func noSecrets(t *testing.T, label, s string) {
	t.Helper()
	if f := secretsIn(s); len(f) > 0 {
		t.Fatalf("%s leaked %v: %s", label, f, s)
	}
}

type streamReq struct{ method, path, body, header string }

// streamServer is an in-process fake of Daily's live-streaming endpoints. It
// records every request and answers per action with a scripted status.
type streamServer struct {
	mu      sync.Mutex
	reqs    []streamReq
	status  map[string]int    // action ("start", "update", "stop") -> status; 0 = 200
	errBody map[string]string // action -> the error body sent with its status; "" = echo the request
	drop    bool              // fail at the transport
}

func (s *streamServer) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	s.reqs = append(s.reqs, streamReq{r.Method, r.URL.Path, string(body), fmt.Sprint(r.Header)})
	if s.drop {
		return nil, errors.New("dial " + r.URL.String() + " body " + string(body)) // a leaky transport error
	}
	action := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
	if st := s.status[action]; st != 0 {
		if b := s.errBody[action]; b != "" {
			return resp(st, b), nil
		}
		// a hostile provider echoing the body back in its error
		return resp(st, `{"error":"invalid-request-error","info":`+strconv.Quote(string(body))+`}`), nil
	}
	if r.Header.Get("Authorization") != "Bearer "+apiKey {
		return resp(401, `{}`), nil
	}
	return resp(200, `{"status":"sent"}`), nil // the live answer of 2026-11-19
}

func streamClient(t *testing.T, s *streamServer, log *bytes.Buffer) *Client {
	t.Helper()
	c := cfg(s)
	if log != nil {
		c.Logger = slog.New(slog.NewJSONHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return mk(t, c)
}

func startReq(dests ...p.StreamDestination) p.StreamStart {
	if len(dests) == 0 {
		dests = []p.StreamDestination{p.NewStreamDestination(rtmpURL, rtmpKey)}
	}
	return p.StreamStart{Room: room, Destinations: dests, Layout: p.StreamLayout{OnAir: []string{"sess-a", "sess-b"}, Overlay: mark}}
}

func TestStartStreamBody(t *testing.T) {
	s := &streamServer{}
	c := streamClient(t, s, nil)
	err := c.StartStream(context.Background(), startReq(p.NewStreamDestination(rtmpURL, rtmpKey), p.NewStreamDestination("rtmp://b.example.test/app/", rtmpKey2)))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.reqs) != 1 || s.reqs[0].method != http.MethodPost || s.reqs[0].path != "/v1/rooms/"+room+"/live-streaming/start" {
		t.Fatalf("%+v", s.reqs)
	}
	want := `{"instanceId":"` + instanceID + `","layout":{"composition_id":"daily:baseline","composition_params":{"showTextOverlay":true,"text.align_vertical":"bottom","text.content":"` + mark + `"},` +
		`"participants":{"audio":["sess-a","sess-b"],"video":["sess-a","sess-b"]},"preset":"custom"},` +
		`"rtmpUrl":["` + rtmpURL + "/" + rtmpKey + `","rtmp://b.example.test/app/` + rtmpKey2 + `"],"maxDuration":10800}`
	if g := normalise(t, []byte(s.reqs[0].body)); g != normalise(t, []byte(want)) {
		t.Fatalf("body\n got: %s\nwant: %s", g, want)
	}
	// Daily reads `endpoints` as names of room streaming_endpoints entries
	// (400 for a URL, rehearsal 2026-11-19): it must never be sent.
	if strings.Contains(s.reqs[0].body, `"endpoints"`) {
		t.Fatal(s.reqs[0].body)
	}
}

// One destination goes as a plain `rtmpUrl` string, the form the 2026-11-19
// live capture started; Daily's {"status":"sent"} answer is success.
func TestStartStreamSingleDestinationIsAString(t *testing.T) {
	s := &streamServer{}
	if err := streamClient(t, s, nil).StartStream(context.Background(), startReq()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.reqs[0].body, `"rtmpUrl":"`+rtmpURL+"/"+rtmpKey+`"`) || strings.Contains(s.reqs[0].body, `"endpoints"`) {
		t.Fatal(s.reqs[0].body)
	}
}

// Daily has answered both {"status":"sent"} (live) and {"sent":"true"} (docs).
func TestStreamAcceptsEitherSentShape(t *testing.T) {
	for _, body := range []string{`{"status":"sent"}`, `{"sent":"true"}`} {
		c := mk(t, cfg(rt(func(*http.Request) (*http.Response, error) { return resp(200, body), nil })))
		if err := c.StartStream(context.Background(), startReq()); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if err := c.StopStream(context.Background(), room); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
	}
}

// A lost or refused stop must not leave a stream billing for the provider's
// default 15000 s: every start carries the port's cap, in seconds.
func TestStartStreamSendsMaxDuration(t *testing.T) {
	s := &streamServer{}
	r := startReq()
	r.MaxDuration = 10 * time.Minute
	if err := streamClient(t, s, nil).StartStream(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.reqs[0].body, `"maxDuration":600`) {
		t.Fatal(s.reqs[0].body)
	}
	r.MaxDuration = 5 * time.Hour
	if err := streamClient(t, s, nil).StartStream(context.Background(), r); !errors.Is(err, p.ErrInvalidRequest) || len(s.reqs) != 1 {
		t.Fatalf("over the cap: %v, %d requests", err, len(s.reqs))
	}
}

func TestStartStreamWithoutOverlay(t *testing.T) {
	s := &streamServer{}
	r := startReq()
	r.Layout.Overlay = ""
	if err := streamClient(t, s, nil).StartStream(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.reqs[0].body, `"composition_params":{"showTextOverlay":false}`) || strings.Contains(s.reqs[0].body, "text.content") {
		t.Fatal(s.reqs[0].body)
	}
}

func TestUpdateStreamBodyCarriesNoDestination(t *testing.T) {
	s := &streamServer{}
	err := streamClient(t, s, nil).UpdateStream(context.Background(), p.StreamUpdate{Room: room, Layout: p.StreamLayout{OnAir: []string{"sess-c"}, Overlay: mark}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"instanceId":"` + instanceID + `","layout":{"composition_params":{"showTextOverlay":true,"text.align_vertical":"bottom","text.content":"` + mark + `"},"participants":{"audio":["sess-c"],"video":["sess-c"]},"preset":"custom"}}`
	if s.reqs[0].path != "/v1/rooms/"+room+"/live-streaming/update" || normalise(t, []byte(s.reqs[0].body)) != normalise(t, []byte(want)) {
		t.Fatalf("%+v", s.reqs)
	}
}

func TestStopStream(t *testing.T) {
	s := &streamServer{}
	c := streamClient(t, s, nil)
	if err := c.StopStream(context.Background(), room); err != nil {
		t.Fatal(err)
	}
	if s.reqs[0].method != http.MethodPost || s.reqs[0].path != "/v1/rooms/"+room+"/live-streaming/stop" || s.reqs[0].body != `{"instanceId":"`+instanceID+`"}` {
		t.Fatalf("%+v", s.reqs)
	}
	s.status = map[string]int{"stop": 404}
	if err := c.StopStream(context.Background(), room); err != nil {
		t.Fatalf("no call / no stream is success: %v", err)
	}
	s.status = map[string]int{"stop": 500}
	wantKind(t, c.StopStream(context.Background(), room), p.KindUnknownOutcome)
}

// TestStopStreamIdempotent: a stop with no stream running is success, so a
// worker retrying stop does not loop on it (rehearsal 2026-11-19: ~15 stops,
// each 400). Only Daily's invalid-request-error saying nothing is streaming
// counts; any other 400 stays KindInvalidRequest.
func TestStopStreamIdempotent(t *testing.T) {
	ctx := context.Background()
	for _, info := range []string{
		"not streaming",
		"room is not currently streaming",
		"Room is not live streaming",
		"no active stream",
		"There is no live stream running",
		"no active live streaming session",
		"no streams to stop",
		"live streaming instance 6f1c3e2a-1111-5aaa-8bbb-0123456789ab not found",
		"instanceId " + instanceID + " is not running",
	} {
		s := &streamServer{status: map[string]int{"stop": 400}, errBody: map[string]string{"stop": `{"error":"invalid-request-error","info":` + strconv.Quote(info) + `}`}}
		if err := streamClient(t, s, nil).StopStream(ctx, room); err != nil {
			t.Errorf("%q: %v", info, err)
		}
	}
	for name, body := range map[string]string{
		"missing field":     `{"error":"invalid-request-error","info":"missing required field"}`,
		"endpoints answer":  `{"error":"invalid-request-error","info":"\"rtmp://x/stream/k\" endpoints are not found on the streaming_endpoints field on room properties"}`,
		"other error type":  `{"error":"json-parsing-error","info":"not streaming"}`,
		"no info":           `{"error":"invalid-request-error"}`,
		"not json":          `not streaming`,
		"empty":             `{}`,
		"streaming refused": `{"error":"invalid-request-error","info":"streaming is not allowed for this domain"}`,
	} {
		s := &streamServer{status: map[string]int{"stop": 400}, errBody: map[string]string{"stop": body}}
		if err := streamClient(t, s, nil).StopStream(ctx, room); p.KindOf(err) != p.KindInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the same wording on another status is not a no-stream answer
	for _, st := range []int{401, 409, 422, 429} {
		s := &streamServer{status: map[string]int{"stop": st}, errBody: map[string]string{"stop": `{"error":"invalid-request-error","info":"not streaming"}`}}
		if err := streamClient(t, s, nil).StopStream(ctx, room); err == nil {
			t.Errorf("%d: stop reported success", st)
		}
	}
	// a start refused with the same words is NOT success: only stop is idempotent
	s := &streamServer{status: map[string]int{"start": 400}, errBody: map[string]string{"start": `{"error":"invalid-request-error","info":"not streaming"}`}}
	wantKind(t, streamClient(t, s, nil).StartStream(ctx, startReq()), p.KindInvalidRequest)
}

func TestStreamValidationBeforeAnyCall(t *testing.T) {
	s := &streamServer{}
	c := streamClient(t, s, nil)
	ctx := context.Background()
	other := "grpl-abcdefghijklmnopqrstuvwxyz0123456789ABCD" // live-mode room on a test-mode client
	for _, r := range []string{legacy, other} {
		x := startReq()
		x.Room = r
		wantKind(t, c.StartStream(ctx, x), p.KindInvalidRequest)
		wantKind(t, c.UpdateStream(ctx, p.StreamUpdate{Room: r, Layout: x.Layout}), p.KindInvalidRequest)
		wantKind(t, c.StopStream(ctx, r), p.KindInvalidRequest)
	}
	bad := startReq(p.NewStreamDestination("http://"+rtmpHost+"/"+rtmpSecret, rtmpKey))
	err := c.StartStream(ctx, bad)
	wantKind(t, err, p.KindInvalidRequest)
	noSecrets(t, "validation error", err.Error())
	wantKind(t, c.UpdateStream(ctx, p.StreamUpdate{Room: room}), p.KindInvalidRequest)
	if len(s.reqs) != 0 {
		t.Fatalf("validation must precede any request: %+v", s.reqs)
	}
}

// TestStreamErrorsAreTypedAndRedacted: every provider answer maps to a typed
// error whose text carries no URL, key or provider body, even when the
// provider or the transport echoes them.
func TestStreamErrorsAreTypedAndRedacted(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		status int
		kind   p.Kind
	}{
		{403, p.KindStreamingNotAllowed},
		{401, p.KindUnauthorised},
		{404, p.KindNotFound},
		{400, p.KindInvalidRequest},
		{429, p.KindRateLimited},
		{500, p.KindUnknownOutcome},
	} {
		s := &streamServer{status: map[string]int{"start": tc.status, "update": tc.status}}
		c := streamClient(t, s, nil)
		err := c.StartStream(ctx, startReq())
		e := kindErr(t, err, tc.kind)
		noSecrets(t, "start error", err.Error())
		if e.Op != "start_stream" || e.Status != tc.status {
			t.Fatalf("%+v", e)
		}
		err = c.UpdateStream(ctx, p.StreamUpdate{Room: room, Layout: startReq().Layout})
		wantKind(t, err, tc.kind)
		if len(s.reqs) != 2 {
			t.Fatalf("mutations are never retried: %d requests", len(s.reqs))
		}
	}
	s := &streamServer{drop: true}
	err := streamClient(t, s, nil).StartStream(ctx, startReq())
	wantKind(t, err, p.KindUnknownOutcome)
	noSecrets(t, "transport error", err.Error())
	if !p.DefinitelyNotApplied(p.NewError(p.KindStreamingNotAllowed, "start_stream", 403)) {
		t.Fatal("not allowed is a definite refusal")
	}
}

// TestStreamLogsNeverCarrySecrets captures the client's logger across every
// outcome and asserts the key, the URL secret and the ingest host are absent,
// while the safe summary is present.
func TestStreamLogsNeverCarrySecrets(t *testing.T) {
	var log bytes.Buffer
	ctx := context.Background()
	s := &streamServer{}
	c := streamClient(t, s, &log)
	_ = c.StartStream(ctx, startReq())
	_ = c.UpdateStream(ctx, p.StreamUpdate{Room: room, Layout: startReq().Layout})
	_ = c.StopStream(ctx, room)
	s.status = map[string]int{"start": 403, "update": 400, "stop": 500}
	_ = c.StartStream(ctx, startReq())
	_ = c.UpdateStream(ctx, p.StreamUpdate{Room: room, Layout: startReq().Layout})
	_ = c.StopStream(ctx, room)
	s.status, s.drop = nil, true
	_ = c.StartStream(ctx, startReq())
	_ = c.StartStream(ctx, startReq(p.NewStreamDestination("ftp://"+rtmpHost+"/"+rtmpSecret, rtmpKey))) // invalid
	out := log.String()
	noSecrets(t, "log", out)
	for _, w := range []string{`"op":"start_stream"`, `"op":"update_stream"`, `"op":"stop_stream"`, `"kind":"streaming_not_allowed"`,
		`"kind":"unknown_outcome"`, `"kind":"invalid_request"`, `"destinations":1`, `"on_air":2`, `"overlay":true`, room} {
		if !strings.Contains(out, w) {
			t.Fatalf("log lacks %s: %s", w, out)
		}
	}
	if n := strings.Count(out, "\n"); n != 8 {
		t.Fatalf("one line per call, got %d: %s", n, out)
	}
}

// TestStreamSecretsTravelOnlyInTheStartBody: the destination is passed
// through to exactly one place, the start request body. No other request (an
// update, a stop, a room property write) carries it, so nothing persists it
// at the provider, and the request URL and headers never carry it.
func TestStreamSecretsTravelOnlyInTheStartBody(t *testing.T) {
	s := &streamServer{}
	c := streamClient(t, s, nil)
	ctx := context.Background()
	_ = c.StartStream(ctx, startReq())
	_ = c.UpdateStream(ctx, p.StreamUpdate{Room: room, Layout: startReq().Layout})
	_ = c.StopStream(ctx, room)
	for i, r := range s.reqs {
		noSecrets(t, "path", r.path)
		noSecrets(t, "headers", r.header)
		if i == 0 {
			if !strings.Contains(r.body, rtmpKey) || !strings.HasSuffix(r.path, "/live-streaming/start") {
				t.Fatal("the start body must pass the destination through")
			}
			continue
		}
		noSecrets(t, "request "+r.path, r.body)
		if !strings.Contains(r.path, "/live-streaming/") {
			t.Fatalf("unexpected write %s", r.path)
		}
	}
}

// TestStreamCodeHasNoStorage: the live-stream code imports no persistence
// package, so it cannot write a record carrying a destination.
func TestStreamCodeHasNoStorage(t *testing.T) {
	for _, f := range []string{"stream.go", "stream_events.go", "../provider4meetingus/stream.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			for _, banned := range []string{"dal-go/", "dalgo", "firestore", "/record", "database/sql"} {
				if strings.Contains(path, banned) || path == "os" {
					t.Fatalf("%s imports %s", f, path)
				}
			}
		}
	}
}

func TestClassifyStreamEvent(t *testing.T) {
	ev := func(typ, payload string) []byte {
		return []byte(`{"version":"1.0.0","type":"` + typ + `","id":"ev-1","event_ts":1800000000,"payload":` + payload + `}`)
	}
	for _, tc := range []struct {
		name, body string
		room       string
		kind       p.Kind
		op         string
	}{
		{"publish refused", string(ev("streaming.error", `{"room_name":"`+room+`","instance_id":"i","error_message":"rtmp-error: Failed to connect: 'publish' cmd failed: connection closed remotely","details":{"endpoints":["rtmps://`+rtmpHost+`"]}}`)), room, p.KindBadStreamKey, "stream_event.error"},
		{"auth word is not enough", string(ev("streaming.error", `{"room_name":"`+room+`","error_message":"rtmp-error: Unauthorized"}`)), room, p.KindStreamFailed, "stream_event.error"},
		{"other error", string(ev("streaming.error", `{"room_name":"`+room+`","error_message":"rtmp-error: broken pipe"}`)), room, p.KindStreamFailed, "stream_event.error"},
		{"one destination dropped", string(ev("streaming.warning", `{"room_name":"`+room+`","warning_message":"rtmp-warning: endpoint stopped","details":{"endpoints":["rtmp://`+rtmpHost+`"]}}`)), room, p.KindDestinationDropped, "stream_event.warning"},
		// Daily's documented example: a rejected update, WITH endpoints named
		{"rejected update (Daily example)", string(ev("streaming.warning", `{"room_name":"`+room+`","warning_message":"rtmp-warning: cannot remove all endpoints, use stop streaming","details":{"endpoints":["rtmp_youtube"]}}`)), room, p.KindStreamUpdateRejected, "stream_event.warning"},
		{"unsupported layout", string(ev("streaming.warning", `{"room_name":"`+room+`","warning_message":"layout not supported"}`)), room, p.KindStreamUpdateRejected, "stream_event.warning"},
		{"other warning", string(ev("streaming.warning", `{"room_name":"`+room+`","warning_message":"something"}`)), room, p.KindStreamFailed, "stream_event.warning"},
		{"bad room name", string(ev("streaming.error", `{"room_name":"a/b","error_message":"x"}`)), "", p.KindStreamFailed, "stream_event.error"},
		{"other type", string(ev("streaming.started", `{"room_name":"`+room+`"}`)), "", "", ""},
		{"not json", "{", "", "", ""},
	} {
		gotRoom, err := ClassifyStreamEvent([]byte(tc.body))
		if gotRoom != tc.room || p.KindOf(err) != tc.kind {
			t.Fatalf("%s: room %q err %v", tc.name, gotRoom, err)
		}
		if tc.kind == "" {
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			continue
		}
		e := kindErr(t, err, tc.kind)
		if e.Op != tc.op {
			t.Fatalf("%s: op %s", tc.name, e.Op)
		}
		noSecrets(t, tc.name, err.Error())
		if strings.Contains(err.Error(), "rtmp-") {
			t.Fatalf("%s: provider text in error: %s", tc.name, err)
		}
	}
}

// TestClientDoesNotPrintAPIKey: %v/%+v/%#v of a *Client or Client, and slog
// of a struct holding one, never print the Daily API key (review of #87).
func TestClientDoesNotPrintAPIKey(t *testing.T) {
	c := mk(t, cfg(&streamServer{}))
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("c", "client", struct{ c *Client }{c}, "v", struct{ c Client }{*c})
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("c", "client", c)
	outs := []string{buf.String()}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		outs = append(outs, fmt.Sprintf(verb, c), fmt.Sprintf(verb, *c))
	}
	for _, o := range outs {
		if strings.Contains(o, apiKey) {
			t.Fatalf("api key leaked: %s", o)
		}
	}
}

func TestStreamInstanceIDIsFixedPerRoom(t *testing.T) {
	if got := streamInstanceID(room); got != instanceID {
		t.Fatalf("instance id %s", got)
	}
	if streamInstanceID(ghost) == instanceID {
		t.Fatal("rooms must differ")
	}
	// a retry of a start with an unknown outcome names the SAME instance
	s := &streamServer{status: map[string]int{"start": 500}}
	c := streamClient(t, s, nil)
	wantKind(t, c.StartStream(context.Background(), startReq()), p.KindUnknownOutcome)
	s.status = nil
	_ = c.StartStream(context.Background(), startReq())
	if len(s.reqs) != 2 || !strings.Contains(s.reqs[0].body, instanceID) || !strings.Contains(s.reqs[1].body, instanceID) {
		t.Fatalf("%+v", s.reqs)
	}
}

// TestStreamRejectsProviderSelectors: Daily reads "owners" (and "*") as a
// group selector, not a session id, so it would put sessions on air that were
// never selected (Astra review of #87, item 3).
func TestStreamRejectsProviderSelectors(t *testing.T) {
	s := &streamServer{}
	c := streamClient(t, s, nil)
	for _, sel := range []string{"owners", "OWNERS", "Owners", "local"} {
		r := startReq()
		r.Layout.OnAir = []string{"sess-a", sel}
		wantKind(t, c.StartStream(context.Background(), r), p.KindInvalidRequest)
		wantKind(t, c.UpdateStream(context.Background(), p.StreamUpdate{Room: room, Layout: r.Layout}), p.KindInvalidRequest)
	}
	if len(s.reqs) != 0 {
		t.Fatalf("sent %+v", s.reqs)
	}
}

// TestStreamMutationsNeverRetriedWithRetriesOn: a client WITH read retries
// still sends each stream mutation exactly once (Claude review of #87, m2).
func TestStreamMutationsNeverRetriedWithRetriesOn(t *testing.T) {
	ctx := context.Background()
	for _, s := range []*streamServer{{status: map[string]int{"start": 500, "update": 500, "stop": 500}}, {status: map[string]int{"start": 429, "update": 429, "stop": 429}}, {drop: true}} {
		c := cfg(s)
		c.Retries = 2
		c.Sleep = func(context.Context, time.Duration) error { return nil }
		cl := mk(t, c)
		_ = cl.StartStream(ctx, startReq())
		_ = cl.UpdateStream(ctx, p.StreamUpdate{Room: room, Layout: startReq().Layout})
		_ = cl.StopStream(ctx, room)
		if len(s.reqs) != 3 {
			t.Fatalf("retried: %d requests", len(s.reqs))
		}
	}
}

// captureHandler keeps every record the logger hands to its handler.
type captureHandler struct{ recs *[]slog.Record }

func (h captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h captureHandler) Handle(_ context.Context, r slog.Record) error {
	*h.recs = append(*h.recs, r.Clone())
	return nil
}
func (h captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h captureHandler) WithGroup(string) slog.Handler      { return h }

// TestStreamLogAttrsAreScalars: only primitive values reach the handler, so
// redaction never depends on the handler resolving a LogValuer, and an invalid
// room (which may be a pasted URL) is never logged (Astra review of #87, item 1).
func TestStreamLogAttrsAreScalars(t *testing.T) {
	var recs []slog.Record
	c := cfg(&streamServer{})
	c.Logger = slog.New(captureHandler{&recs})
	cl := mk(t, c)
	ctx := context.Background()
	pasted := rtmpURL + "/" + rtmpKey
	_ = cl.StartStream(ctx, startReq())
	bad := startReq()
	bad.Room = pasted
	_ = cl.StartStream(ctx, bad)
	_ = cl.UpdateStream(ctx, p.StreamUpdate{Room: pasted, Layout: bad.Layout})
	_ = cl.StopStream(ctx, pasted)
	if len(recs) != 4 {
		t.Fatalf("%d records", len(recs))
	}
	for _, r := range recs {
		r.Attrs(func(a slog.Attr) bool {
			switch a.Value.Kind() {
			case slog.KindString, slog.KindInt64, slog.KindBool:
			default:
				t.Fatalf("attr %s is %s, not a scalar", a.Key, a.Value.Kind())
			}
			noSecrets(t, "attr "+a.Key, a.Value.String())
			if a.Key == "room" && a.Value.String() != room && a.Value.String() != "" {
				t.Fatalf("unvalidated room logged: %s", a.Value)
			}
			return true
		})
	}
}
