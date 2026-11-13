package api4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomagenda4meetingus"
)

type fakeAgenda struct {
	view   roomagenda4meetingus.View
	adjust roomagenda4meetingus.AdjustResult
	err    error
	gotV   roomagenda4meetingus.Request
	gotA   roomagenda4meetingus.AdjustRequest
}

func (f *fakeAgenda) Agenda(_ context.Context, r roomagenda4meetingus.Request) (roomagenda4meetingus.View, error) {
	f.gotV = r
	return f.view, f.err
}
func (f *fakeAgenda) Adjust(_ context.Context, r roomagenda4meetingus.AdjustRequest) (roomagenda4meetingus.AdjustResult, error) {
	f.gotA = r
	return f.adjust, f.err
}

var _ AgendaService = (*roomagenda4meetingus.Service)(nil)

func agendaRoutes(svc AgendaService) map[string]http.HandlerFunc {
	m := map[string]http.HandlerFunc{}
	RegisterAgendaRoutes(func(method, path string, h http.HandlerFunc) {
		if method != http.MethodPost {
			panic(method)
		}
		m[path] = h
	}, svc)
	return m
}

const roomBody = `{"product":"commitius","spaceID":"s1","meetingID":"m1"}`

func TestRoomAgendaEndpoint(t *testing.T) {
	setupMockVerify(t)
	tl := agenda.Timeline{ServerNow: "2027-01-15T09:00:00.000Z", Phase: agenda.PhaseStructured, TimelineVersion: 7}
	f := &fakeAgenda{view: roomagenda4meetingus.View{Viewer: &roomagenda4meetingus.Viewer{ParticipantID: "c-u1"}, Timeline: &tl, Allowed: &roomagenda4meetingus.Allowed{Skip: true}, ETag: "abc"}}
	r := agendaRoutes(f)
	if len(r) != 2 {
		t.Fatal(r)
	}
	rec := call(t, r[RoomAgendaPath], roomBody)
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"abc"` {
		t.Fatal(rec.Code, rec.Body.String(), err)
	}
	if got["viewer"].(map[string]any)["participantId"] != "c-u1" || got["etag"] != "abc" || f.gotV.ETag != "" || got["timeline"].(map[string]any)["timelineVersion"] != 7.0 ||
		got["allowed"].(map[string]any)["skip"] != true || f.gotV.UserID != "u1" || f.gotV.MeetingID != "m1" {
		t.Fatal(got, f.gotV)
	}
	f.view = roomagenda4meetingus.View{NotModified: true, ServerNow: "2027-01-15T09:00:01.000Z"}
	rec = call(t, r[RoomAgendaPath], `{"product":"commitius","spaceID":"s1","meetingID":"m1","etag":"abc"}`)
	if rec.Body.String() != `{"notModified":true,"serverNow":"2027-01-15T09:00:01.000Z"}` || f.gotV.ETag != "abc" || rec.Header().Get("ETag") != "" {
		t.Fatal(rec.Body.String(), f.gotV)
	}
	f.view = roomagenda4meetingus.View{Reason: c.ReasonNotFound, Class: c.ClassPolicy}
	if rec = call(t, r[RoomAgendaPath], roomBody); rec.Code != http.StatusOK || rec.Body.String() != `{"reason":"not_found","class":"policy"}` ||
		rec.Header().Get("ETag") != "" {
		t.Fatal(rec.Body.String())
	}
	for err, code := range map[error]int{
		room4meetingus.ErrInvalidRequest:                          http.StatusBadRequest,
		&room4meetingus.RateLimitedError{RetryAfter: time.Second}: http.StatusTooManyRequests,
		room4meetingus.ErrServiceUnavailable:                      http.StatusServiceUnavailable,
	} {
		f.err = err
		if rec = call(t, r[RoomAgendaPath], roomBody); rec.Code != code {
			t.Fatal(err, rec.Code)
		}
	}
	if rec = call(t, r[RoomAgendaPath], `{"product":"commitius"}`); rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Code)
	}
}

func TestRoomAgendaAdjustEndpoint(t *testing.T) {
	setupMockVerify(t)
	f := &fakeAgenda{adjust: roomagenda4meetingus.AdjustResult{Outcome: roomagenda4meetingus.OutcomeApplied,
		View: roomagenda4meetingus.View{Viewer: &roomagenda4meetingus.Viewer{ParticipantID: "c-u1"}, ETag: "e1"}}}
	h := agendaRoutes(f)[RoomAgendaAdjustPath]
	body := `{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"adjust-request-0001","kind":"early_end_vote",` +
		`"basedOnVersion":12,"vote":"approve","requestedAt":"2027-01-15T09:03:20.000Z"}`
	rec := call(t, h, body)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"outcome":"applied","view":{"viewer":{"participantId":"c-u1"},"etag":"e1"}}` {
		t.Fatal(rec.Code, rec.Body.String())
	}
	want := time.Date(2027, 1, 15, 9, 3, 20, 0, time.UTC)
	if g := f.gotA; g.UserID != "u1" || g.RequestID != "adjust-request-0001" || g.Kind != roomagenda4meetingus.KindEarlyEndVote ||
		g.BasedOnVersion != 12 || g.Vote != "approve" || !g.RequestedAt.Equal(want) || g.Order != nil || g.MeetingID != "m1" {
		t.Fatalf("%+v", g)
	}
	// a reorder with a long order fits the larger bound; no requestedAt stays zero
	order := make([]string, 256)
	for i := range order {
		order[i] = "c-" + strings.Repeat("x", 120)
	}
	ob, _ := json.Marshal(order)
	rec = call(t, h, `{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"adjust-request-0002","kind":"reorder","order":`+string(ob)+`}`)
	if rec.Code != http.StatusOK || len(f.gotA.Order) != 256 || !f.gotA.RequestedAt.IsZero() {
		t.Fatal(rec.Code)
	}
	if f.gotA.BasedOnSlot != nil {
		t.Fatal("no basedOnSlot sent")
	}
	call(t, h, `{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"adjust-request-0003","kind":"skip","basedOnSlot":{"id":"turn-c-u1","attempt":2}}`)
	if s := f.gotA.BasedOnSlot; s == nil || s.ID != "turn-c-u1" || s.Attempt != 2 {
		t.Fatalf("%+v", s)
	}
	f.adjust = roomagenda4meetingus.AdjustResult{Outcome: roomagenda4meetingus.OutcomeRefused, Reason: roomagenda4meetingus.ReasonAdjustmentLimit,
		RetryAfter: 29 * time.Second}
	if rec = call(t, h, body); rec.Header().Get("Retry-After") != "29" || !strings.Contains(rec.Body.String(), `"retryAfter":29`) {
		t.Fatal("cooldown", rec.Body.String(), rec.Header())
	}
	f.adjust = roomagenda4meetingus.AdjustResult{Outcome: roomagenda4meetingus.OutcomeRefused, Reason: roomagenda4meetingus.ReasonRetry,
		RetryAfter: 1500 * time.Millisecond}
	if rec = call(t, h, body); rec.Code != http.StatusOK || rec.Header().Get("Retry-After") != "2" || !strings.Contains(rec.Body.String(), `"retryAfter":2`) {
		t.Fatal(rec.Body.String(), rec.Header())
	}
	f.adjust = roomagenda4meetingus.AdjustResult{Outcome: roomagenda4meetingus.OutcomeRefused, Reason: "not_master"}
	if rec = call(t, h, body); rec.Header().Get("Retry-After") != "" || !strings.Contains(rec.Body.String(), `"reason":"not_master"`) {
		t.Fatal(rec.Body.String())
	}
	f.err = errors.New("down")
	if rec = call(t, h, body); rec.Code != http.StatusServiceUnavailable {
		t.Fatal(rec.Code)
	}
	for name, err := range map[string]error{
		"no request id": RoomAgendaAdjustRequest{RoomRequest: RoomRequest{"a", "b", "c"}, Kind: "skip"}.Validate(),
		"no kind":       RoomAgendaAdjustRequest{RoomRequest: RoomRequest{"a", "b", "c"}, RequestID: "r"}.Validate(),
		"no room":       RoomAgendaAdjustRequest{RequestID: "r", Kind: "skip"}.Validate(),
	} {
		if err == nil {
			t.Error(name)
		}
	}
	if rec = call(t, h, `{"product":"commitius","spaceID":"s1","meetingID":"m1","kind":"skip"}`); rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Code)
	}
}
