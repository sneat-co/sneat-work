package api4meetingus

import (
	"net/http"
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomagenda4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomconsent4meetingus"
)

// hiddenRoom is fakeRoom whose product "commitius" is in-process only.
type hiddenRoom struct{ fakeRoom }

func (*hiddenRoom) ServesHTTP(p coretypes.ExtID) bool { return p != "commitius" }

// A product not served over HTTP reaches the room as the unbound stand-in,
// so every generic endpoint answers exactly as for an unknown product: no
// answer tells it exists.
func TestHiddenProductReachesTheRoomAsUnknown(t *testing.T) {
	setupMockVerify(t)
	f := &hiddenRoom{}
	r := routes(f)
	if rec := call(t, r[RoomEnterPath], enterBody); rec.Code != http.StatusOK || f.gotE.Product != room4meetingus.UnservedProduct {
		t.Fatal(rec.Code, f.gotE.Product)
	}
	if call(t, r[RoomEnterStatusPath], enterBody); f.gotS.Product != room4meetingus.UnservedProduct {
		t.Fatal(f.gotS.Product)
	}
	if call(t, r[RoomStatePath], `{"product":"commitius","spaceID":"s1","meetingID":"m1"}`); f.gotT.Product != room4meetingus.UnservedProduct {
		t.Fatal(f.gotT.Product)
	}
	// a served product is passed through unchanged
	f2 := &fakeRoom{}
	call(t, routes(f2)[RoomEnterPath], enterBody)
	if f2.gotE.Product != "commitius" {
		t.Fatal(f2.gotE.Product)
	}
}

// The real services are guards (the interfaces require it).
var (
	_ RoomService           = (*room4meetingus.Service)(nil)
	_ AgendaService         = (*roomagenda4meetingus.Service)(nil)
	_ ConsentService        = (*roomconsent4meetingus.Service)(nil)
	_ ConsentMembersService = (*roomconsent4meetingus.Service)(nil)
)

// The test fakes serve every product.
func (*fakeRoom) ServesHTTP(coretypes.ExtID) bool    { return true }
func (*fakeAgenda) ServesHTTP(coretypes.ExtID) bool  { return true }
func (*fakeMembers) ServesHTTP(coretypes.ExtID) bool { return true }
func (*fakeConsent) ServesHTTP(coretypes.ExtID) bool { return true }
