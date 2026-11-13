package meetingus

import (
	"context"
	"errors"
	"net/http"
	"slices"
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

type stubVerifier struct{}

func (stubVerifier) Verify([]byte, http.Header, time.Time) (string, error) {
	return "", p.ErrUnauthenticated
}

type stubParser struct{}

func (stubParser) ParseEvent([]byte) p.Event { return p.Event{} }

func roomOpts(extra ...room4meetingus.Option) []room4meetingus.Option {
	return append([]room4meetingus.Option{
		room4meetingus.WithClock(func() time.Time { return time.Unix(0, 0) }),
		room4meetingus.WithTransport("acct1", p.ModeTest, noTransport{}),
		room4meetingus.WithAliasKey(p.NewSecret("0123456789abcdef0123456789abcdef")),
		room4meetingus.WithIntentRecovery(recovery{}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
			Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}}),
	}, extra...)
}

func TestModuleWithRoomAndProviderFeed(t *testing.T) {
	m, err := ModuleWithRoom(roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Verifier: stubVerifier{}, Parser: stubParser{}}))...)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 5, DelayersCount: 0})
	found := false
	for _, s := range paths(m) {
		found = found || s == "POST "+api4meetingus.RoomProviderEventsPath
	}
	if !found {
		t.Fatal(paths(m))
	}
	// an incomplete feed is a configuration error, not a silently missing endpoint
	if _, err := ModuleWithRoom(roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Parser: stubParser{}}))...); err == nil {
		t.Fatal("feed without a verifier accepted")
	}
}

func TestModuleWithRoomAndAgenda(t *testing.T) {
	feed := room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Verifier: stubVerifier{}, Parser: stubParser{}})
	agenda := room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Agenda: roomtest.NewAgendaPlan(c.AgendaPlan{})})
	opts := roomOpts(feed)
	opts[len(opts)-2] = agenda // replaces the agenda-less binding
	m, err := ModuleWithRoom(opts...)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 7, DelayersCount: 0})
	n := 0
	for _, s := range paths(m) {
		if s == "POST "+api4meetingus.RoomAgendaPath || s == "POST "+api4meetingus.RoomAgendaAdjustPath {
			n++
		}
	}
	if n != 2 {
		t.Fatal(paths(m))
	}
	// without a provider feed there is no evidence: no agenda endpoints
	opts = roomOpts()
	opts[len(opts)-1] = agenda
	if m, err = ModuleWithRoom(opts...); err != nil || len(paths(m)) != 4 {
		t.Fatal(paths(m), err)
	}
}

// The consent endpoints are mounted only when some product has a
// disclosure source; they need no provider feed.
func TestModuleWithRoomAndConsent(t *testing.T) {
	consent := room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{})})
	opts := roomOpts()
	opts[len(opts)-1] = consent
	m, err := ModuleWithRoom(opts...)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 7, DelayersCount: 0})
	n := 0
	for _, s := range paths(m) {
		switch s {
		case "POST " + api4meetingus.RoomConsentPath, "POST " + api4meetingus.RoomConsentRequestPath, "POST " + api4meetingus.RoomConsentAnswerPath:
			n++
		}
	}
	if n != 3 {
		t.Fatal(paths(m))
	}
	// with a feed and an agenda too: every endpoint
	opts = roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Verifier: stubVerifier{}, Parser: stubParser{}}))
	opts[len(opts)-2] = room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{}),
		Agenda: roomtest.NewAgendaPlan(c.AgendaPlan{})})
	if m, err = ModuleWithRoom(opts...); err != nil || len(paths(m)) != 10 {
		t.Fatal(paths(m), err)
	}
	// with the per-member status policy: room_consent_members too (A6)
	opts = roomOpts()
	opts[len(opts)-1] = room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{}),
		Roster: roomtest.NewRoster(), ConsentMemberStatusVisible: true})
	if m, err = ModuleWithRoom(opts...); err != nil || len(paths(m)) != 8 || !slices.Contains(paths(m), "POST "+api4meetingus.RoomConsentMembersPath) {
		t.Fatal(paths(m), err)
	}
}

// NewRoomModule returns ModuleWithRoom's extension and the room service the
// host drives (Tick) and hands to the product (RoomLifecycle).
func TestNewRoomModule(t *testing.T) {
	m, err := NewRoomModule(roomOpts()...)
	if err != nil || m.Room == nil {
		t.Fatal(err)
	}
	var _ c.RoomLifecycle = m.Room
	same, _ := ModuleWithRoom(roomOpts()...)
	if !slices.Equal(paths(m.Config), paths(same)) {
		t.Fatal(paths(m.Config))
	}
	if _, err := NewRoomModule(); !errors.Is(err, room4meetingus.ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := NewRoomModule(roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Parser: stubParser{}}))...); err == nil {
		t.Fatal("feed without a verifier accepted")
	}
}
