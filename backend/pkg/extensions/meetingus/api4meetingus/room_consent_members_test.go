package api4meetingus

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomconsent4meetingus"
)

type fakeMembers struct {
	view roomconsent4meetingus.MembersView
	err  error
	got  roomconsent4meetingus.MembersRequest
}

func (f *fakeMembers) Members(_ context.Context, r roomconsent4meetingus.MembersRequest) (roomconsent4meetingus.MembersView, error) {
	f.got = r
	return f.view, f.err
}

var _ ConsentMembersService = (*roomconsent4meetingus.Service)(nil)

func TestRoomConsentMembersEndpoint(t *testing.T) {
	setupMockVerify(t)
	f := &fakeMembers{view: roomconsent4meetingus.MembersView{Members: []roomconsent4meetingus.MemberStatus{{ContactID: "c-u1", Status: "agreed"}}, ETag: "abc"}}
	var h http.HandlerFunc
	RegisterConsentMembersRoute(func(method, path string, hf http.HandlerFunc) {
		if method != http.MethodPost || path != RoomConsentMembersPath {
			t.Fatal(method, path)
		}
		h = hf
	}, f)
	body := goldenBodies(t, "consent-members-wire.json", "requestBody")[0]
	rec := call(t, h, body)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"abc"` || f.got.UserID != "u1" || f.got.MeetingID != "sess1" || f.got.ETag == "" ||
		rec.Body.String() != `{"members":[{"contactId":"c-u1","status":"agreed"}],"etag":"abc"}` {
		t.Fatal(rec.Code, rec.Body.String(), f.got)
	}
	f.view = roomconsent4meetingus.MembersView{Reason: "not_found"}
	if rec = call(t, h, body); rec.Body.String() != `{"reason":"not_found"}` || rec.Header().Get("ETag") != "" {
		t.Fatal(rec.Body.String())
	}
	if rec = call(t, h, `{"spaceID":"s1","meetingID":"m1"}`); rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Code)
	}
	for err, code := range map[error]int{
		room4meetingus.ErrInvalidRequest:                          http.StatusBadRequest,
		&room4meetingus.RateLimitedError{RetryAfter: time.Second}: http.StatusTooManyRequests,
		room4meetingus.ErrServiceUnavailable:                      http.StatusServiceUnavailable,
	} {
		f.err = err
		if rec = call(t, h, body); rec.Code != code {
			t.Fatal(err, rec.Code)
		}
	}
}
