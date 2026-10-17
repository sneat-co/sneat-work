package api4meetingus

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/stretchr/testify/assert"
)

type mockUser struct {
	facade.UserContext
	userID string
}

func (m mockUser) GetUserID() string {
	return m.userID
}

type mockContextWithUser struct {
	facade.ContextWithUser
	ctx  context.Context
	user facade.UserContext
}

func (m mockContextWithUser) User() facade.UserContext {
	return m.user
}

func (m mockContextWithUser) Value(key any) any {
	return m.ctx.Value(key)
}

func setupMockVerify(t *testing.T) {
	oldVerify := apicore.VerifyRequestAndCreateUserContext
	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		return mockContextWithUser{
			ctx:  t.Context(),
			user: mockUser{userID: "u1"},
		}, nil
	}
	t.Cleanup(func() {
		apicore.VerifyRequestAndCreateUserContext = oldVerify
	})
}

func TestToggleMeetingTimer(t *testing.T) {
	setupMockVerify(t)

	oldToggleTimer := toggleTimer
	t.Cleanup(func() { toggleTimer = oldToggleTimer })

	params := facade4meetingus.Params{
		RecordFactory: nil,
		BeforeSafe:    nil,
	}

	validTimer := &dbo4meetingus.Timer{
		Status: dbo4meetingus.TimerStatusActive,
		By:     dbmodels.ByUser{UID: "u1"},
		At:     time.Now(),
	}

	t.Run("success", func(t *testing.T) {
		toggleTimer = func(ctx facade.ContextWithUser, params facade4meetingus.ToggleParams) (response facade4meetingus.ToggleTimerResponse, err error) {
			return facade4meetingus.ToggleTimerResponse{
				Timer:   validTimer,
				Message: "started",
			}, nil
		}

		handler := ToggleMeetingTimer(params)
		req := httptest.NewRequest(http.MethodPost, "/toggle_timer", bytes.NewReader([]byte(`{"spaceID":"s1","meetingID":"m1","operation":"start"}`)))
		w := httptest.NewRecorder()

		handler(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("auth_failure", func(t *testing.T) {
		oldVerify := apicore.VerifyRequestAndCreateUserContext
		apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
			w.WriteHeader(http.StatusUnauthorized)
			return nil, errors.New("unauthorized")
		}
		defer func() { apicore.VerifyRequestAndCreateUserContext = oldVerify }()

		handler := ToggleMeetingTimer(params)
		req := httptest.NewRequest(http.MethodPost, "/toggle_timer", bytes.NewReader([]byte(`{}`)))
		w := httptest.NewRecorder()

		handler(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("decode_error", func(t *testing.T) {
		handler := ToggleMeetingTimer(params)
		req := httptest.NewRequest(http.MethodPost, "/toggle_timer", bytes.NewReader([]byte(`invalid-json`)))
		w := httptest.NewRecorder()

		handler(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("toggle_timer_error", func(t *testing.T) {
		toggleTimer = func(ctx facade.ContextWithUser, params facade4meetingus.ToggleParams) (response facade4meetingus.ToggleTimerResponse, err error) {
			return facade4meetingus.ToggleTimerResponse{}, errors.New("toggle failed")
		}

		handler := ToggleMeetingTimer(params)
		req := httptest.NewRequest(http.MethodPost, "/toggle_timer", bytes.NewReader([]byte(`{"spaceID":"s1","meetingID":"m1","operation":"start"}`)))
		w := httptest.NewRecorder()

		handler(w, req)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("invalid_response", func(t *testing.T) {
		toggleTimer = func(ctx facade.ContextWithUser, params facade4meetingus.ToggleParams) (response facade4meetingus.ToggleTimerResponse, err error) {
			return facade4meetingus.ToggleTimerResponse{
				Timer: &dbo4meetingus.Timer{
					Status: "invalid-status",
					By:     dbmodels.ByUser{UID: "u1"},
				},
			}, nil
		}

		handler := ToggleMeetingTimer(params)
		req := httptest.NewRequest(http.MethodPost, "/toggle_timer", bytes.NewReader([]byte(`{"spaceID":"s1","meetingID":"m1","operation":"start"}`)))
		w := httptest.NewRecorder()

		handler(w, req)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestToggleMemberTimer(t *testing.T) {
	setupMockVerify(t)

	oldToggleTimer := toggleTimer
	t.Cleanup(func() { toggleTimer = oldToggleTimer })

	params := facade4meetingus.Params{
		RecordFactory: nil,
		BeforeSafe:    nil,
	}

	validTimer := &dbo4meetingus.Timer{
		Status: dbo4meetingus.TimerStatusActive,
		By:     dbmodels.ByUser{UID: "u1"},
		At:     time.Now(),
	}

	t.Run("missing_member", func(t *testing.T) {
		handler := ToggleMemberTimer(params)
		req := httptest.NewRequest(http.MethodPost, "/toggle_member_timer", bytes.NewReader([]byte(`{"spaceID":"s1","meetingID":"m1","operation":"start"}`)))
		w := httptest.NewRecorder()

		handler(w, req)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("valid_member", func(t *testing.T) {
		toggleTimer = func(ctx facade.ContextWithUser, params facade4meetingus.ToggleParams) (response facade4meetingus.ToggleTimerResponse, err error) {
			return facade4meetingus.ToggleTimerResponse{
				Timer:   validTimer,
				Message: "started",
			}, nil
		}

		handler := ToggleMemberTimer(params)
		req := httptest.NewRequest(http.MethodPost, "/toggle_member_timer", bytes.NewReader([]byte(`{"spaceID":"s1","meetingID":"m1","operation":"start","members":"member1"}`)))
		w := httptest.NewRecorder()

		handler(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
	})
}
