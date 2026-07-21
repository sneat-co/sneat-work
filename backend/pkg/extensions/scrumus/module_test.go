package scrumus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
)

func TestModule(t *testing.T) {
	m := Extension()
	extension.AssertExtension(t, m, extension.Expected{
		ExtID:         const4srumus.ExtensionID,
		HandlersCount: 10,
		DelayersCount: 0,
	})
}
