package api4meetingus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

const secretToken = "eyJ.secret-room-token.sig"

type fakeRoom struct {
	enter  room4meetingus.EnterResult
	status room4meetingus.StatusResult
	state  room4meetingus.StateResult
	err    error
	gotE   room4meetingus.EnterRequest
	gotS   room4meetingus.StatusRequest
	gotT   room4meetingus.StateRequest
}

func (f *fakeRoom) Enter(_ context.Context, r room4meetingus.EnterRequest) (room4meetingus.EnterResult, error) {
	f.gotE = r
	return f.enter, f.err
}
func (f *fakeRoom) Status(_ context.Context, r room4meetingus.StatusRequest) (room4meetingus.StatusResult, error) {
	f.gotS = r
	return f.status, f.err
}
func (f *fakeRoom) State(_ context.Context, r room4meetingus.StateRequest) (room4meetingus.StateResult, error) {
	f.gotT = r
	return f.state, f.err
}

var _ RoomService = (*room4meetingus.Service)(nil)

func routes(svc RoomService) map[string]http.HandlerFunc {
	m := map[string]http.HandlerFunc{}
	RegisterRoomRoutes(func(method, path string, h http.HandlerFunc) {
		if method != http.MethodPost {
			panic(method)
		}
		m[path] = h
	}, svc)
	return m
}

func call(t *testing.T, h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(http.MethodPost, "/x", nil)
	} else {
		req = httptest.NewRequest(http.MethodPost, "/x", bytes.NewReader([]byte(body)))
	}
	h(rec, req)
	if rec.Header().Get("Cache-Control") != "no-store, max-age=0" || rec.Header().Get("Pragma") != "no-cache" {
		t.Fatalf("cacheable response: %v", rec.Header())
	}
	return rec
}

const enterBody = `{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"request-000000000001","role":"participant"}`

func TestRoomRoutes(t *testing.T) {
	if r := routes(&fakeRoom{}); len(r) != 3 || r[RoomEnterPath] == nil || r[RoomEnterStatusPath] == nil || r[RoomStatePath] == nil {
		t.Fatal(r)
	}
}

