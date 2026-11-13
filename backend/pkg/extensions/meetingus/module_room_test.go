package meetingus

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/api4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

type factory struct{}

func (factory) ExtensionID() coretypes.ExtID                 { return "commitius" }
func (factory) NewRecordData() dbo4meetingus.MeetingInstance { return &dbo4meetingus.Meeting{} }

type noTransport struct{ p.Transport }

type recovery struct{}

func (recovery) RecoverIntent(context.Context, room4meetingus.IntentFailure) error { return nil }

func paths(m extension.Config) []string {
	var out []string
	m.Register(extension.NewModuleRegistrationArgs(func(method, path string, _ http.HandlerFunc) {
		out = append(out, method+" "+path)
	}, nil))
	sort.Strings(out)
	return out
}

func TestModuleMountsNoRoomEndpoint(t *testing.T) {
	if got := paths(Module()); len(got) != 1 || got[0] != "POST /meetingus/about" {
		t.Fatal(got)
	}
}

func TestModuleWithRoom(t *testing.T) {
	m, err := ModuleWithRoom(
		room4meetingus.WithClock(func() time.Time { return time.Unix(0, 0) }),
		room4meetingus.WithTransport("acct1", p.ModeTest, noTransport{}),
		room4meetingus.WithAliasKey(p.NewSecret("0123456789abcdef0123456789abcdef")),
		room4meetingus.WithIntentRecovery(recovery{}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
			Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}}),
	)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 4, DelayersCount: 0})
	got := paths(m)
	want := []string{"POST " + api4meetingus.RoomEnterPath, "POST " + api4meetingus.RoomEnterStatusPath, "POST " + api4meetingus.RoomStatePath, "POST /meetingus/about"}
	sort.Strings(want)
	for i := range want {
		if got[i] != want[i] {
			t.Fatal(got)
		}
	}
	if _, err := ModuleWithRoom(); !errors.Is(err, room4meetingus.ErrInvalidConfig) {
		t.Fatal(err)
	}
}
