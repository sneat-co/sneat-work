package retrospectus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/const4retrospectus"
)

func TestModule(t *testing.T) {
	m := Extension()
	extension.AssertExtension(t, m, extension.Expected{
		ExtID:         const4retrospectus.ExtensionID,
		HandlersCount: 9,
		DelayersCount: 0,
	})
}
