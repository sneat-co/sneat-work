package api4retrospectus

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRegisterHttpRoutes(t *testing.T) {
	routes := make(map[string]bool)
	handle := func(method, path string, handler http.HandlerFunc) {
		routes[method+":"+path] = true
	}
	RegisterHttpRoutes(handle)

	expectedRoutes := []string{
		"POST:/v0/retrospective/toggle_meeting_timer",
		"POST:/v0/retrospective/toggle_member_timer",
		"POST:/v0/retrospective/start_retrospective",
		"POST:/v0/retrospective/start_retro_review",
		"POST:/v0/retrospective/vote_item",
		"POST:/v0/retrospective/add_retro_item",
		"POST:/v0/retrospective/delete_retro_item",
		"POST:/v0/retrospective/move_retro_item",
		"POST:/v0/retrospective/fix_counts",
	}

	for _, route := range expectedRoutes {
		assert.True(t, routes[route], "Route %s should be registered", route)
	}
}
