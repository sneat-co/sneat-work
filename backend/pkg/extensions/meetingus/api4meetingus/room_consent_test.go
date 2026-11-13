package api4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomconsent4meetingus"
)

type fakeConsent struct {
	view   roomconsent4meetingus.View
	ask    roomconsent4meetingus.AskResult
	answer roomconsent4meetingus.AnswerResult
	err    error
	gotV   roomconsent4meetingus.Request
	gotQ   roomconsent4meetingus.AskRequest
	gotA   roomconsent4meetingus.AnswerRequest
}

func (f *fakeConsent) Consent(_ context.Context, r roomconsent4meetingus.Request) (roomconsent4meetingus.View, error) {
	f.gotV = r
	return f.view, f.err
}
func (f *fakeConsent) Ask(_ context.Context, r roomconsent4meetingus.AskRequest) (roomconsent4meetingus.AskResult, error) {
	f.gotQ = r
	return f.ask, f.err
}
func (f *fakeConsent) Answer(_ context.Context, r roomconsent4meetingus.AnswerRequest) (roomconsent4meetingus.AnswerResult, error) {
	f.gotA = r
	return f.answer, f.err
}

var _ ConsentService = (*roomconsent4meetingus.Service)(nil)

func consentRoutes(svc ConsentService) map[string]http.HandlerFunc {
	m := map[string]http.HandlerFunc{}
	RegisterConsentRoutes(func(method, path string, h http.HandlerFunc) {
		if method != http.MethodPost {
			panic(method)
		}
		m[path] = h
	}, svc)
	return m
}

// goldenBodies reads the request bodies pinned by roomconsent4meetingus's wire goldens.
func goldenBodies(t *testing.T, file string, keys ...string) []string {
	t.Helper()
	b, err := os.ReadFile("../roomconsent4meetingus/testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, k := range keys {
		if all[k] == nil {
			t.Fatal(k)
		}
		out = append(out, string(all[k]))
	}
	return out
}

