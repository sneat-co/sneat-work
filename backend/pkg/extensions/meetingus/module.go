package meetingus

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
)

func Module() extension.Config {
	return extension.NewExtension(const4meetingus.ExtensionID,
		extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
			handle(http.MethodPost, "/meetingus/about", func(writer http.ResponseWriter, request *http.Request) {
				_, _ = writer.Write([]byte("meetingus"))
			})
		}),
	)
}
