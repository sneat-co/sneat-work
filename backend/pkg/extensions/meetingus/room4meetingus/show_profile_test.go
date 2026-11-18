package room4meetingus

import (
	"errors"
	"testing"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func withRoomKind(k RoomKind) Option {
	return func(cf *config) {
		b := cf.products[product]
		b.Room = k
		cf.products[product] = b
	}
}

func TestRoomKindValidate(t *testing.T) {
	for _, k := range []RoomKind{RoomGroup, RoomShow} {
		if err := k.Validate(); err != nil {
			t.Error(k, err)
		}
	}
	if err := RoomKind("webinar").Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
	if RoomGroup.MaxConnections() != p.MaxGroupConnections || RoomShow.MaxConnections() != p.MaxShowConnections {
		t.Fatal("max connections")
	}
}

// The provider room is created with the binding's profile: 12 for a group
// binding (CommittedMe, the default), 10 for a show binding.
func TestRoomProfileFollowsBinding(t *testing.T) {
	for _, tc := range []struct {
		kind RoomKind
		want int
	}{{RoomGroup, p.MaxGroupConnections}, {RoomShow, p.MaxShowConnections}} {
		e := newEnv(t, withRoomKind(tc.kind))
		e.clk.Set(tStart)
		e.mustAdmit("u1", 1)
		room, err := e.tr.Transport.GetRoom(e.ctx, e.gate(e.currentEpoch()).RoomName)
		if err != nil || room.Profile.MaxConnections != tc.want {
			t.Fatalf("%q: %+v %v", tc.kind, room.Profile, err)
		}
	}
}

func TestConfigRefusesUnknownRoomKind(t *testing.T) {
	if _, err := New(append(validOpts(), withRoomKind("webinar"))...); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
}
