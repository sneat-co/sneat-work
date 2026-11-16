package api4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomconsent4meetingus"
	"github.com/strongo/validation"
)

// Room endpoint paths. They are mounted only by meetingus.ModuleWithRoom.
const (
	RoomEnterPath       = "/v0/meetingus/room_enter"
	RoomEnterStatusPath = "/v0/meetingus/room_enter_status"
	RoomStatePath       = "/v0/meetingus/room_state"
)

// ProductGuard tells the endpoints whether a product is served over HTTP
// (room4meetingus.ProductBinding.InProcessOnly). Every service the
// endpoints use is one, so a new endpoint cannot forget it.
type ProductGuard interface {
	ServesHTTP(product coretypes.ExtID) bool
}

// RoomService is the room core used by the endpoints (*room4meetingus.Service).
type RoomService interface {
	ProductGuard
	Enter(ctx context.Context, req room4meetingus.EnterRequest) (room4meetingus.EnterResult, error)
	Status(ctx context.Context, req room4meetingus.StatusRequest) (room4meetingus.StatusResult, error)
	State(ctx context.Context, req room4meetingus.StateRequest) (room4meetingus.StateResult, error)
}

// RegisterRoomRoutes mounts the three room endpoints.
func RegisterRoomRoutes(handle extension.HTTPHandleFunc, svc RoomService) {
	handle(http.MethodPost, RoomEnterPath, roomEnter(svc))
	handle(http.MethodPost, RoomEnterStatusPath, roomEnterStatus(svc))
	handle(http.MethodPost, RoomStatePath, roomState(svc))
}

// RoomRequest names a room. The space is the client's lookup hint only: the
// product authority decides from its own records.
type RoomRequest struct {
	Product   string `json:"product"`
	SpaceID   string `json:"spaceID"`
	MeetingID string `json:"meetingID"`
}

// Validate checks required fields (the room core validates their shape).
func (r RoomRequest) Validate() error {
	for name, v := range map[string]string{"product": r.Product, "spaceID": r.SpaceID, "meetingID": r.MeetingID} {
		if strings.TrimSpace(v) == "" {
			return validation.NewErrRecordIsMissingRequiredField(name)
		}
	}
	return nil
}

// roomRequest gives the endpoints the embedded RoomRequest of any request.
func (r *RoomRequest) roomRequest() *RoomRequest { return r }

func (r RoomRequest) location() room4meetingus.Location {
	return room4meetingus.Location{Product: coretypes.ExtID(r.Product), SpaceID: coretypes.SpaceID(r.SpaceID), MeetingID: r.MeetingID}
}

// RoomEnterRequest is the room_enter body.
type RoomEnterRequest struct {
	RoomRequest
	RequestID string `json:"requestID"`
	Role      string `json:"role"`
}

// Validate checks required fields.
func (r RoomEnterRequest) Validate() error {
	if r.RequestID == "" {
		return validation.NewErrRecordIsMissingRequiredField("requestID")
	}
	if r.Role == "" {
		return validation.NewErrRecordIsMissingRequiredField("role")
	}
	return r.RoomRequest.Validate()
}

// RoomEnterStatusRequest is the room_enter_status body.
type RoomEnterStatusRequest struct {
	RoomRequest
	RequestID string `json:"requestID"`
}

// Validate checks required fields.
func (r RoomEnterStatusRequest) Validate() error {
	if r.RequestID == "" {
		return validation.NewErrRecordIsMissingRequiredField("requestID")
	}
	return r.RoomRequest.Validate()
}

