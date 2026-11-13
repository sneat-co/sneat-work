package daily4meetingus

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

var (
	hookKeyA = []byte("A123456789abcdef0123456789abcdef")
	hookKeyB = []byte("B123456789abcdef0123456789abcdef")
	hookNow  = time.UnixMilli(1800000000500).UTC()
)

func secretOf(k []byte) p.Secret { return p.NewSecret(base64.StdEncoding.EncodeToString(k)) }

// signed signs the compact form of body, as the provider does.
func signed(key []byte, at time.Time, body string) http.Header {
	ts := strconv.FormatInt(at.UnixMilli(), 10)
	var compact bytes.Buffer
	if json.Compact(&compact, []byte(body)) != nil {
		compact.WriteString(body)
	}
	h := http.Header{}
	h.Set(WebhookTimestampHeader, ts)
	h.Set(WebhookSignatureHeader, base64.StdEncoding.EncodeToString(SignWebhook(key, ts, compact.Bytes())))
	return h
}

func TestNewWebhookVerifier(t *testing.T) {
	ok := []WebhookSecret{{Account: "acct1", Secret: secretOf(hookKeyA)}}
	if v, err := NewWebhookVerifier(ok, 0); err != nil || v.tolerance != DefaultWebhookTolerance {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		s   []WebhookSecret
		tol time.Duration
	}{
		"none":         {nil, 0},
		"negative tol": {ok, -time.Second},
		"tol too big":  {ok, MaxWebhookTolerance + time.Second},
		"not base64":   {[]WebhookSecret{{Account: "a", Secret: p.NewSecret("%%%")}}, 0},
		"short":        {[]WebhookSecret{{Account: "a", Secret: secretOf([]byte("short"))}}, 0},
		"bad account":  {[]WebhookSecret{{Account: "a b", Secret: secretOf(hookKeyA)}}, 0},
		"repeated":     {[]WebhookSecret{{Account: "a", Secret: secretOf(hookKeyA)}, {Account: "b", Secret: secretOf(hookKeyA)}}, 0},
	} {
		if _, err := NewWebhookVerifier(c.s, c.tol); err == nil {
			t.Fatal(name)
		}
	}
}

