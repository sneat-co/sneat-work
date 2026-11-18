package roomconsent4meetingus

import (
	"testing"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func TestServesHTTPDelegatesToTheRoom(t *testing.T) {
	if e := newEnv(t); !e.cs.ServesHTTP(product) {
		t.Fatal("a default binding is served")
	}
	e := newEnv(t, func(b *room4meetingus.ProductBinding) { b.InProcessOnly = true })
	if e.cs.ServesHTTP(product) {
		t.Fatal("an in-process-only binding is not served")
	}
}
