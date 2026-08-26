package flowcontactus

import (
	"testing"

	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

func TestNewSpaceEntryUsesContactusContractPath(t *testing.T) {
	entry := NewSpaceEntry(coretypes.SpaceID("space1"))
	if entry.ID != const4contactus.ExtensionID {
		t.Errorf("entry.ID = %q, want %q", entry.ID, const4contactus.ExtensionID)
	}
	if entry.Data == nil {
		t.Error("entry.Data is nil")
	}
}
