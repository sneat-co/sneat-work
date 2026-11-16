package room4meetingus

import (
	"errors"
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
)

func withInProcessOnly() Option {
	return func(cf *config) {
		b := cf.products[product]
		b.InProcessOnly = true
		cf.products[product] = b
	}
}

// CommittedMe's binding (no flag) is served over HTTP, as before; an
// in-process-only binding is not; an unbound product is left to the room,
// which answers it as unknown.
func TestServesHTTP(t *testing.T) {
	if e := newEnv(t); !e.svc.ServesHTTP(product) {
		t.Fatal("a default binding must be served over HTTP")
	}
	e := newEnv(t, withInProcessOnly())
	if e.svc.ServesHTTP(product) {
		t.Fatal("an in-process-only binding must not be served over HTTP")
	}
	if !e.svc.ServesHTTP("other") {
		t.Fatal("an unbound product is the room's own not_found")
	}
}

// The stand-in product the endpoints use for a hidden one can never be bound,
// so it always gets the unknown-product answer.
func TestUnservedProductCannotBeBound(t *testing.T) {
	if !productPattern.MatchString(string(UnservedProduct)) {
		t.Fatal("must be a well-formed id, so the answer is not_found, not invalid")
	}
	bad := WithProduct(ProductBinding{Product: UnservedProduct, Authority: nil})
	if _, err := New(append(validOpts(), bad)...); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
	var _ coretypes.ExtID = UnservedProduct
}

// In-process entry still works for the in-process-only binding.
func TestInProcessOnlyStillEntersInProcess(t *testing.T) {
	e := newEnv(t, withInProcessOnly())
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
}
