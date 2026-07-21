package dbo4retrospectus

import (
	"testing"
)

func TestNewSpaceRetrospectiveKey(t *testing.T) {
	key := NewSpaceRetrospectiveKey("space1", "2024-01-02")
	// Canonical path — a regression guard against accidental global renames
	// (this key was once botched into "api4meetingus" while the record factory said "meetings").
	const expected = "spaces/space1/ext/retrospectus/meetings/2024-01-02"
	if path := key.String(); path != expected {
		t.Errorf("NewSpaceRetrospectiveKey() path = %q, want %q", path, expected)
	}
}

func TestNewUserRetrospectiveKey(t *testing.T) {
	key := NewUserRetrospectiveKey("user1", "space1")
	const expected = "users/user1/retrospectives/space1"
	if path := key.String(); path != expected {
		t.Errorf("NewUserRetrospectiveKey() path = %q, want %q", path, expected)
	}
}
