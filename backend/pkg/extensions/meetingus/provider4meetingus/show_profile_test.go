package provider4meetingus

import (
	"testing"
	"time"
)

// A show room holds at most 30 connections: 10 for the host, the caller on
// air and backstage (askstage spec show-length-limit, REQ room-size) plus 20
// view-only viewers (askstage spec video-without-stream); a group room keeps
// 12.
func TestShowProfile(t *testing.T) {
	if MaxShowConnections != 30 || MaxShowStaffConnections != 10 || MaxShowViewerConnections != 20 ||
		MaxGroupConnections != 12 || MaxRoomConnections != 30 {
		t.Fatal(MaxShowConnections, MaxGroupConnections, MaxRoomConnections)
	}
	exp := time.Unix(1_800_000_000, 0)
	s := ShowProfile(exp)
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	want := GroupProfile(exp)
	want.MaxConnections = MaxShowConnections
	if !s.Equal(want) || s.Equal(GroupProfile(exp)) {
		t.Fatalf("%+v", s)
	}
}

// A per-room cap only ever lowers a profile.
func TestWithMaxConnections(t *testing.T) {
	exp := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		base RoomProfile
		n    int
		want int
	}{
		{ShowProfile(exp), 0, MaxShowConnections},
		{ShowProfile(exp), -1, MaxShowConnections},
		{ShowProfile(exp), 6, 6},
		{ShowProfile(exp), 1, 1},
		{ShowProfile(exp), MaxShowConnections, MaxShowConnections},
		{ShowProfile(exp), MaxShowConnections + 1, MaxShowConnections},
		{GroupProfile(exp), 6, 6},
		{GroupProfile(exp), 20, MaxGroupConnections},
	} {
		got := tc.base.WithMaxConnections(tc.n)
		want := tc.base
		want.MaxConnections = tc.want
		if !got.Equal(want) || got.Validate() != nil {
			t.Errorf("%d of %d: %+v", tc.n, tc.base.MaxConnections, got)
		}
	}
}
