package meetingus

import (
	"net/http"
	"net/http/httptest"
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

	var called bool
	m.Register(extension.NewModuleRegistrationArgs(func(method, path string, handler http.HandlerFunc) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		handler(rec, req)
		if rec.Body.String() != "meetingus" {
			t.Errorf("got %q, want 'meetingus'", rec.Body.String())
		}
		called = true
	}, nil))
	if !called {
		t.Error("expected handler to be registered and called")
	}

}
