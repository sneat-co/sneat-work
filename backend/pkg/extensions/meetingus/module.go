package meetingus

import (
	"context"
	"net/http"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/api4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/feed4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomagenda4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomconsent4meetingus"
)

func registerAbout(handle extension.HTTPHandleFunc) {
	handle(http.MethodPost, "/meetingus/about", func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte("meetingus"))
	})
}

// Module is the meetingus extension without the group room. Unchanged: it
// mounts no room endpoint.
func Module() extension.Config {
	return extension.NewExtension(const4meetingus.ExtensionID,
		extension.RegisterRoutes(registerAbout),
	)
}

// ModuleWithRoom is Module plus the reusable group room endpoints
// (room_enter, room_enter_status, room_state), bound to the given room
// options, plus the provider webhook receiver room_provider_events when the
// options include room4meetingus.WithProviderFeed, plus the agenda endpoints
// room_agenda and room_agenda_adjust when there is a provider feed and some
// product binding has an Agenda plan source, plus the consent endpoints
// room_consent, room_consent_request and room_consent_answer when some
// product binding has a Disclosure source, plus room_consent_members when
// some product binding sets ConsentMemberStatusVisible. It is additive:
// hosts that call Module are unaffected. The membership-end withdrawer and the recording
// interlock's read side are roomconsent4meetingus.New(room) (WithdrawInTx,
// Withdraw, MayRecordNow), for hosts to wire.
func ModuleWithRoom(opts ...room4meetingus.Option) (extension.Config, error) {
	m, err := NewRoomModule(opts...)
	if err != nil {
		return nil, err
	}
	return m.Config, nil
}

// RoomModule is ModuleWithRoom's extension together with the room service
// it mounts, for a host that drives the room lifecycle (F11).
type RoomModule struct {
	// Config is the extension, exactly as ModuleWithRoom returns it.
	Config extension.Config
	// Room is the room service behind Config. The host calls Room.Tick(ctx)
	// on its own schedule (again at the returned NextDueAt, at once while
	// More, at least every minute), alerts on Room.ParkedSweeps(ctx) > 0
	// (and calls Room.RequeueParked(ctx) once the cause is fixed),
	// Room.InvalidSweeps(ctx) > 0 and Room.StaleSweeps(ctx) > 0, and
	// gives Room to the product as its contract4meetingus.RoomLifecycle
	// (schedule changes, misconduct revocations).
	Room *room4meetingus.Service
	// ProcessProviderEvent retries a stored event through the SAME Feed used
	// by Config's provider-event route and agenda. It is nil without a feed.
	// This is a trusted host capability, not an HTTP route or a scheduler;
	// callers supply the owning DB context and preserve Process retry semantics.
	ProcessProviderEvent func(context.Context, string) (feed4meetingus.EventState, error)
}

// NewRoomModule is ModuleWithRoom that also returns the room service. It is
// additive: ModuleWithRoom is unchanged.
func NewRoomModule(opts ...room4meetingus.Option) (RoomModule, error) {
	svc, err := room4meetingus.New(opts...)
	if err != nil {
		return RoomModule{}, err
	}
	return moduleWithRoom(svc)
}

func moduleWithRoom(svc *room4meetingus.Service) (RoomModule, error) {
	m := RoomModule{Room: svc}
	routes := []extension.Option{
		extension.RegisterRoutes(registerAbout),
		extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) { api4meetingus.RegisterRoomRoutes(handle, svc) }),
	}
	if fs, ok := svc.ProviderFeed(); ok {
		feed, err := feed4meetingus.New(feed4meetingus.Config{Now: fs.Now, Mode: fs.Mode, Verifier: fs.Verifier, Parser: fs.Parser,
			Retry: fs.Retry, OnPresenceChanged: fs.OnPresenceChanged})
		if err != nil {
			return RoomModule{}, err
		}
		m.ProcessProviderEvent = feed.Process
		routes = append(routes, extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
			api4meetingus.RegisterProviderEventsRoute(handle, feed)
		}))
		if svc.HasAgenda() { // the agenda needs the connection evidence of the feed
			ag := roomagenda4meetingus.New(svc, feed)
			routes = append(routes, extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
				api4meetingus.RegisterAgendaRoutes(handle, ag)
			}))
		}
	}
	// New fails only without a room; svc is one
	if cs, err := roomconsent4meetingus.New(svc); err == nil && svc.HasConsent() { // a product with a disclosure source
		routes = append(routes, extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
			api4meetingus.RegisterConsentRoutes(handle, cs)
		}))
		if svc.HasConsentMembers() { // a product that shows who agreed (follow-up A6)
			routes = append(routes, extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
				api4meetingus.RegisterConsentMembersRoute(handle, cs)
			}))
		}
	}
	m.Config = extension.NewExtension(const4meetingus.ExtensionID, routes...)
	return m, nil
}
