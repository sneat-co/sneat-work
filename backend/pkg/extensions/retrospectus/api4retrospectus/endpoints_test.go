package api4retrospectus

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/facade4retrospectus"
	"github.com/stretchr/testify/assert"
)

func TestEndpoints_AuthFailure(t *testing.T) {
	origVerify := verifyRequest
	t.Cleanup(func() { verifyRequest = origVerify })

	verifyRequest = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		w.WriteHeader(http.StatusUnauthorized)
		return nil, errors.New("unauthorized")
	}

	handlers := []struct {
		name    string
		handler http.HandlerFunc
		path    string
	}{
		{"add_retro_item", httpPostAddRetroItem, "/v0/retrospective/add_retro_item"},
		{"delete_retro_item", httpPostDeleteRetroItem, "/v0/retrospective/delete_retro_item"},
		{"fix_counts", httpPostFixCounts, "/v0/retrospective/fix_counts"},
		{"move_retro_item", httpPostMoveRetroItem, "/v0/retrospective/move_retro_item"},
		{"start_retro_review", httpPostStartRetroReview, "/v0/retrospective/start_retro_review"},
		{"start_retrospective", httpPostStartRetrospective, "/v0/retrospective/start_retrospective"},
		{"vote_item", httpPostVoteItem, "/v0/retrospective/vote_item"},
	}

	for _, h := range handlers {
		t.Run(h.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, h.path, bytes.NewBufferString("{}"))
			h.handler(w, r)
			assert.Equal(t, http.StatusUnauthorized, w.Code)
		})
	}
}

func TestEndpoints_DecodeError(t *testing.T) {
	origVerify := verifyRequest
	t.Cleanup(func() { verifyRequest = origVerify })

	verifyRequest = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), "u1"), nil
	}

	handlers := []struct {
		name    string
		handler http.HandlerFunc
		path    string
	}{
		{"add_retro_item", httpPostAddRetroItem, "/v0/retrospective/add_retro_item"},
		{"delete_retro_item", httpPostDeleteRetroItem, "/v0/retrospective/delete_retro_item"},
		{"fix_counts", httpPostFixCounts, "/v0/retrospective/fix_counts"},
		{"move_retro_item", httpPostMoveRetroItem, "/v0/retrospective/move_retro_item"},
		{"start_retro_review", httpPostStartRetroReview, "/v0/retrospective/start_retro_review"},
		{"start_retrospective", httpPostStartRetrospective, "/v0/retrospective/start_retrospective"},
		{"vote_item", httpPostVoteItem, "/v0/retrospective/vote_item"},
	}

	for _, h := range handlers {
		t.Run(h.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, h.path, bytes.NewBufferString("{invalid json"))
			h.handler(w, r)
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

func TestEndpoints_Success(t *testing.T) {
	origVerify := verifyRequest
	origAdd := addRetroItem
	origDelete := deleteRetroItem
	origFix := fixCounts
	origMove := moveRetroItem
	origStartReview := startRetroReview
	origStartRetro := startRetrospective
	origVote := voteItem

	t.Cleanup(func() {
		verifyRequest = origVerify
		addRetroItem = origAdd
		deleteRetroItem = origDelete
		fixCounts = origFix
		moveRetroItem = origMove
		startRetroReview = origStartReview
		startRetrospective = origStartRetro
		voteItem = origVote
	})

	verifyRequest = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), "u1"), nil
	}

	t.Run("delete_retro_item", func(t *testing.T) {
		called := false
		deleteRetroItem = func(ctx facade.ContextWithUser, request facade4retrospectus.RetroItemRequest) error {
			called = true
			return nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/retrospective/delete_retro_item", bytes.NewBufferString(`{"spaceID":"s1","meetingID":"m1","type":"good","item":"i1"}`))
		r.Header.Set("Content-Type", "application/json")
		httpPostDeleteRetroItem(w, r)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.True(t, called)
	})

	t.Run("fix_counts", func(t *testing.T) {
		called := false
		fixCounts = func(ctx facade.ContextWithUser, request facade4retrospectus.FixCountsRequest) error {
			called = true
			return nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/retrospective/fix_counts", bytes.NewBufferString(`{"spaceID":"s1","meetingID":"m1"}`))
		r.Header.Set("Content-Type", "application/json")
		httpPostFixCounts(w, r)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.True(t, called)
	})

	t.Run("move_retro_item", func(t *testing.T) {
		called := false
		moveRetroItem = func(ctx facade.ContextWithUser, request facade4retrospectus.MoveRetroItemRequest) error {
			called = true
			return nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/retrospective/move_retro_item", bytes.NewBufferString(`{"spaceID":"s1","meetingID":"m1","item":"i1","from":{"type":"good","parent":"p1","index":1},"to":{"type":"bad","parent":"p1","index":2}}`))
		r.Header.Set("Content-Type", "application/json")
		httpPostMoveRetroItem(w, r)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.True(t, called)
	})

	t.Run("start_retro_review", func(t *testing.T) {
		called := false
		startRetroReview = func(ctx facade.ContextWithUser, request facade4retrospectus.RetroRequest) (facade4retrospectus.RetrospectiveResponse, error) {
			called = true
			return facade4retrospectus.RetrospectiveResponse{}, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/retrospective/start_retro_review", bytes.NewBufferString(`{"spaceID":"s1","meetingID":"m1"}`))
		r.Header.Set("Content-Type", "application/json")
		httpPostStartRetroReview(w, r)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.True(t, called)
	})

	t.Run("start_retrospective_new", func(t *testing.T) {
		called := false
		startRetrospective = func(ctx facade.ContextWithUser, request facade4retrospectus.StartRetrospectiveRequest) (*facade4retrospectus.RetrospectiveResponse, bool, error) {
			called = true
			return &facade4retrospectus.RetrospectiveResponse{}, true, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/retrospective/start_retrospective", bytes.NewBufferString(`{"spaceID":"s1","meetingID":"m1","durationsInMinutes":{"feedback":5,"review":10}}`))
		r.Header.Set("Content-Type", "application/json")
		httpPostStartRetrospective(w, r)
		assert.Equal(t, http.StatusCreated, w.Code)
		assert.True(t, called)
	})

	t.Run("start_retrospective_existing", func(t *testing.T) {
		called := false
		startRetrospective = func(ctx facade.ContextWithUser, request facade4retrospectus.StartRetrospectiveRequest) (*facade4retrospectus.RetrospectiveResponse, bool, error) {
			called = true
			return &facade4retrospectus.RetrospectiveResponse{}, false, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/retrospective/start_retrospective", bytes.NewBufferString(`{"spaceID":"s1","meetingID":"m1","durationsInMinutes":{"feedback":5,"review":10}}`))
		r.Header.Set("Content-Type", "application/json")
		httpPostStartRetrospective(w, r)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.True(t, called)
	})

	t.Run("vote_item", func(t *testing.T) {
		called := false
		voteItem = func(ctx facade.ContextWithUser, request facade4retrospectus.VoteItemRequest) error {
			called = true
			return nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/retrospective/vote_item", bytes.NewBufferString(`{"spaceID":"s1","meetingID":"m1","type":"good","points":1}`))
		r.Header.Set("Content-Type", "application/json")
		httpPostVoteItem(w, r)
		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.True(t, called)
	})
}
