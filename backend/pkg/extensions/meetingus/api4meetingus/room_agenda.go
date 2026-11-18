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
	ProductGuard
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

// RoomAgendaRequest is the room_agenda body. ETag is the etag of the view
// the client holds: when current, the answer is {notModified, serverNow}.
type RoomAgendaRequest struct {
	RoomRequest
	ETag string `json:"etag,omitempty"`
}

// SlotRef is the current slot a slot action was based on.
type SlotRef struct {
	ID      string `json:"id"`
	Attempt int    `json:"attempt"`
}

// RoomAgendaAdjustRequest is the room_agenda_adjust body (wire table in
// roomagenda4meetingus/README.md).
type RoomAgendaAdjustRequest struct {
	RoomRequest
	RequestID string `json:"requestID"`
	Kind      string `json:"kind"`
	// BasedOnSlot is required for extend_60, done and skip (the current
	// slot's id and attempt); BasedOnVersion is checked for reorder and
	// early_end_propose.
	BasedOnSlot    *SlotRef `json:"basedOnSlot,omitempty"`
	BasedOnVersion int64    `json:"basedOnVersion"`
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

// RoomAgendaAdjustResponse is the room_agenda_adjust body. RetryAfter
// (whole seconds, at least 1) is also sent as the Retry-After header.
type RoomAgendaAdjustResponse = roomagenda4meetingus.AdjustWire

func roomAgenda(svc AgendaService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, w http.ResponseWriter, userID string, req RoomAgendaRequest) (any, error) {
		v, err := svc.Agenda(ctx, roomagenda4meetingus.Request{UserID: userID, Location: req.location(), ETag: req.ETag})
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
	return roomEndpointMax(svc, maxAgendaAdjustBody, func(ctx context.Context, w http.ResponseWriter, userID string, req RoomAgendaAdjustRequest) (any, error) {
		in := roomagenda4meetingus.AdjustRequest{UserID: userID, Location: req.location(), RequestID: req.RequestID,
			Kind: roomagenda4meetingus.Kind(req.Kind), Vote: req.Vote, BasedOnVersion: req.BasedOnVersion, Order: req.Order}
		if req.BasedOnSlot != nil {
			in.BasedOnSlot = &roomagenda4meetingus.SlotRef{ID: req.BasedOnSlot.ID, Attempt: req.BasedOnSlot.Attempt}
		}
		if req.RequestedAt != nil {
			in.RequestedAt = *req.RequestedAt
		}
		res, err := svc.Adjust(ctx, in)
		if err != nil {
			return nil, err
		}
		out := res.Wire()
		if out.RetryAfter != nil {
			retryAfter(w, res.RetryAfter)
		}
		return out, nil
	})
}
