package retrospectus

import (
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/api4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/const4retrospectus"
)

func Extension() extension.Config {
	return extension.NewExtension(const4retrospectus.ExtensionID, extension.RegisterRoutes(api4retrospectus.RegisterHttpRoutes))
}