func TestRoomConsentEndpoint(t *testing.T) {
	setupMockVerify(t)
	f := &fakeConsent{view: roomconsent4meetingus.View{Mine: roomconsent4meetingus.MineNone, Recording: roomconsent4meetingus.RecordingOff, ETag: "abc"}}
	r := consentRoutes(f)
	if len(r) != 3 {
		t.Fatal(r)
	}
	rec := call(t, r[RoomConsentPath], `{"product":"commitius","spaceID":"s1","meetingID":"m1","locale":"de"}`)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"abc"` || f.gotV.UserID != "u1" || f.gotV.Locale != "de" || f.gotV.MeetingID != "m1" {
		t.Fatal(rec.Code, rec.Body.String(), f.gotV)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["mine"] != "none" || got["recording"] != "off" || got["etag"] != "abc" {
		t.Fatal(got, err)
	}
	f.view = roomconsent4meetingus.View{NotModified: true}
	if rec = call(t, r[RoomConsentPath], `{"product":"commitius","spaceID":"s1","meetingID":"m1","etag":"abc"}`); rec.Body.String() != `{"notModified":true}` ||
		f.gotV.ETag != "abc" || rec.Header().Get("ETag") != "" {
		t.Fatal(rec.Body.String())
	}
	for err, code := range map[error]int{
		room4meetingus.ErrInvalidRequest:                          http.StatusBadRequest,
		&room4meetingus.RateLimitedError{RetryAfter: time.Second}: http.StatusTooManyRequests,
		room4meetingus.ErrServiceUnavailable:                      http.StatusServiceUnavailable,
	} {
		f.err = err
		if rec = call(t, r[RoomConsentPath], roomBody); rec.Code != code {
			t.Fatal(err, rec.Code)
		}
	}
}

func TestRoomConsentRequestEndpoint(t *testing.T) {
	setupMockVerify(t)
	f := &fakeConsent{ask: roomconsent4meetingus.AskResult{Outcome: roomconsent4meetingus.OutcomeRefused, Reason: roomconsent4meetingus.ReasonRequestOpen}}
	h := consentRoutes(f)[RoomConsentRequestPath]
	body := goldenBodies(t, "consent-view-wire.json", "requestBody")[0]
	rec := call(t, h, body)
	if rec.Code != http.StatusOK || f.gotQ.RequestID != "ask-request-000001" || f.gotQ.Scope != roomconsent4meetingus.ScopeSeries || f.gotQ.UserID != "u1" ||
		f.gotQ.MeetingID != "sess1" {
		t.Fatal(rec.Code, f.gotQ)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["outcome"] != "refused" || got["reason"] != "request_open" {
		t.Fatal(rec.Body.String())
	}
	for _, bad := range []string{
		`{"product":"commitius","spaceID":"s1","meetingID":"m1","scope":"series"}`,
		`{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"ask-request-000001"}`,
		`{"spaceID":"s1","meetingID":"m1","requestID":"ask-request-000001","scope":"series"}`,
	} {
		if rec = call(t, h, bad); rec.Code != http.StatusBadRequest {
			t.Fatal(bad, rec.Code)
		}
	}
	f.err = &room4meetingus.RateLimitedError{RetryAfter: 30 * time.Second}
	if rec = call(t, h, body); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "30" {
		t.Fatal(rec.Code, rec.Header())
	}
}

func TestRoomConsentAnswerEndpoint(t *testing.T) {
	setupMockVerify(t)
	f := &fakeConsent{answer: roomconsent4meetingus.AnswerResult{Outcome: roomconsent4meetingus.OutcomeRecorded, Mismatch: true}}
	h := consentRoutes(f)[RoomConsentAnswerPath]
	bodies := goldenBodies(t, "consent-answer-wire.json", "yesBody", "noBody", "yesCallBody")
	rec := call(t, h, bodies[0])
	a := f.gotA
	if rec.Code != http.StatusOK || a.UserID != "u1" || a.Choice != roomconsent4meetingus.YesSeries || a.RequestID != "d8ee1041613510e578e9747194731be2" ||
		a.WordingID != "cm-recording-consent-v1-draft" || a.Locale != "en" || a.Version != 1 || a.Kind != "group" || len(a.Hash) != 64 ||
		a.BasedOnSeq != 0 || a.MeetingID != "sess1" {
		t.Fatalf("%d %+v", rec.Code, a)
	}
	if rec = call(t, h, bodies[2]); rec.Code != http.StatusOK || f.gotA.Choice != roomconsent4meetingus.YesCall || f.gotA.OccurrenceID != "sess1" ||
		f.gotA.OccurrenceStart != "2027-01-15T09:00:00.000000Z" || f.gotA.OccurrenceRevision != "rev1" {
		t.Fatalf("the occurrence echo: %d %+v", rec.Code, f.gotA)
	}
	if !json.Valid(rec.Body.Bytes()) || rec.Body.String()[:40] != `{"outcome":"recorded","mismatch":true,"v` {
		t.Fatal(rec.Body.String())
	}
	if call(t, h, bodies[1]); f.gotA.Choice != roomconsent4meetingus.NoCall || f.gotA.Version != 0 {
		t.Fatalf("%+v", f.gotA)
	}
	// a withdrawal needs nothing but the choice
	if rec = call(t, h, `{"product":"commitius","spaceID":"s1","meetingID":"m1","choice":"withdraw_series"}`); rec.Code != http.StatusOK ||
		f.gotA.Choice != roomconsent4meetingus.WithdrawSeries || f.gotA.RequestID != "" || f.gotA.Hash != "" {
		t.Fatal(rec.Code, f.gotA)
	}
	if rec = call(t, h, `{"product":"commitius","spaceID":"s1","meetingID":"m1"}`); rec.Code != http.StatusBadRequest {
		t.Fatal("no choice", rec.Code)
	}
	// a refusal that was not stored is told apart: the client must retry it
	f.err = fmt.Errorf("%w: %w", consent.ErrBlockingNotPersisted, room4meetingus.ErrServiceUnavailable)
	if rec = call(t, h, bodies[1]); rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"not_persisted","held":false}` ||
		rec.Header().Get("Retry-After") != "2" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	f.err = &roomconsent4meetingus.NotPersistedError{Held: true, Err: errors.New("schedule down")}
	if rec = call(t, h, bodies[1]); rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"not_persisted","held":true}` {
		t.Fatal(rec.Code, rec.Body.String())
	}
	f.err = errors.New("down")
	if rec = call(t, h, bodies[1]); rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"service_unavailable"}` {
		t.Fatal(rec.Code, rec.Body.String())
	}
}
