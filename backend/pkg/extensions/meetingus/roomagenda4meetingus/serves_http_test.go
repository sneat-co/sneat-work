package roomagenda4meetingus

import "testing"

func TestServesHTTPDelegatesToTheRoom(t *testing.T) {
	e := newEnv(t)
	if !e.ag.ServesHTTP("other") {
		t.Fatal("an unbound product is the room's own not_found")
	}
}