func TestRoomEnterEndpoint(t *testing.T) {
	setupMockVerify(t)
	exp := time.Unix(1800000060, 0).UTC()
	f := &fakeRoom{enter: room4meetingus.EnterResult{Outcome: room4meetingus.OutcomeAdmitted, Attempt: room4meetingus.AttemptAdmitted,
		Admission: room4meetingus.AdmissionMinted, Credential: p.NewCredential(secretToken), RoomURL: "https://fake.daily.test/grpt-x",
		CredentialExpiresAt: exp, OpensAt: exp, StartsAt: exp, ClosesAt: exp}}
	h := routes(f)[RoomEnterPath]
	rec := call(t, h, enterBody)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["token"] != secretToken || got["roomURL"] != "https://fake.daily.test/grpt-x" || got["outcome"] != "admitted" || got["tokenExpiresAt"] == nil {
		t.Fatal(got)
	}
	if f.gotE.UserID != "u1" || f.gotE.Product != "commitius" || f.gotE.SpaceID != "s1" || f.gotE.MeetingID != "m1" ||
		f.gotE.RequestID != "request-000000000001" || f.gotE.Role != c.RoleParticipant {
		t.Fatalf("%+v", f.gotE)
	}
	// the response type never prints the token
	resp := RoomEnterResponse{Token: p.NewCredential(secretToken)}
	if s := fmt.Sprintf("%v %+v %#v", resp, resp, resp); strings.Contains(s, secretToken) {
		t.Fatal(s)
	}

	// a refusal carries no token, room URL or end time even if the core set them
	f.enter = room4meetingus.EnterResult{Outcome: room4meetingus.OutcomeRefused, Attempt: room4meetingus.AttemptRefusedPolicy,
		Reason: c.ReasonOpensLater, Class: c.ClassPolicy, OpensAt: exp, Credential: p.NewCredential(secretToken), RoomURL: "x", ClosesAt: exp}
	rec = call(t, h, enterBody)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretToken) || strings.Contains(rec.Body.String(), "roomURL") ||
		strings.Contains(rec.Body.String(), "closesAt") || !strings.Contains(rec.Body.String(), `"reason":"opens_later"`) ||
		!strings.Contains(rec.Body.String(), `"opensAt"`) {
		t.Fatal(rec.Body.String())
	}

	// a retry-class refusal (the room budget is spent): 200 with the refusal,
	// retryAfter in the body and the Retry-After header, in whole seconds
	f.enter = room4meetingus.EnterResult{Outcome: room4meetingus.OutcomeRefused, Attempt: room4meetingus.AttemptRefusedRetry,
		Reason: c.ReasonRateLimited, Class: c.ClassRetry, RetryAfter: 2500 * time.Millisecond}
	if rec = call(t, h, enterBody); rec.Code != http.StatusOK || rec.Header().Get("Retry-After") != "3" ||
		!strings.Contains(rec.Body.String(), `"reason":"rate_limited","class":"retry"`) || !strings.Contains(rec.Body.String(), `"retryAfter":3`) {
		t.Fatal(rec.Code, rec.Body.String(), rec.Header())
	}
	// checking_devices, the device refusal the UI retries (review 2 Q1): the
	// exact wire shape, Retry-After at most PresenceDepartureLag
	f.enter = room4meetingus.EnterResult{Outcome: room4meetingus.OutcomeRefused, Attempt: room4meetingus.AttemptRefusedRetry,
		Reason: c.ReasonCheckingDevices, Class: c.ClassRetry, RetryAfter: room4meetingus.PresenceDepartureLag}
	if rec = call(t, h, enterBody); rec.Code != http.StatusOK || rec.Header().Get("Retry-After") != "45" ||
		rec.Body.String() != `{"outcome":"refused","attempt":"refused_retry","reason":"checking_devices","class":"retry","retryAfter":45}` {
		t.Fatal(rec.Code, rec.Body.String(), rec.Header())
	}
	// too_many_devices is policy: no retryAfter (the UI offers nothing to retry)
	f.enter = room4meetingus.EnterResult{Outcome: room4meetingus.OutcomeRefused, Attempt: room4meetingus.AttemptRefusedPolicy,
		Reason: c.ReasonTooManyDevices, Class: c.ClassPolicy}
	if rec = call(t, h, enterBody); rec.Header().Get("Retry-After") != "" ||
		rec.Body.String() != `{"outcome":"refused","attempt":"refused_policy","reason":"too_many_devices","class":"policy"}` {
		t.Fatal(rec.Body.String())
	}
	f.enter = room4meetingus.EnterResult{Outcome: room4meetingus.OutcomeRefused, Attempt: room4meetingus.AttemptRefusedRetry,
		Reason: c.ReasonRateLimited, Class: c.ClassRetry}
	// a replay of the settled refusal: still at least 1 s
	if rec = call(t, h, enterBody); rec.Header().Get("Retry-After") != "1" || !strings.Contains(rec.Body.String(), `"retryAfter":1`) {
		t.Fatal(rec.Body.String())
	}

	// errors map to fixed bodies
	f.err = fmt.Errorf("wrapped: %w", room4meetingus.ErrInvalidRequest)
	if rec = call(t, h, enterBody); rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"invalid_request"}` {
		t.Fatal(rec.Code, rec.Body.String())
	}
	f.err = errors.New("anything " + secretToken)
	if rec = call(t, h, enterBody); rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"service_unavailable"}` {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// a rate-limited request: 429, a fixed body, Retry-After in whole seconds (at least 1)
	for wait, want := range map[time.Duration]string{1500 * time.Millisecond: "2", time.Millisecond: "1", 0: "1", 6 * time.Second: "6"} {
		f.err = fmt.Errorf("wrapped: %w", &room4meetingus.RateLimitedError{RetryAfter: wait})
		if rec = call(t, h, enterBody); rec.Code != http.StatusTooManyRequests || rec.Body.String() != `{"error":"rate_limited"}` ||
			rec.Header().Get("Retry-After") != want {
			t.Fatal(wait, rec.Code, rec.Body.String(), rec.Header())
		}
	}
}

