package dailyfake

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

var hookKey = []byte("0123456789abcdef0123456789abcdef")

type hookEvent struct {
	Type    string  `json:"type"`
	ID      string  `json:"id"`
	Version string  `json:"version"`
	EventTS float64 `json:"event_ts"`
	Payload struct {
		Room      string   `json:"room"`
		UserID    string   `json:"user_id"`
		UserName  string   `json:"user_name"`
		SessionID string   `json:"session_id"`
		JoinedAt  float64  `json:"joined_at"`
		Duration  *float64 `json:"duration"`
	} `json:"payload"`
}

func decodeHooks(t *testing.T, hs []Webhook) []hookEvent {
	t.Helper()
	out := make([]hookEvent, len(hs))
	for i, h := range hs {
		mac := hmac.New(sha256.New, hookKey)
		mac.Write([]byte(h.Header.Get("X-Webhook-Timestamp") + "."))
		mac.Write(h.Body)
		if h.Header.Get("X-Webhook-Signature") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
			t.Fatalf("bad signature on %s", h.Body)
		}
		if err := json.Unmarshal(h.Body, &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestWebhooksForEveryJoinAndLeave(t *testing.T) {
	f, clk := newFake(WithWebhooks(hookKey), WithDuplicateUserBehaviour(DuplicateDisplaces))
	call(t, f, "POST", "/v1/rooms", createBody(roomName, t0.Unix()+3600, 5, true))
	now := t0.Unix()
	a := mint(t, f, roomName, "alias-a-1", now, now+60)
	b := mint(t, f, roomName, "alias-b-1", now, now+60)
	s1, _ := f.Join(roomName, a)
	clk.Add(10 * time.Second)
	_, _ = f.Join(roomName, a) // displaces s1
	s3, _ := f.Join(roomName, b)
	_ = f.Leave(s3)
	call(t, f, "POST", "/v1/rooms/"+roomName+"/eject", `{"user_ids":["alias-a-1"]}`)
	_, _ = f.Join(roomName, b)
	clk.Add(2 * time.Hour) // expiry ejects the last session
	f.RoomCount()
	ev := decodeHooks(t, f.TakeWebhooks())
	want := []string{"participant.joined", "participant.left", "participant.joined", "participant.joined", "participant.left",
		"participant.left", "participant.joined", "participant.left"}
	if len(ev) != len(want) {
		t.Fatalf("%d events: %+v", len(ev), ev)
	}
	for i, e := range ev {
		if e.Type != want[i] || e.Version != "1.0.0" || e.Payload.Room != roomName || e.Payload.UserName != DisplayName || e.ID == "" {
			t.Fatalf("%d: %+v", i, e)
		}
		if (e.Type == "participant.left") != (e.Payload.Duration != nil) {
			t.Fatalf("%d: duration %+v", i, e)
		}
	}
	if ev[1].Payload.SessionID != s1 || *ev[1].Payload.Duration != 10 || ev[0].Payload.JoinedAt != float64(now) {
		t.Fatalf("%+v %+v", ev[0], ev[1])
	}
	if len(f.TakeWebhooks()) != 0 {
		t.Fatal("not drained")
	}
	// without WithWebhooks nothing is queued
	g, _ := newFake()
	call(t, g, "POST", "/v1/rooms", createBody(roomName, t0.Unix()+3600, 5, true))
	_, _ = g.Join(roomName, mint(t, g, roomName, "alias-a-1", now, now+60))
	if len(g.TakeWebhooks()) != 0 {
		t.Fatal("unexpected webhooks")
	}
}

func TestSignWebhookCompactsAndSignsAnyBody(t *testing.T) {
	at := time.UnixMilli(1800000000123)
	w := SignWebhook(hookKey, at, []byte(`{ "test" : "test" }`))
	mac := hmac.New(sha256.New, hookKey)
	mac.Write([]byte(`1800000000123.{"test":"test"}`))
	if w.Header.Get("X-Webhook-Timestamp") != "1800000000123" || string(w.Body) != `{ "test" : "test" }` ||
		w.Header.Get("X-Webhook-Signature") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal(w)
	}
	// a body that is not JSON is signed as is
	w = SignWebhook(hookKey, at, []byte("not json"))
	mac = hmac.New(sha256.New, hookKey)
	mac.Write([]byte("1800000000123.not json"))
	if w.Header.Get("X-Webhook-Signature") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal(w)
	}
}

func TestDeletingARoomDisconnectsItsSessions(t *testing.T) {
	f, _ := newFake(WithWebhooks(hookKey))
	call(t, f, "POST", "/v1/rooms", createBody(roomName, t0.Unix()+3600, 5, true))
	now := t0.Unix()
	s, err := f.Join(roomName, mint(t, f, roomName, "alias-a-1", now, now+60))
	if err != nil {
		t.Fatal(err)
	}
	f.TakeWebhooks()
	call(t, f, "DELETE", "/v1/rooms/"+roomName, "")
	hs := decodeHooks(t, f.TakeWebhooks())
	if len(hs) != 1 || hs[0].Type != "participant.left" || hs[0].Payload.SessionID != s || f.Leave(s) == nil {
		t.Fatalf("%+v", hs)
	}
}
