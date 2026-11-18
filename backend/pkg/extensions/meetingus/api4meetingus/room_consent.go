package api4meetingus

import (
	"context"
	"net/http"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomconsent4meetingus"
	"github.com/strongo/validation"
)

// Consent endpoint paths (plan F24). They are mounted only by
// meetingus.ModuleWithRoom, when some product binding has a disclosure
// source. Wire table: roomconsent4meetingus/README.md.
const (
	RoomConsentPath        = "/v0/meetingus/room_consent"
	RoomConsentRequestPath = "/v0/meetingus/room_consent_request"
	RoomConsentAnswerPath  = "/v0/meetingus/room_consent_answer"
	// RoomConsentMembersPath is the policy-gated per-member status read
	// (follow-up A6), mounted only when some product binding sets
	// ConsentMemberStatusVisible.
	RoomConsentMembersPath = "/v0/meetingus/room_consent_members"
)

// ConsentMembersService is the per-member status core used by
// room_consent_members (*roomconsent4meetingus.Service).
type ConsentMembersService interface {
	ProductGuard
	Members(ctx context.Context, req roomconsent4meetingus.MembersRequest) (roomconsent4meetingus.MembersView, error)
}

// RegisterConsentMembersRoute mounts room_consent_members.
func RegisterConsentMembersRoute(handle extension.HTTPHandleFunc, svc ConsentMembersService) {
	handle(http.MethodPost, RoomConsentMembersPath, roomConsentMembers(svc))
}

// RoomConsentMembersRequest is the room_consent_members body. ETag is the
// etag of the list the client holds (when current, the answer is
// {"notModified":true}).
type RoomConsentMembersRequest struct {
	RoomRequest
	ETag string `json:"etag,omitempty"`
}

func roomConsentMembers(svc ConsentMembersService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, w http.ResponseWriter, userID string, req RoomConsentMembersRequest) (any, error) {
		v, err := svc.Members(ctx, roomconsent4meetingus.MembersRequest{UserID: userID, Location: req.location(), ETag: req.ETag})
		if err != nil {
			return nil, err
		}
		if v.ETag != "" {
			w.Header().Set("ETag", `"`+v.ETag+`"`)
		}
		return v, nil
	})
}

// ConsentService is the consent core used by the endpoints
// (*roomconsent4meetingus.Service).
type ConsentService interface {
	ProductGuard
	Consent(ctx context.Context, req roomconsent4meetingus.Request) (roomconsent4meetingus.View, error)
	Ask(ctx context.Context, req roomconsent4meetingus.AskRequest) (roomconsent4meetingus.AskResult, error)
	Answer(ctx context.Context, req roomconsent4meetingus.AnswerRequest) (roomconsent4meetingus.AnswerResult, error)
}

// RegisterConsentRoutes mounts room_consent, room_consent_request and room_consent_answer.
func RegisterConsentRoutes(handle extension.HTTPHandleFunc, svc ConsentService) {
	handle(http.MethodPost, RoomConsentPath, roomConsent(svc))
	handle(http.MethodPost, RoomConsentRequestPath, roomConsentRequest(svc))
	handle(http.MethodPost, RoomConsentAnswerPath, roomConsentAnswer(svc))
}

// RoomConsentRequest is the room_consent body. Locale is the language the
// viewer reads (empty: the disclosure's first); ETag the etag of the view
// the client holds (when current, the answer is {"notModified":true}).
type RoomConsentRequest struct {
	RoomRequest
	Locale string `json:"locale,omitempty"`
	ETag   string `json:"etag,omitempty"`
}

// RoomConsentAskRequest is the room_consent_request body: ask the room to
// agree to recording. RequestID is the client's idempotency key.
type RoomConsentAskRequest struct {
	RoomRequest
	RequestID string `json:"requestID"`
	Scope     string `json:"scope"`
	Locale    string `json:"locale,omitempty"`
}

// Validate checks required fields (the consent core validates their shape).
func (r RoomConsentAskRequest) Validate() error {
	if r.RequestID == "" {
		return validation.NewErrRecordIsMissingRequiredField("requestID")
	}
	if r.Scope == "" {
		return validation.NewErrRecordIsMissingRequiredField("scope")
	}
	return r.RoomRequest.Validate()
}

// ConsentDisclosureRef is the disclosure the viewer was shown, echoed
// unchanged from the view (the UI's IMeetingConsentDisclosureRef).
type ConsentDisclosureRef struct {
	WordingID string `json:"wordingId"`
	Locale    string `json:"locale"`
	Version   int    `json:"version"`
	Hash      string `json:"hash"`
	Kind      string `json:"kind"`
}

// ConsentOccurrenceRef is the view's occurrence, echoed unchanged.
type ConsentOccurrenceRef struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Start    string `json:"start"`
}

// RoomConsentAnswerRequest is the room_consent_answer body. RequestID is
// the open request's id (the view's request.requestId; a yes needs it);
// BasedOnSeq the view's basedOnSeq; Disclosure the disclosure of the
// prompt shown (the view's request.disclosure); Occurrence the view's
// occurrence (a yes_call needs it). A refusal or a withdrawal is accepted
// without them.
type RoomConsentAnswerRequest struct {
	RoomRequest
	RequestID  string               `json:"requestId,omitempty"`
	Choice     string               `json:"choice"`
	BasedOnSeq int                  `json:"basedOnSeq"`
	Disclosure ConsentDisclosureRef `json:"disclosure"`
	Occurrence ConsentOccurrenceRef `json:"occurrence"`
}

// Validate checks required fields.
func (r RoomConsentAnswerRequest) Validate() error {
	if r.Choice == "" {
		return validation.NewErrRecordIsMissingRequiredField("choice")
	}
	return r.RoomRequest.Validate()
}

func roomConsent(svc ConsentService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, w http.ResponseWriter, userID string, req RoomConsentRequest) (any, error) {
		v, err := svc.Consent(ctx, roomconsent4meetingus.Request{UserID: userID, Location: req.location(), Locale: req.Locale, ETag: req.ETag})
		if err != nil {
			return nil, err
		}
		if v.ETag != "" {
			w.Header().Set("ETag", `"`+v.ETag+`"`)
		}
		return v, nil
	})
}

func roomConsentRequest(svc ConsentService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, _ http.ResponseWriter, userID string, req RoomConsentAskRequest) (any, error) {
		return svc.Ask(ctx, roomconsent4meetingus.AskRequest{UserID: userID, Location: req.location(), RequestID: req.RequestID,
			Scope: roomconsent4meetingus.Scope(req.Scope), Locale: req.Locale})
	})
}

func roomConsentAnswer(svc ConsentService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, _ http.ResponseWriter, userID string, req RoomConsentAnswerRequest) (any, error) {
		d := req.Disclosure
		return svc.Answer(ctx, roomconsent4meetingus.AnswerRequest{UserID: userID, Location: req.location(), RequestID: req.RequestID,
			Choice: roomconsent4meetingus.Choice(req.Choice), WordingID: d.WordingID, Locale: d.Locale, Version: d.Version, Hash: d.Hash,
			Kind: d.Kind, BasedOnSeq: req.BasedOnSeq, OccurrenceID: req.Occurrence.ID, OccurrenceRevision: req.Occurrence.Revision,
			OccurrenceStart: req.Occurrence.Start})
	})
}
