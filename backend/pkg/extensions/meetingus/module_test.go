package meetingus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
)

func TestModule(t *testing.T) {
	m := Module()
	extension.AssertExtension(t, m, extension.Expected{
		ExtID:         const4meetingus.ExtensionID,
		HandlersCount: 1,
		DelayersCount: 0,
	})
}
