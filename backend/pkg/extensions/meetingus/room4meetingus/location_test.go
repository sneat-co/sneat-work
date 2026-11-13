package room4meetingus

// Follow-up A4 (2026-11-13): Location.Valid rejects every id for which a
// key builder panics, and no exported entry point that takes a Location
// panics on any input.

import (
	"context"
	"math/rand"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// panics reports whether f panics.
func panics(f func()) (p bool) {
	defer func() { p = recover() != nil }()
	f()
	return false
}

// buildKeys builds every key the room derives from a Location.
func buildKeys(l Location) {
	RoomKey(l)
	EpochKey(l, 1)
	AdmissionKey(l, 1, "adm-1")
	CredentialLogKey(l, 1, "adm-1")
	ConnectionsKey(l, 1, "alias-1")
	dbo4spaceus.NewSpaceModuleItemKey(l.SpaceID, const4meetingus.ExtensionID, "x", "y")
}

// randomLocation mixes good ids with random ones over an alphabet of what
// the id patterns accept and what a space key refuses.
func randomLocation(r *rand.Rand) Location {
	alphabet := []rune("abcxyzXYZ0189_-~./ éü\x00")
	randID := func() string {
		b := make([]rune, r.Intn(140))
		for i := range b {
			b[i] = alphabet[r.Intn(len(alphabet))]
		}
		return string(b)
	}
	pick := func(good string) string {
		if r.Intn(3) == 0 {
			return good
		}
		return randID()
	}
	return Location{Product: coretypes.ExtID(pick(string(product))), SpaceID: coretypes.SpaceID(pick(string(space))), MeetingID: pick(meetingID)}
}

func TestLocationValidRejectsPanickingIDs(t *testing.T) {
	for _, sp := range []string{"victim-space", "spot~a", "spot~a-b", "a b", "", strings.Repeat("a", 129)} {
		l := Location{Product: product, SpaceID: coretypes.SpaceID(sp), MeetingID: meetingID}
		if l.Valid() {
			t.Error("valid:", sp)
		}
	}
	r := rand.New(rand.NewSource(4))
	valid := 0
	for range 20000 {
		l := randomLocation(r)
		p := panics(func() { buildKeys(l) })
		if l.Valid() && p {
			t.Fatalf("valid but a key builder panics: %+v", l)
		}
		if l.Valid() {
			valid++
		}
	}
	if valid == 0 {
		t.Fatal("the generator never produced a valid location")
	}
}

// Every exported entry point that takes a Location, with random locations:
// no panic (an invalid one is ErrInvalidRequest or a uniform refusal).
func TestEntryPointsNeverPanic(t *testing.T) {
	e := newEnv(t)
	b, _ := e.svc.Product(product)
	r := rand.New(rand.NewSource(44))
	for i := range 3000 {
		l := randomLocation(r)
		uid := []string{"u1", "u-2", "U 3"}[i%3]
		if panics(func() {
			_, _ = e.svc.Enter(e.ctx, EnterRequest{UserID: uid, Location: l, RequestID: rid(i), Role: c.RoleParticipant})
			_, _ = e.svc.State(e.ctx, StateRequest{UserID: uid, Location: l})
			_, _ = e.svc.Status(e.ctx, StatusRequest{UserID: uid, Location: l, RequestID: rid(i)})
			_, _ = e.svc.RetireCredentials(e.ctx, l, 1)
			_ = e.svc.ro(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
				_, _, err := e.svc.AuthorizeMember(ctx, tx, b, uid, l, e.clk.Now())
				return err
			})
		}) {
			t.Fatalf("panic for %+v", l)
		}
	}
}
