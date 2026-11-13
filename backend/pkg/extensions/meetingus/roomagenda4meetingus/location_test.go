package roomagenda4meetingus

// Follow-up A4 (2026-11-13): the agenda entry points that take a Location
// never panic, whatever the ids.

import (
	"math/rand"
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func TestEntryPointsNeverPanic(t *testing.T) {
	e := newEnv(t)
	r := rand.New(rand.NewSource(45))
	alphabet := []rune("abcxyzXYZ0189_-~./ é\x00")
	pick := func(good string) string {
		if r.Intn(3) == 0 {
			return good
		}
		b := make([]rune, r.Intn(40))
		for i := range b {
			b[i] = alphabet[r.Intn(len(alphabet))]
		}
		return string(b)
	}
	for range 2000 {
		l := room4meetingus.Location{Product: coretypes.ExtID(pick(string(product))), SpaceID: coretypes.SpaceID(pick(string(space))),
			MeetingID: pick(meetingID)}
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("panic for %+v: %v", l, p)
				}
			}()
			_, _ = e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: l})
			_, _ = e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: l, RequestID: "request-0000000001", Kind: KindSkip})
		}()
	}
}
