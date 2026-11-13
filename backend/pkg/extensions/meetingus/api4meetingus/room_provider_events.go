package api4meetingus

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/feed4meetingus"
)

// RoomProviderEventsPath is the provider webhook receiver of the group room.
// It is mounted only by meetingus.ModuleWithRoom with a provider feed.
const RoomProviderEventsPath = "/v0/meetingus/room_provider_events"

// ProviderEvents is the feed used by the endpoint (*feed4meetingus.Feed).
type ProviderEvents interface {
	Ingest(ctx context.Context, raw []byte, header http.Header) (feed4meetingus.Result, error)
}

var _ ProviderEvents = (*feed4meetingus.Feed)(nil)

// RegisterProviderEventsRoute mounts the provider webhook receiver.
func RegisterProviderEventsRoute(handle extension.HTTPHandleFunc, ev ProviderEvents) {
	handle(http.MethodPost, RoomProviderEventsPath, roomProviderEvents(ev))
}

// roomProviderEvents authenticates by the provider signature only (no user
// cookie or token is read), reads the raw body up to feed4meetingus.MaxBody
// and answers with fixed bodies: 200 once the event is durably stored (or it
// is a verified no-op), 401 unverified, 404 an unverified body that is not a
// group-room event, 409 not_group_room a VERIFIED event that is not a
// group-room event (a provider webhook URL pointed here instead of at the
// host dispatcher: the non-2xx makes the provider retry and alert instead of
// silently dropping, say, mentorship events), 413 too large, 503 when the
// event could not be stored (the provider retries).
func roomProviderEvents(ev ProviderEvents) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		body, err := io.ReadAll(io.LimitReader(r.Body, feed4meetingus.MaxBody+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
			return
		}
		res, err := ev.Ingest(r.Context(), body, r.Header)
		switch {
		case errors.Is(err, feed4meetingus.ErrTooLarge):
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too_large"})
		case errors.Is(err, feed4meetingus.ErrUnauthenticated):
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		case err != nil:
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "service_unavailable"})
		case res.Outcome == feed4meetingus.OutcomeNotOurs && !res.Verified:
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		case res.Outcome == feed4meetingus.OutcomeNotOurs:
			writeJSON(w, http.StatusConflict, map[string]string{"error": "not_group_room"})
		case res.Outcome == feed4meetingus.OutcomeRefused:
			writeJSON(w, http.StatusOK, map[string]string{"result": "discarded"})
		default:
			writeJSON(w, http.StatusOK, map[string]string{"result": "accepted"})
		}
	}
}
