package daily4meetingus

import (
	"encoding/json"
	"strings"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ClassifyStreamEvent reads an AUTHENTICATED webhook body (verify it with
// WebhookVerifier first) and reports a live-stream failure as a typed error:
//
//   - streaming.error naming a refused publish or authorisation (the provider
//     reached the destination and it refused the key): KindBadStreamKey;
//   - any other streaming.error, or a streaming.warning naming a destination
//     (one destination stopped accepting media while others continue):
//     KindDestinationDropped.
//
// Anything else (other types, warnings naming no destination, unreadable
// bodies) is a nil error. room is the event's room name when it is a valid
// room name, else "". The error carries no provider text: Daily reduces RTMP
// URLs in events to scheme://host, and even that is not kept.
//
// PROVISIONAL: Daily documents no distinct bad-key code; the message match
// ("publish", "auth") is an inference to confirm in the real-account run.
func ClassifyStreamEvent(body []byte) (room string, err error) {
	const op = "stream_event"
	var ev struct {
		Type    string `json:"type"`
		Payload struct {
			Room    string `json:"room_name"`
			Error   string `json:"error_message"`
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
		msg := strings.ToLower(ev.Payload.Error)
		if strings.Contains(msg, "publish") || strings.Contains(msg, "auth") {
			return room, p.NewError(p.KindBadStreamKey, op, 0)
		}
		return room, p.NewError(p.KindDestinationDropped, op, 0)
	case "streaming.warning":
		if len(ev.Payload.Details.Endpoints) > 0 {
			return room, p.NewError(p.KindDestinationDropped, op, 0)
		}
		return room, nil
	}
	return "", nil
}
