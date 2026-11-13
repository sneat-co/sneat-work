package api4meetingus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/feed4meetingus"
)

type stubEvents struct {
	res     feed4meetingus.Result
	err     error
	gotBody []byte
	gotHdr  http.Header
}

func (s *stubEvents) Ingest(_ context.Context, raw []byte, h http.Header) (feed4meetingus.Result, error) {
	s.gotBody, s.gotHdr = raw, h
	return s.res, s.err
}

type errBody struct{}

func (errBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestRoomProviderEventsRoute(t *testing.T) {
	var got []string
	RegisterProviderEventsRoute(func(method, path string, _ http.HandlerFunc) { got = append(got, method+" "+path) }, &stubEvents{})
	if len(got) != 1 || got[0] != "POST "+RoomProviderEventsPath {
		t.Fatal(got)
	}
}

func TestRoomProviderEvents(t *testing.T) {
	for _, x := range []struct {
		res    feed4meetingus.Result
		err    error
		status int
		body   string
	}{
		{feed4meetingus.Result{Outcome: feed4meetingus.OutcomeStored, Verified: true}, nil, 200, `{"result":"accepted"}`},
		{feed4meetingus.Result{Outcome: feed4meetingus.OutcomeDuplicate, Verified: true}, nil, 200, `{"result":"accepted"}`},
		{feed4meetingus.Result{Outcome: feed4meetingus.OutcomeVerification, Verified: true}, nil, 200, `{"result":"accepted"}`},
		{feed4meetingus.Result{Outcome: feed4meetingus.OutcomeRefused, Verified: true}, nil, 200, `{"result":"discarded"}`},
		{feed4meetingus.Result{Outcome: feed4meetingus.OutcomeNotOurs, Verified: true}, nil, 409, `{"error":"not_group_room"}`},
		{feed4meetingus.Result{Outcome: feed4meetingus.OutcomeNotOurs}, nil, 404, `{"error":"not_found"}`},
		{feed4meetingus.Result{}, feed4meetingus.ErrUnauthenticated, 401, `{"error":"unauthenticated"}`},
		{feed4meetingus.Result{}, feed4meetingus.ErrTooLarge, 413, `{"error":"too_large"}`},
		{feed4meetingus.Result{}, fmt.Errorf("%w: boom", feed4meetingus.ErrStorage), 503, `{"error":"service_unavailable"}`},
	} {
		ev := &stubEvents{res: x.res, err: x.err}
		req := httptest.NewRequest(http.MethodPost, RoomProviderEventsPath, bytes.NewReader([]byte(`{"a":1}`)))
		req.Header.Set("X-Webhook-Signature", "sig")
		rec := httptest.NewRecorder()
		roomProviderEvents(ev)(rec, req)
		if rec.Code != x.status || rec.Body.String() != x.body || rec.Header().Get("Cache-Control") != "no-store, max-age=0" {
			t.Fatalf("%+v %v: %d %s %v", x.res, x.err, rec.Code, rec.Body, rec.Header())
		}
		if string(ev.gotBody) != `{"a":1}` || ev.gotHdr.Get("X-Webhook-Signature") != "sig" {
			t.Fatal("raw body or headers not passed through")
		}
	}
	// the body is read up to MaxBody+1 bytes, so the feed sees an oversize body as oversize
	ev := &stubEvents{err: feed4meetingus.ErrTooLarge}
	big := bytes.Repeat([]byte("x"), 3*feed4meetingus.MaxBody)
	rec := httptest.NewRecorder()
	roomProviderEvents(ev)(rec, httptest.NewRequest(http.MethodPost, RoomProviderEventsPath, bytes.NewReader(big)))
	if len(ev.gotBody) != feed4meetingus.MaxBody+1 || rec.Code != 413 {
		t.Fatal(len(ev.gotBody), rec.Code)
	}
	// an unreadable body
	rec = httptest.NewRecorder()
	roomProviderEvents(&stubEvents{})(rec, httptest.NewRequest(http.MethodPost, RoomProviderEventsPath, errBody{}))
	if rec.Code != 400 || rec.Body.String() != `{"error":"invalid_request"}` {
		t.Fatal(rec.Code, rec.Body)
	}
}
