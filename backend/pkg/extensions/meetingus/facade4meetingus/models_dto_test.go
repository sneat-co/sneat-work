package facade4meetingus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/stretchr/testify/assert"
)

func TestToggleTimerResponse_Validate(t *testing.T) {
	validTimer := func() *dbo4meetingus.Timer {
		return &dbo4meetingus.Timer{
			Status: dbo4meetingus.TimerStatusActive,
			By:     dbmodels.ByUser{UID: "user1"},
			At:     time.Now(),
		}
	}
	tests := []struct {
		name    string
		timer   *dbo4meetingus.Timer
		wantErr bool
	}{
		{name: "valid_active", timer: validTimer(), wantErr: false},
		{name: "missing_status", timer: &dbo4meetingus.Timer{By: dbmodels.ByUser{UID: "user1"}, At: time.Now()}, wantErr: true},
		{name: "unknown_status", timer: &dbo4meetingus.Timer{Status: "bogus", By: dbmodels.ByUser{UID: "user1"}, At: time.Now()}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := ToggleTimerResponse{Timer: tt.timer}
			err := resp.Validate()
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		req     Request
		wantErr bool
	}{
		{name: "valid", req: Request{MeetingID: "m1", SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"}}, wantErr: false},
		{name: "missing_space", req: Request{MeetingID: "m1"}, wantErr: true},
		{name: "missing_meeting", req: Request{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.req.Validate()
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestToggleTimerRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		req     ToggleTimerRequest
		wantErr bool
	}{
		{name: "valid", req: ToggleTimerRequest{Operation: "start", Request: Request{MeetingID: "m1", SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"}}}, wantErr: false},
		{name: "missing_operation", req: ToggleTimerRequest{Request: Request{MeetingID: "m1", SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"}}}, wantErr: true},
		{name: "invalid_request", req: ToggleTimerRequest{Operation: "start", Request: Request{MeetingID: "m1"}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.req.Validate()
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
