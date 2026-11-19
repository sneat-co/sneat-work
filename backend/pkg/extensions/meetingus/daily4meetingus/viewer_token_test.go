package daily4meetingus

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// participantTokenBody is the exact token body a participant (not view-only)
// request sent before view-only tokens existed: it must stay byte-for-byte.
const participantTokenBody = `{"properties":{"room_name":"` + room + `","user_id":"` + aliasA + `-1",` +
	`"nbf":1800000000,"exp":1800000060,"is_owner":false,"enable_recording":false,"enable_recording_ui":false,` +
	`"start_cloud_recording":false,"auto_start_transcription":false,` +
	`"permissions":{"hasPresence":true,"canSend":true,"canReceive":{"base":true},"canAdmin":false}}}`

// viewerTokenBody is the view-only token body: present and receiving, never
// sending, camera and microphone off.
const viewerTokenBody = `{"properties":{"room_name":"` + room + `","user_id":"` + aliasA + `-1",` +
	`"nbf":1800000000,"exp":1800000060,"is_owner":false,"enable_recording":false,"enable_recording_ui":false,` +
	`"start_cloud_recording":false,"auto_start_transcription":false,"start_audio_off":true,"start_video_off":true,` +
	`"permissions":{"hasPresence":true,"canSend":false,"canReceive":{"base":true},"canAdmin":false}}}`

func TestEntryTokenBody(t *testing.T) {
	for _, tc := range []struct {
		name     string
		viewOnly bool
		want     string
	}{
		{"participant unchanged", false, participantTokenBody},
		{"viewer", true, viewerTokenBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []byte
			c := mk(t, cfg(rt(func(r *http.Request) (*http.Response, error) {
				sent, _ = io.ReadAll(r.Body)
				return resp(200, `{"token":"`+dailyfake.FakeToken(room, aliasA+"-1", t0.Unix(), t0.Unix()+60, 1)+`"}`), nil
			})))
			req := p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute), ViewOnly: tc.viewOnly}
			if _, err := c.IssueEntryToken(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if got := string(bytes.TrimSpace(sent)); got != tc.want {
				t.Fatalf("body\n got %s\nwant %s", got, tc.want)
			}
			var body struct {
				Properties struct {
					AudioOff    *bool `json:"start_audio_off"`
					VideoOff    *bool `json:"start_video_off"`
					Permissions struct {
						Send    bool            `json:"canSend"`
						Receive map[string]bool `json:"canReceive"`
					} `json:"permissions"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(sent, &body); err != nil {
				t.Fatal(err)
			}
			pr := body.Properties
			if pr.Permissions.Send == tc.viewOnly || !pr.Permissions.Receive["base"] {
				t.Fatalf("permissions %+v", pr.Permissions)
			}
			if tc.viewOnly != (pr.AudioOff != nil && *pr.AudioOff && pr.VideoOff != nil && *pr.VideoOff) {
				t.Fatalf("audio/video off %v %v", pr.AudioOff, pr.VideoOff)
			}
		})
	}
}

// The fake accepts a view-only token and a participant token, and refuses a
// send-less token that does not start with camera and microphone off, or a
// sending token that does (either would be a client regression).
func TestFakeViewOnlyTokenRules(t *testing.T) {
	for _, tc := range []struct {
		name    string
		edit    func([]byte) []byte
		viewers bool
		ok      bool
	}{
		{"participant", nil, false, true},
		{"viewer", nil, true, true},
		{"viewer that sends", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"canSend":false`), []byte(`"canSend":true`), 1)
		}, true, false},
		{"participant without send", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"canSend":true`), []byte(`"canSend":false`), 1)
		}, false, false},
		{"viewer with video on", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"start_video_off":true`), []byte(`"start_video_off":false`), 1)
		}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := dailyfake.New(func() time.Time { return t0 })
			h := rt(func(r *http.Request) (*http.Response, error) {
				if tc.edit != nil {
					b, _ := io.ReadAll(r.Body)
					b = tc.edit(b)
					r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
					r.Header.Set("Content-Length", strconv.Itoa(len(b)))
				}
				return f.RoundTrip(r)
			})
			c := mk(t, Config{Mode: p.ModeTest, BaseURL: baseURL, RoomHost: "fake.daily.test", APIKey: p.NewSecret(f.APIKey()),
				HTTPClient: &http.Client{Transport: h}, Now: func() time.Time { return t0 }, Retries: -1})
			_, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, ViewOnly: tc.viewers})
			if tc.ok && err != nil {
				t.Fatal(err)
			}
			if !tc.ok {
				wantKind(t, err, p.KindInvalidRequest)
			}
		})
	}
}

// The view-only token request matches its (provisional) fixture.
func TestContractViewerToken(t *testing.T) {
	fx := loadFixture(t, "meeting_token_viewer")
	c := mk(t, cfg(serving(t, fx)))
	cred, err := c.IssueEntryToken(context.Background(), p.TokenRequest{Room: room, Alias: al(t, aliasA), Slot: 1, NotBefore: t0, Expires: t0.Add(time.Minute), ViewOnly: true})
	if err != nil || cred.Reveal() == "" || !cred.ExpiresAt().Equal(t0.Add(time.Minute)) {
		t.Fatal(cred, err)
	}
}
