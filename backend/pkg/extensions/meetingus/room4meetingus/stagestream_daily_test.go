package room4meetingus

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/daily4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

type streamHTTPStep struct {
	room, action string
	status       int // zero loses the response at the transport
	cancel       context.CancelFunc
}

// streamHTTPScript runs inside the test process. Only the streaming client's
// requests reach it. Admission and presence use the existing room fixture.
type streamHTTPScript struct {
	t       *testing.T
	pending []streamHTTPStep
}

func (s *streamHTTPScript) expect(steps ...streamHTTPStep) {
	s.t.Helper()
	if len(s.pending) != 0 {
		s.t.Fatalf("missing streaming requests: %+v", s.pending)
	}
	s.pending = steps
}

func (s *streamHTTPScript) RoundTrip(r *http.Request) (*http.Response, error) {
	s.t.Helper()
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
	}
	if len(s.pending) == 0 {
		s.t.Fatalf("unexpected streaming request: %s %s", r.Method, r.URL.Path)
	}
	step := s.pending[0]
	s.pending = s.pending[1:]
	path := "/v1/rooms/" + step.room + "/live-streaming/" + step.action
	if r.Method != http.MethodPost || r.URL.Path != path {
		s.t.Fatalf("stream request = %s %s, want POST %s", r.Method, r.URL.Path, path)
	}
	if err := r.Context().Err(); err != nil {
		s.t.Fatalf("%s reached HTTP with a canceled context: %v", step.action, err)
	}
	if step.cancel != nil {
		step.cancel()
	}
	if step.status == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{StatusCode: step.status, Body: io.NopCloser(strings.NewReader("{}"))}, nil
}

func startDailyStageStream(t *testing.T) (*env, *StageStream, *streamHTTPScript, StreamTarget, string) {
	t.Helper()
	e, _, _ := twoConnected(t)
	script := &streamHTTPScript{t: t}
	t.Cleanup(func() { script.expect() })
	client, err := daily4meetingus.New(daily4meetingus.Config{
		BaseURL: "http://127.0.0.1/v1", RoomHost: "fixture.daily.test", Mode: p.ModeTest,
		APIKey: p.NewSecret("fixture-api-key"), Now: e.clk.Now,
		HTTPClient: &http.Client{Transport: script}, Retries: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := NewStageStream(e.svc, client)
	if err != nil {
		t.Fatal(err)
	}
	to := StreamTarget{Destinations: []p.StreamDestination{
		p.NewStreamDestination("rtmps://fixture.example.test/live", "fixture-stream-key"),
	}}
	e.setStage(stageChange(0, "u1"))
	room := e.gate(e.currentEpoch()).RoomName
	script.expect(streamHTTPStep{room: room, action: "start", status: http.StatusOK})
	if _, err := stream.Start(e.ctx, stageSubject, mark, to); err != nil {
		t.Fatalf("initial Start: %v", err)
	}
	return e, stream, script, to, room
}

func TestStageStreamDailyBlocksReplacementUntilStopConfirmed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		kind   p.Kind
	}{
		{"400", http.StatusBadRequest, p.KindInvalidRequest},
		{"403", http.StatusForbidden, p.KindStreamingNotAllowed},
		{"500", http.StatusInternalServerError, p.KindUnknownOutcome},
		{"lost response", 0, p.KindUnknownOutcome},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, stream, script, to, old := startDailyStageStream(t)
			// Exercise the fixture's real epoch rollover without changing the stage.
			e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed })
			e.join(e.mustAdmit("u1", 3))
			current := e.gate(e.currentEpoch()).RoomName
			if e.currentEpoch() != 2 || current == old {
				t.Fatalf("room did not roll over: epoch=%d room=%q", e.currentEpoch(), current)
			}

			script.expect(streamHTTPStep{room: old, action: "stop", status: tc.status})
			_, err := stream.Start(e.ctx, stageSubject, mark, to)
			if !errors.Is(err, ErrStreamNotCleared) || errors.Is(err, ErrStreamStopped) ||
				p.KindOf(err) != tc.kind || p.StatusOf(err) != tc.status || !slices.Equal(stream.live[loc], []string{old}) {
				t.Fatalf("unconfirmed stop: error=%v tracked=%v", err, stream.live[loc])
			}

			script.expect(
				streamHTTPStep{room: old, action: "stop", status: http.StatusNotFound},
				streamHTTPStep{room: current, action: "start", status: http.StatusOK},
			)
			if got, err := stream.Start(e.ctx, stageSubject, mark, to); err != nil ||
				got.Room != current || !slices.Equal(stream.live[loc], []string{current}) {
				t.Fatalf("replacement after 404: room=%q error=%v tracked=%v", got.Room, err, stream.live[loc])
			}
		})
	}
}

func TestStageStreamDailyStopsAfterCancelledUpdateLosesResponse(t *testing.T) {
	e, stream, script, _, room := startDailyStageStream(t)
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	script.expect(
		streamHTTPStep{room: room, action: "update", cancel: cancel},
		streamHTTPStep{room: room, action: "stop", status: http.StatusNotFound},
	)
	_, err := stream.Sync(ctx, stageSubject, mark)
	var failure *p.Error
	if ctx.Err() != context.Canceled || !stoppedClosed(err, p.ErrUnknownOutcome) ||
		!errors.As(err, &failure) || failure.Op != "update_stream" || failure.Status != 0 || len(stream.live) != 0 {
		t.Fatalf("cancelled update cleanup: ctx=%v error=%v tracked=%v", ctx.Err(), err, stream.live)
	}
	script.expect()
	e.setStage(stageChange(1))
	if _, err := stream.Sync(e.ctx, stageSubject, mark); !causeOnly(err, ErrNothingOnAir) {
		t.Fatalf("Sync after confirmed cleanup: %v", err)
	}
}
