package daily4meetingus

// Live streaming (RTMP) for a group room via Daily's REST API:
//
//	start   POST /rooms/{name}/live-streaming/start   {rtmpUrl: [...], layout}
//	update  POST /rooms/{name}/live-streaming/update  {layout}
//	stop    POST /rooms/{name}/live-streaming/stop    (no body)
//
// Each answers 200 {"sent":"true"} when the request was forwarded to the media
// server, NOT when the stream is live: a bad stream key or a dropped
// destination arrives later as a streaming.error / streaming.warning webhook
// (see ClassifyStreamEvent). PROVISIONAL (testdata/README.md, live streaming):
// the "custom" layout with composition "daily:baseline", its participants
// selection by session id, 403 as "account cannot stream" and 404 as "no call"
// are taken from Daily's public documentation, not from live captures.
//
// Destinations are passed through in the start body only: they are never
// stored, never sent as a room property (streaming_endpoints) and never logged.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

var _ p.LiveStreamer = (*Client)(nil)

const streamComposition = "daily:baseline"

type streamParticipants struct {
	Video []string `json:"video"`
	Audio []string `json:"audio"`
}

type streamLayout struct {
	Preset        string             `json:"preset"`
	CompositionID string             `json:"composition_id"`
	Params        map[string]any     `json:"composition_params"`
	Participants  streamParticipants `json:"participants"`
}

// layoutOf renders the port layout as a baseline composition showing exactly
// the on-air sessions (video and audio) and, when set, the text overlay at the
// bottom. Daily resets the participant selection when an update omits it, so
// every update sends the full layout.
func layoutOf(l p.StreamLayout) streamLayout {
	params := map[string]any{"showTextOverlay": l.Overlay != ""}
	if l.Overlay != "" {
		params["text.content"] = l.Overlay
		params["text.align_vertical"] = "bottom"
	}
	ids := append([]string(nil), l.OnAir...)
	return streamLayout{Preset: "custom", CompositionID: streamComposition, Params: params,
		Participants: streamParticipants{Video: ids, Audio: ids}}
}

// streamCall posts one live-streaming action. It is a mutation: never retried,
// and a lost answer is KindUnknownOutcome. 403 (the key is valid but the
// account may not use the feature) is KindStreamingNotAllowed.
func (c *Client) streamCall(ctx context.Context, op, room, action string, body any) error {
	_, err := doJSON[json.RawMessage](c, ctx, op, http.MethodPost, "/rooms/"+room+"/live-streaming/"+action, body, false)
	if p.StatusOf(err) == http.StatusForbidden {
		return p.NewError(p.KindStreamingNotAllowed, op, http.StatusForbidden)
	}
	return err
}

// logStream writes one summary line. attrs must hold no destination.
func (c *Client) logStream(ctx context.Context, op string, err error, attrs ...slog.Attr) {
	if c.log == nil {
		return
	}
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelWarn
	}
	attrs = append(attrs, slog.String("op", op), slog.String("kind", string(p.KindOf(err))), slog.Int("status", p.StatusOf(err)))
	c.log.LogAttrs(ctx, level, "meetingus live stream", attrs...)
}

func layoutAttrs(room string, l p.StreamLayout) []slog.Attr {
	return []slog.Attr{slog.String("room", room), slog.Int("on_air", len(l.OnAir)), slog.Bool("overlay", l.Overlay != "")}
}

// StartStream starts the room's stream to every destination ("{url}/{key}").
func (c *Client) StartStream(ctx context.Context, req p.StreamStart) (err error) {
	const op = "start_stream"
	defer func() { c.logStream(ctx, op, err, slog.Any("request", req)) }()
	if !c.group(req.Room) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	if err := req.Validate(); err != nil {
		return err
	}
	targets := make([]string, len(req.Destinations))
	for i, d := range req.Destinations {
		targets[i] = d.Target().Reveal()
	}
	return c.streamCall(ctx, op, req.Room, "start", struct {
		RTMPURL []string     `json:"rtmpUrl"`
		Layout  streamLayout `json:"layout"`
	}{targets, layoutOf(req.Layout)})
}

// UpdateStream changes the on-air sessions and overlay of a running stream.
func (c *Client) UpdateStream(ctx context.Context, req p.StreamUpdate) (err error) {
	const op = "update_stream"
	defer func() { c.logStream(ctx, op, err, layoutAttrs(req.Room, req.Layout)...) }()
	if !c.group(req.Room) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	if err := req.Validate(); err != nil {
		return err
	}
	return c.streamCall(ctx, op, req.Room, "update", struct {
		Layout streamLayout `json:"layout"`
	}{layoutOf(req.Layout)})
}

// StopStream stops the room's stream. 404 (no room or no call, hence no
// stream) is success. A stop with no stream running may instead answer 400
// (PROVISIONAL, testdata/README.md question 40), returned as
// KindInvalidRequest. Stopping is idempotent in effect: callers may retry it
// safely, and should on KindUnknownOutcome so a lost answer does not leave a
// stream running.
func (c *Client) StopStream(ctx context.Context, room string) (err error) {
	const op = "stop_stream"
	defer func() { c.logStream(ctx, op, err, slog.String("room", room)) }()
	if !c.group(room) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	if err := c.streamCall(ctx, op, room, "stop", nil); !errors.Is(err, p.ErrNotFound) {
		return err
	}
	return nil
}