func TestWebhookVerify(t *testing.T) {
	// two accounts, account 1 mid-rotation (old + new secret)
	keyOld := []byte("O123456789abcdef0123456789abcdef")
	v, err := NewWebhookVerifier([]WebhookSecret{{Account: "acct1", Secret: secretOf(keyOld)}, {Account: "acct1", Secret: secretOf(hookKeyA)},
		{Account: "acct2", Secret: secretOf(hookKeyB)}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"id":"e1","type":"participant.joined"}`
	for key, want := range map[string]string{string(keyOld): "acct1", string(hookKeyA): "acct1", string(hookKeyB): "acct2"} {
		if acct, err := v.Verify([]byte(body), signed([]byte(key), hookNow, body), hookNow); err != nil || acct != want {
			t.Fatal(acct, err)
		}
	}
	// the signature is over the compact JSON: a re-indented body still verifies
	if _, err := v.Verify([]byte("{ \"id\" : \"e1\",\n \"type\": \"participant.joined\" }"), signed(hookKeyA, hookNow, body), hookNow); err != nil {
		t.Fatal(err)
	}
	// within the tolerance on both sides
	for _, d := range []time.Duration{-time.Minute, time.Minute} {
		if _, err := v.Verify([]byte(body), signed(hookKeyA, hookNow.Add(d), body), hookNow); err != nil {
			t.Fatal(d, err)
		}
	}
	bad := map[string]http.Header{
		"wrong secret":   signed([]byte("W123456789abcdef0123456789abcdef"), hookNow, body),
		"stale":          signed(hookKeyA, hookNow.Add(-time.Minute-time.Millisecond), body),
		"future":         signed(hookKeyA, hookNow.Add(time.Minute+time.Millisecond), body),
		"no headers":     {},
		"other body":     signed(hookKeyA, hookNow, `{"id":"e2"}`),
		"ts not decimal": {WebhookTimestampHeader: {"0x10"}, WebhookSignatureHeader: signed(hookKeyA, hookNow, body)[WebhookSignatureHeader]},
		"ts leading 0":   {WebhookTimestampHeader: {"0" + strconv.FormatInt(hookNow.UnixMilli(), 10)}, WebhookSignatureHeader: {"x"}},
		"sig not base64": {WebhookTimestampHeader: signed(hookKeyA, hookNow, body)[WebhookTimestampHeader], WebhookSignatureHeader: {"%%"}},
		"sig short": {WebhookTimestampHeader: signed(hookKeyA, hookNow, body)[WebhookTimestampHeader],
			WebhookSignatureHeader: {base64.StdEncoding.EncodeToString([]byte("short"))}},
		"ts overflow": {WebhookTimestampHeader: {strconv.FormatInt(math.MaxInt64, 10)}, WebhookSignatureHeader: signed(hookKeyA, hookNow, body)[WebhookSignatureHeader]},
	}
	dup := signed(hookKeyA, hookNow, body)
	dup.Add(WebhookSignatureHeader, dup.Get(WebhookSignatureHeader))
	bad["duplicate signature header"] = dup
	dupTS := signed(hookKeyA, hookNow, body)
	dupTS.Add(WebhookTimestampHeader, dupTS.Get(WebhookTimestampHeader))
	bad["duplicate timestamp header"] = dupTS
	for name, h := range bad {
		if acct, err := v.Verify([]byte(body), h, hookNow); !errors.Is(err, p.ErrUnauthenticated) || acct != "" {
			t.Fatal(name, acct, err)
		}
	}
	// a body that is not JSON never verifies
	if _, err := v.Verify([]byte("not json"), signed(hookKeyA, hookNow, "not json"), hookNow); !errors.Is(err, p.ErrUnauthenticated) {
		t.Fatal(err)
	}
}

const joinedBody = `{"version":"1.0.0","type":"participant.joined","id":"evt-1","event_ts":1800000001.5,
 "payload":{"room":"grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD","user_id":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA-1",
 "user_name":"Real Name","session_id":"sess-1","joined_at":1800000001.25}}`

func TestParseEventKinds(t *testing.T) {
	var parser p.EventParser = WebhookParser{}
	ev := parser.ParseEvent([]byte(joinedBody))
	if ev.Kind != p.EventJoined || ev.ID != "evt-1" || ev.Type != "participant.joined" || ev.Problem != "" ||
		ev.Room != "grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD" || ev.UserID != "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA-1" ||
		ev.SessionID != "sess-1" || !ev.At.Equal(time.UnixMilli(1800000001500)) || !ev.JoinedAt.Equal(time.UnixMilli(1800000001250)) ||
		!ev.LeftAt.IsZero() {
		t.Fatalf("%+v", ev)
	}
	left := strings.Replace(strings.Replace(joinedBody, "participant.joined", "participant.left", 1), `"joined_at"`, `"duration":30.5,"joined_at"`, 1)
	if ev := parser.ParseEvent([]byte(left)); ev.Kind != p.EventLeft || !ev.DurationKnown || ev.Problem != "" ||
		!ev.LeftAt.Equal(time.UnixMilli(1800000031750)) {
		t.Fatalf("%+v", ev)
	}
	noDur := strings.Replace(joinedBody, "participant.joined", "participant.left", 1)
	if ev := parser.ParseEvent([]byte(noDur)); ev.Kind != p.EventLeft || ev.DurationKnown || !ev.LeftAt.Equal(ev.At) || ev.Problem != "" {
		t.Fatalf("%+v", ev)
	}
	room := `"room":"grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD"`
	for typ, kind := range map[string]p.EventKind{"meeting.started": p.EventMeetingStarted, "meeting.ended": p.EventMeetingEnded} {
		b := `{"version":"1.0.0","type":"` + typ + `","id":"m1","event_ts":1800000000,"payload":{` + room + `,"meeting_id":"mtg-1"}}`
		if ev := parser.ParseEvent([]byte(b)); ev.Kind != kind || ev.MeetingID != "mtg-1" || ev.Problem != "" {
			t.Fatalf("%s %+v", typ, ev)
		}
	}
	for typ, kind := range map[string]p.EventKind{"recording.started": p.EventRecordingStarted,
		"recording.ready-to-download": p.EventRecordingStopped, "recording.error": p.EventRecordingError} {
		b := `{"version":"1.0.0","type":"` + typ + `","id":"r1","event_ts":1800000000,"payload":{` + room + `,"recording_id":"rec-1"}}`
		if ev := parser.ParseEvent([]byte(b)); ev.Kind != kind || ev.RecordingID != "rec-1" || ev.Problem != "" {
			t.Fatalf("%s %+v", typ, ev)
		}
	}
	// verification envelope: exactly {"test":"test"}
	if ev := parser.ParseEvent([]byte(` {"test" : "test"} `)); ev.Kind != p.EventVerification {
		t.Fatalf("%+v", ev)
	}
	for _, b := range []string{`{"test":"test","room":"x"}`, `{"test":"other"}`} {
		if ev := parser.ParseEvent([]byte(b)); ev.Kind == p.EventVerification {
			t.Fatal(b)
		}
	}
	// unknown types are kept as unknown, with their sanitised type name
	if ev := parser.ParseEvent([]byte(`{"type":"transcript.started","payload":{` + room + `}}`)); ev.Kind != p.EventUnknown ||
		ev.Type != "transcript.started" || ev.Problem != "" || ev.Room == "" {
		t.Fatalf("%+v", ev)
	}
	if ev := parser.ParseEvent([]byte(`{"type":"Bad Type!","payload":{` + room + `}}`)); ev.Kind != p.EventUnknown || ev.Type != "" || ev.Problem != "type" {
		t.Fatalf("%+v", ev)
	}
	if ev := parser.ParseEvent([]byte(`[1,2]`)); ev.Kind != p.EventUnknown || ev.Problem != "json" {
		t.Fatalf("%+v", ev)
	}
}

func TestParseEventProblems(t *testing.T) {
	parser := WebhookParser{}
	for want, body := range map[string]string{
		"json":       strings.Replace(joinedBody, `"session_id":"sess-1"`, `"session_id":5`, 1),
		"id":         strings.Replace(joinedBody, `"id":"evt-1"`, `"id":"bad id"`, 1),
		"version":    strings.Replace(joinedBody, `"1.0.0"`, `"2.0.0"`, 1),
		"event_ts":   strings.Replace(joinedBody, `1800000001.5`, `12`, 1),
		"room":       strings.Replace(joinedBody, `grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD`, `bad room`, 1),
		"user_id":    strings.Replace(joinedBody, `AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA-1`, `a b`, 1),
		"session_id": strings.Replace(joinedBody, `"sess-1"`, `""`, 1),
		"joined_at":  strings.Replace(joinedBody, `1800000001.25`, `0`, 1),
		"duration": strings.Replace(strings.Replace(joinedBody, "participant.joined", "participant.left", 1), `"joined_at"`,
			`"duration":-1,"joined_at"`, 1),
		"meeting_id":   `{"version":"1.0.0","type":"meeting.ended","id":"m1","event_ts":1800000000,"payload":{"room":"grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD"}}`,
		"recording_id": `{"version":"1.0.0","type":"recording.error","id":"r1","event_ts":1800000000,"payload":{"room":"grpt-abcdefghijklmnopqrstuvwxyz0123456789ABCD"}}`,
	} {
		ev := WebhookParser.ParseEvent(parser, []byte(body))
		if ev.Problem != want {
			t.Fatalf("%s: %+v", want, ev)
		}
		if strings.Contains(want, "_id") && want != "meeting_id" && want != "recording_id" && (ev.UserID != "" || ev.SessionID != "") {
			t.Fatalf("%s: identity kept on a malformed event: %+v", want, ev)
		}
	}
	// a room name that is readable is kept even when the event is malformed
	if ev := parser.ParseEvent([]byte(strings.Replace(joinedBody, `"1.0.0"`, `"0"`, 1))); ev.Room == "" || ev.Problem != "version" {
		t.Fatalf("%+v", ev)
	}
}

func TestWebhookTime(t *testing.T) {
	for sec, ok := range map[float64]bool{1e9: true, 7.3e9 - 1: true, 1e9 - 1: false, 7.3e9: false, math.NaN(): false, math.Inf(1): false} {
		if _, got := webhookTime(sec); got != ok {
			t.Fatal(sec)
		}
	}
}

// The provisional fixtures parse and verify as documented.
func TestWebhookFixtures(t *testing.T) {
	files, _ := filepath.Glob("testdata/webhook_*.json")
	if len(files) < 3 {
		t.Fatal("webhook fixtures missing", files)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Provisional bool            `json:"provisional"`
			Kind        p.EventKind     `json:"kind"`
			Body        json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(b, &fx); err != nil || !fx.Provisional {
			t.Fatal(f, "not a provisional fixture", err)
		}
		if ev := (WebhookParser{}).ParseEvent(fx.Body); ev.Kind != fx.Kind || ev.Problem != "" {
			t.Fatalf("%s: %+v", f, ev)
		}
		v, _ := NewWebhookVerifier([]WebhookSecret{{Account: "acct1", Secret: secretOf(hookKeyA)}}, 0)
		if _, err := v.Verify(fx.Body, signed(hookKeyA, hookNow, string(fx.Body)), hookNow); err != nil {
			t.Fatal(f, err)
		}
	}
}
