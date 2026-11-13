package api4meetingus

import (
	"context"
	"net/http"
	"time"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomagenda4meetingus"
	"github.com/strongo/validation"
)

// Agenda endpoint paths (plan F16b). They are mounted only by
// meetingus.ModuleWithRoom, with a provider feed and an agenda plan source.
const (
	RoomAgendaPath       = "/v0/meetingus/room_agenda"
	RoomAgendaAdjustPath = "/v0/meetingus/room_agenda_adjust"
)

// AgendaService is the agenda core used by the endpoints
// (*roomagenda4meetingus.Service).
type AgendaService interface {
	Agenda(ctx context.Context, req roomagenda4meetingus.Request) (roomagenda4meetingus.View, error)
	Adjust(ctx context.Context, req roomagenda4meetingus.AdjustRequest) (roomagenda4meetingus.AdjustResult, error)
}

// RegisterAgendaRoutes mounts room_agenda and room_agenda_adjust.
func RegisterAgendaRoutes(handle extension.HTTPHandleFunc, svc AgendaService) {
	handle(http.MethodPost, RoomAgendaPath, roomAgenda(svc))
	handle(http.MethodPost, RoomAgendaAdjustPath, roomAgendaAdjust(svc))
}

// maxAgendaAdjustBody bounds an adjustment body: a reorder carries up to 256
// contact ids of up to 128 characters.
const maxAgendaAdjustBody = 40 << 10

// RoomAgendaAdjustRequest is the room_agenda_adjust body.
type RoomAgendaAdjustRequest struct {
	RoomRequest
	RequestID      string `json:"requestID"`
	Kind           string `json:"kind"`
	BasedOnVersion int64  `json:"basedOnVersion"`
	// Vote (approve|decline) and RequestedAt (the voted request's
	// requestedAt, as the timeline gave it) are for early_end_vote only.
	Vote        string     `json:"vote,omitempty"`
	RequestedAt *time.Time `json:"requestedAt,omitempty"`
	// Order is the new order of the pending turn owners (reorder only).
	Order []string `json:"order,omitempty"`
}

// Validate checks required fields (the agenda core validates their shape).
func (r RoomAgendaAdjustRequest) Validate() error {
	if r.RequestID == "" {
		return validation.NewErrRecordIsMissingRequiredField("requestID")
	}
	if r.Kind == "" {
		return validation.NewErrRecordIsMissingRequiredField("kind")
	}
	return r.RoomRequest.Validate()
}

// RoomAgendaAdjustResponse is the room_agenda_adjust body.
type RoomAgendaAdjustResponse struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	// RetryAfter is set (whole seconds, at least 1) for a retry refusal; the
	// same value is sent as the Retry-After header.
	RetryAfter *int64                    `json:"retryAfter,omitempty"`
	View       roomagenda4meetingus.View `json:"view"`
}

func roomAgenda(svc AgendaService) http.HandlerFunc {
	return roomEndpoint(func(ctx context.Context, w http.ResponseWriter, userID string, req RoomRequest) (any, error) {
		v, err := svc.Agenda(ctx, roomagenda4meetingus.Request{UserID: userID, Location: req.location()})
		if err != nil {
			return nil, err
		}
		if v.ETag != "" {
			w.Header().Set("ETag", `"`+v.ETag+`"`)
		}
		return v, nil
	})
}

func roomAgendaAdjust(svc AgendaService) http.HandlerFunc {
	return roomEndpointMax(maxAgendaAdjustBody, func(ctx context.Context, w http.ResponseWriter, userID string, req RoomAgendaAdjustRequest) (any, error) {
		in := roomagenda4meetingus.AdjustRequest{UserID: userID, Location: req.location(), RequestID: req.RequestID,
			Kind: roomagenda4meetingus.Kind(req.Kind), Vote: req.Vote, BasedOnVersion: req.BasedOnVersion, Order: req.Order}
		if req.RequestedAt != nil {
			in.RequestedAt = *req.RequestedAt
		}
		res, err := svc.Adjust(ctx, in)
		if err != nil {
			return nil, err
		}
		out := RoomAgendaAdjustResponse{Outcome: string(res.Outcome), Reason: res.Reason, View: res.View}
		if res.Reason == roomagenda4meetingus.ReasonRetry {
			secs := retryAfter(w, res.RetryAfter)
			out.RetryAfter = &secs
		}
		return out, nil
	})
}
