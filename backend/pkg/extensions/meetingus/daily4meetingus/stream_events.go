package daily4meetingus

import (
	"encoding/json"
	"strings"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ClassifyStreamEvent reads an AUTHENTICATED webhook body (verify it with
// WebhookVerifier first) and reports a live-stream problem as a typed error:
//
//   - streaming.error with Daily's refused-publish signature
//     ("'publish' cmd failed"): KindBadStreamKey. PROVISIONAL: Daily documents
//     no distinct bad-key code, and an ingest that is down may give the same
//     text, so callers should word it as "the destination refused the stream
//     (check the key)", not "your key is wrong";
//   - any other streaming.error: KindStreamFailed (op stream_event.error);
//   - streaming.warning that is a refused change ("cannot remove", "layout",
//     "update"; Daily's documented example names endpoints too):
//     KindStreamUpdateRejected;
//   - any other streaming.warning naming a destination: KindDestinationDropped;
//   - any other streaming.warning: KindStreamFailed (op stream_event.warning).
//
// Other types and unreadable bodies are a nil error. room is the event's room
// name when it is a valid room name, else "". The error carries no provider
// text: Daily reduces RTMP URLs in events to scheme://host, and even that is
// not kept.
func ClassifyStreamEvent(body []byte) (room string, err error) {
	var ev struct {
		Type    string `json:"type"`
		Payload struct {
			Room    string `json:"room_name"`
			Error   string `json:"error_message"`
			Warning string `json:"warning_message"`
			Details struct {
				Endpoints []string `json:"endpoints"`
			} `json:"details"`
		} `json:"payload"`
	}
	if json.Unmarshal(body, &ev) != nil {
		return "", nil
	}
	if p.ValidRoomName(ev.Payload.Room) {
		room = ev.Payload.Room
	}
	switch ev.Type {
	case "streaming.error":
		const op = "stream_event.error"
		if strings.Contains(ev.Payload.Error, "'publish' cmd failed") {
			return room, p.NewError(p.KindBadStreamKey, op, 0)
		}
		return room, p.NewError(p.KindStreamFailed, op, 0)
	case "streaming.warning":
		const op = "stream_event.warning"
		msg := strings.ToLower(ev.Payload.Warning)
		switch {
		case strings.Contains(msg, "cannot remove") || strings.Contains(msg, "layout") || strings.Contains(msg, "update"):
			return room, p.NewError(p.KindStreamUpdateRejected, op, 0)
		case len(ev.Payload.Details.Endpoints) > 0:
			return room, p.NewError(p.KindDestinationDropped, op, 0)
		}
		return room, p.NewError(p.KindStreamFailed, op, 0)
	}
	return "", nil
}
