package meetingus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/api4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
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
// options. It is additive: hosts that call Module are unaffected.
func ModuleWithRoom(opts ...room4meetingus.Option) (extension.Config, error) {
	svc, err := room4meetingus.New(opts...)
	if err != nil {
		return nil, err
	}
	return extension.NewExtension(const4meetingus.ExtensionID,
		extension.RegisterRoutes(registerAbout),
		extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) { api4meetingus.RegisterRoomRoutes(handle, svc) }),
	), nil
}
