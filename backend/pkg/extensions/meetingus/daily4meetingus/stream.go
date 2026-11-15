package daily4meetingus

// Live streaming (RTMP) for a group room via Daily's REST API:
//
//	start   POST /rooms/{name}/live-streaming/start   {instanceId, endpoints: [{endpoint}], layout}
//	update  POST /rooms/{name}/live-streaming/update  {instanceId, layout}
//	stop    POST /rooms/{name}/live-streaming/stop    {instanceId}
//
// Each answers 200 {"sent":"true"} when the request was forwarded to the media
// server, NOT when the stream is live: a bad stream key or a dropped
// destination arrives later as a streaming.error / streaming.warning webhook
// (see ClassifyStreamEvent). PROVISIONAL (testdata/README.md, live streaming;
// probe script testdata/live-stream-probe.sh): the "custom" layout with
// composition "daily:baseline", its participants selection by session id
// (PRIVACY: see provider4meetingus.StreamLayout), instanceId on stop, 403 as
// "account cannot stream" and 404 as "no call" are taken from Daily's public
// documentation, not from live captures.
//
// Destinations are passed through as per-start direct `endpoints` objects
// (Daily discourages sensitive values in `rtmpUrl`): they are never stored,
// never sent as a room property (streaming_endpoints) and never logged.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

var _ p.LiveStreamer = (*Client)(nil)

const streamComposition = "daily:baseline"

// streamNamespace is the RFC 4122 URL namespace, used for instance ids.
var streamNamespace = [16]byte{0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}

// streamInstanceID is the room's one fixed stream instance:
// UUIDv5(URL namespace, "meetingus-live-stream:"+room). Every start, update
// and stop names it, so a start retried after an unknown outcome addresses
// the same instance instead of opening a second stream.
func streamInstanceID(room string) string {
	h := sha1.New()
	h.Write(streamNamespace[:])
	h.Write([]byte("meetingus-live-stream:" + room))
	b := h.Sum(nil)[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	x := hex.EncodeToString(b)
	return x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]
}

// providerSelectors are participant selector words Daily reads as groups,
// not session ids ("*" already fails ValidOpaqueID).
var providerSelectors = map[string]bool{"owners": true, "local": true}

// sessionsOnly refuses any on-air id Daily would read as a group selector.
func sessionsOnly(ids []string) bool {
	for _, id := range ids {
		if providerSelectors[strings.ToLower(id)] {
			return false
		}
	}
	return true
}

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

// streamLog is the safe summary of one call: scalars only, so no handler ever
// receives an object that holds a destination.
type streamLog struct {
	room         string // set only once the room name is validated
	dests, onAir int
	overlay      bool
}

// logStream writes one summary line.
func (c *Client) logStream(ctx context.Context, op string, err error, l streamLog) {
	if c.log == nil {
		return
	}
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelWarn
	}
	c.log.LogAttrs(ctx, level, "meetingus live stream", slog.String("room", l.room), slog.Int("destinations", l.dests),
		slog.Int("on_air", l.onAir), slog.Bool("overlay", l.overlay),
		slog.String("op", op), slog.String("kind", string(p.KindOf(err))), slog.Int("status", p.StatusOf(err)))
}

type streamEndpoint struct {
	Endpoint string `json:"endpoint"`
}

// StartStream starts the room's stream instance to every destination
// ("{url}/{key}"). After KindUnknownOutcome, stop before retrying (see
// provider4meetingus.LiveStreamer).
func (c *Client) StartStream(ctx context.Context, req p.StreamStart) (err error) {
	const op = "start_stream"
	l := streamLog{dests: len(req.Destinations), onAir: len(req.Layout.OnAir), overlay: req.Layout.Overlay != ""}
	defer func() { c.logStream(ctx, op, err, l) }()
	if !c.group(req.Room) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	l.room = req.Room
	if err := req.Validate(); err != nil {
		return err
	}
	if !sessionsOnly(req.Layout.OnAir) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	endpoints := make([]streamEndpoint, len(req.Destinations))
	for i, d := range req.Destinations {
		endpoints[i] = streamEndpoint{d.Target().Reveal()}
	}
	return c.streamCall(ctx, op, req.Room, "start", struct {
		InstanceID  string           `json:"instanceId"`
		Endpoints   []streamEndpoint `json:"endpoints"`
		Layout      streamLayout     `json:"layout"`
		MaxDuration int64            `json:"maxDuration"` // seconds
	}{streamInstanceID(req.Room), endpoints, layoutOf(req.Layout), int64(req.EffectiveMaxDuration() / time.Second)})
}

// UpdateStream changes the on-air sessions and overlay of a running stream.
func (c *Client) UpdateStream(ctx context.Context, req p.StreamUpdate) (err error) {
	const op = "update_stream"
	l := streamLog{onAir: len(req.Layout.OnAir), overlay: req.Layout.Overlay != ""}
	defer func() { c.logStream(ctx, op, err, l) }()
	if !c.group(req.Room) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	l.room = req.Room
	if err := req.Validate(); err != nil {
		return err
	}
	if !sessionsOnly(req.Layout.OnAir) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	return c.streamCall(ctx, op, req.Room, "update", struct {
		InstanceID string       `json:"instanceId"`
		Layout     streamLayout `json:"layout"`
	}{streamInstanceID(req.Room), layoutOf(req.Layout)})
}

// StopStream stops the room's stream. 404 (no room or no call, hence no
// stream) is success. A stop with no stream running may instead answer 400
// (PROVISIONAL, testdata/README.md question 40), returned as
// KindInvalidRequest. Stopping is idempotent in effect: callers may retry it
// safely, and should on KindUnknownOutcome so a lost answer does not leave a
// stream running.
func (c *Client) StopStream(ctx context.Context, room string) (err error) {
	const op = "stop_stream"
	var l streamLog
	defer func() { c.logStream(ctx, op, err, l) }()
	if !c.group(room) {
		return p.NewError(p.KindInvalidRequest, op, 0)
	}
	l.room = room
	body := struct {
		InstanceID string `json:"instanceId"`
	}{streamInstanceID(room)}
	if err := c.streamCall(ctx, op, room, "stop", body); !errors.Is(err, p.ErrNotFound) {
		return err
	}
	return nil
}
