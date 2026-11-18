package provider4meetingus

import (
	"testing"
	"time"
)

// A show room holds at most 10 connections (askstage spec show-length-limit,
// REQ room-size: the host, the caller on air and backstage); a group room
// keeps 12.
func TestShowProfile(t *testing.T) {
	if MaxShowConnections != 10 || MaxGroupConnections != 12 {
		t.Fatal(MaxShowConnections, MaxGroupConnections)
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
