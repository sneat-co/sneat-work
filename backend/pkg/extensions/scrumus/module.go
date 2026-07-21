package scrumus

import (
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/api4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
)

func Extension() extension.Config {
	return extension.NewExtension(const4srumus.ExtensionID,
		extension.RegisterRoutes(api4scrumus.RegisterHttpRoutes),
	)
}
