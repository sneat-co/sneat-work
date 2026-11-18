package room4meetingus

import (
	"errors"
	"net/http"
	"testing"
)

// errNoNetwork: the package's tests never reach a real provider. Every Daily
// call goes to the in-process fake (internal/dailyfake) through an injected
// transport; anything that falls back to the default HTTP client fails here.
var errNoNetwork = errors.New("room4meetingus tests: network access refused")

type noNetwork struct{}

func (noNetwork) RoundTrip(*http.Request) (*http.Response, error) { return nil, errNoNetwork }

// installNetworkGuard is called by TestMain before any test runs.
func installNetworkGuard() {
	http.DefaultTransport = noNetwork{}
	http.DefaultClient = &http.Client{Transport: noNetwork{}}
}

func TestNetworkGuard(t *testing.T) {
	for _, c := range []*http.Client{http.DefaultClient, {}} {
		res, err := c.Get("https://daily.invalid/v1/rooms")
		if res != nil {
			_ = res.Body.Close()
		}
		if !errors.Is(err, errNoNetwork) {
			t.Fatal("network guard not installed:", err)
		}
	}
}