func TestRoomEndpointValidation(t *testing.T) {
	setupMockVerify(t)
	f := &fakeRoom{}
	r := routes(f)
	for path, body := range map[string]string{
		RoomEnterPath:       `{"product":"commitius","spaceID":"s1","meetingID":"m1","role":"participant"}`,
		RoomEnterStatusPath: `{"product":"commitius","spaceID":"s1","meetingID":"m1"}`,
		RoomStatePath:       `{"product":"commitius","spaceID":" ","meetingID":"m1"}`,
	} {
		if rec := call(t, r[path], body); rec.Code != http.StatusBadRequest {
			t.Error(path, rec.Code)
		}
		// an empty body is refused too
		if rec := call(t, r[path], ""); rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"invalid_request"}` {
			t.Error(path, rec.Code, rec.Body.String())
		}
		// malformed, trailing, oversized and unknown-shape bodies all get the same fixed answer
		for _, bad := range []string{"{", `{"product":1}`, `{} {}`, `{"product":"` + strings.Repeat("x", 5000) + `"}`} {
			if rec := call(t, r[path], bad); rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"invalid_request"}` {
				t.Error(path, rec.Code, rec.Body.String())
			}
		}
	}
	for name, err := range map[string]error{
		"no role":         RoomEnterRequest{RoomRequest: RoomRequest{"a", "b", "c"}, RequestID: "r"}.Validate(),
		"no request":      RoomEnterRequest{RoomRequest: RoomRequest{"a", "b", "c"}, Role: "participant"}.Validate(),
		"enter no room":   RoomEnterRequest{RequestID: "r", Role: "participant"}.Validate(),
		"status no room":  RoomEnterStatusRequest{RequestID: "r"}.Validate(),
		"no product":      RoomRequest{SpaceID: "b", MeetingID: "c"}.Validate(),
		"no meeting":      RoomRequest{Product: "a", SpaceID: "b"}.Validate(),
		"status no reqID": RoomEnterStatusRequest{RoomRequest: RoomRequest{"a", "b", "c"}}.Validate(),
	} {
		if err == nil {
			t.Error(name)
		}
	}
	if (RoomEnterRequest{RoomRequest: RoomRequest{"a", "b", "c"}, RequestID: "r", Role: "x"}).Validate() != nil {
		t.Fatal("valid refused")
	}
	if f.gotE.UserID != "" || f.gotS.UserID != "" || f.gotT.UserID != "" {
		t.Fatal("service called for an invalid request")
	}
}

func TestRoomEndpointUnauthenticated(t *testing.T) {
	old := apicore.VerifyRequestAndCreateUserContext
	t.Cleanup(func() { apicore.VerifyRequestAndCreateUserContext = old })
	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, _ *http.Request, _ verify.RequestOptions) (facade.ContextWithUser, error) {
		w.WriteHeader(http.StatusUnauthorized)
		return nil, errors.New("no auth")
	}
	f := &fakeRoom{}
	for _, h := range routes(f) {
		if rec := call(t, h, enterBody); rec.Code != http.StatusUnauthorized {
			t.Fatal(rec.Code)
		}
	}
	if f.gotE.UserID != "" || f.gotS.UserID != "" || f.gotT.UserID != "" {
		t.Fatal("service called without auth")
	}
}

func TestRoomStatusAndStateEndpoints(t *testing.T) {
	setupMockVerify(t)
	at := time.Unix(1800000000, 0).UTC()
	f := &fakeRoom{
		status: room4meetingus.StatusResult{Attempt: room4meetingus.AttemptReceived, Admission: room4meetingus.AdmissionPending, OpensAt: at},
		state: room4meetingus.StateResult{OpensAt: at, StartsAt: at, ClosesAt: at, Open: true, Present: 2, PresenceKnown: true,
			Label: room4meetingus.LabelJoin},
	}
	r := routes(f)
	rec := call(t, r[RoomEnterStatusPath], `{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"request-000000000001"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"attempt":"received"`) || !strings.Contains(rec.Body.String(), `"admission":"pending"`) ||
		f.gotS.UserID != "u1" || f.gotS.RequestID != "request-000000000001" || f.gotS.MeetingID != "m1" {
		t.Fatal(rec.Body.String(), f.gotS)
	}
	rec = call(t, r[RoomStatePath], `{"product":"commitius","spaceID":"s1","meetingID":"m1"}`)
	var st RoomStateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || rec.Code != http.StatusOK || !st.Open || st.Present != 2 ||
		st.Label != "join" || st.OpensAt == nil || !st.OpensAt.Equal(at) || f.gotT.UserID != "u1" {
		t.Fatal(rec.Body.String(), err)
	}
	// zero instants are omitted
	f.state = room4meetingus.StateResult{Reason: c.ReasonNotFound, Class: c.ClassPolicy, Label: room4meetingus.LabelNone}
	if rec = call(t, r[RoomStatePath], `{"product":"commitius","spaceID":"s1","meetingID":"m1"}`); strings.Contains(rec.Body.String(), "opensAt") {
		t.Fatal(rec.Body.String())
	}
	f.err = errors.New("down")
	for _, path := range []string{RoomEnterStatusPath, RoomStatePath} {
		if rec = call(t, r[path], `{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"request-000000000001"}`); rec.Code != http.StatusServiceUnavailable {
			t.Fatal(path, rec.Code)
		}
	}
}