func instant(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// RoomEnterResponse is the room_enter body. Token is revealed ONLY by
// MarshalJSON into this no-store response; fmt and logs see it redacted.
type RoomEnterResponse struct {
	Outcome        string       `json:"outcome"`
	Attempt        string       `json:"attempt,omitempty"`
	Admission      string       `json:"admission,omitempty"`
	Reason         string       `json:"reason,omitempty"`
	Class          string       `json:"class,omitempty"`
	Token          p.Credential `json:"-"`
	RoomURL        string       `json:"roomURL,omitempty"`
	TokenExpiresAt *time.Time   `json:"tokenExpiresAt,omitempty"`
	OpensAt        *time.Time   `json:"opensAt,omitempty"`
	StartsAt       *time.Time   `json:"startsAt,omitempty"`
	ClosesAt       *time.Time   `json:"closesAt,omitempty"`
	// RetryAfter is set (whole seconds, at least 1) for a retry-class refusal
	// (rate_limited); the same value is sent as the Retry-After header.
	RetryAfter *int64 `json:"retryAfter,omitempty"`
}

// MarshalJSON reveals the token into the response body and nowhere else.
func (r RoomEnterResponse) MarshalJSON() ([]byte, error) {
	type wire RoomEnterResponse
	return json.Marshal(struct {
		wire
		Token string `json:"token,omitempty"`
	}{wire(r), r.Token.Reveal()})
}

// RoomEnterStatusResponse is the room_enter_status body.
type RoomEnterStatusResponse struct {
	Attempt   string     `json:"attempt,omitempty"`
	Admission string     `json:"admission,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Class     string     `json:"class,omitempty"`
	OpensAt   *time.Time `json:"opensAt,omitempty"`
}

// RoomStateResponse is the room_state body.
type RoomStateResponse struct {
	Reason        string     `json:"reason,omitempty"`
	Class         string     `json:"class,omitempty"`
	OpensAt       *time.Time `json:"opensAt,omitempty"`
	StartsAt      *time.Time `json:"startsAt,omitempty"`
	ClosesAt      *time.Time `json:"closesAt,omitempty"`
	Open          bool       `json:"open"`
	Present       int        `json:"present"`
	PresenceKnown bool       `json:"presenceKnown"`
	Label         string     `json:"label"`
	// State is the room lifecycle (F11, additive): not_open, open, closing,
	// closed, cancelled, moved; omitted when the person is refused before the
	// room is considered (e.g. not_found).
	State string `json:"state,omitempty"`
	// EndsAt is the scheduled end; between it and closesAt only reconnects
	// enter (the informal extension).
	EndsAt *time.Time `json:"endsAt,omitempty"`
	// RetryAfter is whole seconds until the room opens (not_open, moved).
	RetryAfter int64 `json:"retryAfter,omitempty"`
}

// noStore marks every room response (including errors) uncacheable; it must
// run before anything writes the status line.
func noStore(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store, max-age=0")
	h.Set("Pragma", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v) // only fixed, always-encodable response types
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// maxRoomBody bounds a room request body (every field is short).
const maxRoomBody = 4 << 10

// retryAfter sets the Retry-After header to d in whole seconds (rounded up,
// at least 1) and returns that value.
func retryAfter(w http.ResponseWriter, d time.Duration) int64 {
	secs := max(int64(math.Ceil(d.Seconds())), 1)
	w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
	return secs
}

// NotPersistedRetry is the Retry-After of a not_persisted refusal or
// withdrawal: the client retries the same body until it is stored.
const NotPersistedRetry = 2 * time.Second

// writeError writes a fixed, secret-free error body.
func writeError(w http.ResponseWriter, err error) {
	var rl *room4meetingus.RateLimitedError
	switch {
	case errors.Is(err, consent.ErrBlockingNotPersisted):
		// a refusal or withdrawal was NOT stored: the client must keep
		// retrying it; held says the room blocks recording with the person
		// in the meeting meanwhile
		var np *roomconsent4meetingus.NotPersistedError
		held := errors.As(err, &np) && np.Held
		retryAfter(w, NotPersistedRetry)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "not_persisted", "held": held})
	case errors.Is(err, room4meetingus.ErrInvalidRequest):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
	case errors.As(err, &rl):
		retryAfter(w, rl.RetryAfter)
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
	default:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "service_unavailable"})
	}
}

// roomEndpoint authenticates, decodes and validates req, then calls do with the user id.
func roomEndpoint[R any, PR interface {
	*R
	Validate() error
	roomRequest() *RoomRequest
}](g ProductGuard, do func(ctx context.Context, w http.ResponseWriter, userID string, req R) (any, error)) http.HandlerFunc {
	return roomEndpointMax[R, PR](g, maxRoomBody, do)
}

// roomEndpointMax is roomEndpoint with a body bound of limit bytes.
func roomEndpointMax[R any, PR interface {
	*R
	Validate() error
	roomRequest() *RoomRequest
}](g ProductGuard, limit int64, do func(ctx context.Context, w http.ResponseWriter, userID string, req R) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
		if err != nil {
			return // apicore wrote the authentication failure (its own body, not this package's)
		}
		// decoded here, not by apicore, so every malformed body gets the same fixed answer
		var req R
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
		if err = dec.Decode(PR(&req)); err != nil || dec.More() {
			writeError(w, room4meetingus.ErrInvalidRequest)
			return
		}
		if err = PR(&req).Validate(); err != nil {
			writeError(w, room4meetingus.ErrInvalidRequest)
			return
		}
		if rr := PR(&req).roomRequest(); !g.ServesHTTP(coretypes.ExtID(rr.Product)) {
			rr.Product = string(room4meetingus.UnservedProduct) // answered exactly as an unknown product
		}
		res, err := do(ctx, w, ctx.User().GetUserID(), req)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}

func roomEnter(svc RoomService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, w http.ResponseWriter, userID string, req RoomEnterRequest) (any, error) {
		res, err := svc.Enter(ctx, room4meetingus.EnterRequest{UserID: userID, Location: req.location(), RequestID: req.RequestID, Role: c.Role(req.Role)})
		if err != nil {
			return nil, err
		}
		out := RoomEnterResponse{Outcome: string(res.Outcome), Attempt: string(res.Attempt), Admission: string(res.Admission),
			Reason: string(res.Reason), Class: string(res.Class), OpensAt: instant(res.OpensAt)}
		if res.Outcome == room4meetingus.OutcomeAdmitted {
			out.Token, out.RoomURL, out.TokenExpiresAt = res.Credential, res.RoomURL, instant(res.CredentialExpiresAt)
			out.StartsAt, out.ClosesAt = instant(res.StartsAt), instant(res.ClosesAt)
		}
		if res.Outcome == room4meetingus.OutcomeRefused && res.Class == c.ClassRetry {
			secs := retryAfter(w, res.RetryAfter)
			out.RetryAfter = &secs
		}
		return out, nil
	})
}

func roomEnterStatus(svc RoomService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, _ http.ResponseWriter, userID string, req RoomEnterStatusRequest) (any, error) {
		res, err := svc.Status(ctx, room4meetingus.StatusRequest{UserID: userID, Location: req.location(), RequestID: req.RequestID})
		if err != nil {
			return nil, err
		}
		return RoomEnterStatusResponse{Attempt: string(res.Attempt), Admission: string(res.Admission), Reason: string(res.Reason),
			Class: string(res.Class), OpensAt: instant(res.OpensAt)}, nil
	})
}

func roomState(svc RoomService) http.HandlerFunc {
	return roomEndpoint(svc, func(ctx context.Context, _ http.ResponseWriter, userID string, req RoomRequest) (any, error) {
		res, err := svc.State(ctx, room4meetingus.StateRequest{UserID: userID, Location: req.location()})
		if err != nil {
			return nil, err
		}
		out := RoomStateResponse{Reason: string(res.Reason), Class: string(res.Class), OpensAt: instant(res.OpensAt),
			StartsAt: instant(res.StartsAt), ClosesAt: instant(res.ClosesAt), Open: res.Open, Present: res.Present,
			PresenceKnown: res.PresenceKnown, Label: string(res.Label), State: string(res.Lifecycle), EndsAt: instant(res.EndsAt)}
		if res.RetryAfter > 0 {
			out.RetryAfter = max(int64(math.Ceil(res.RetryAfter.Seconds())), 1)
		}
		return out, nil
	})
}
