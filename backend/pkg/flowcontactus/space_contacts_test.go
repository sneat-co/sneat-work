package flowcontactus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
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

func TestSpaceContacts_Validate(t *testing.T) {
	sc := new(SpaceContacts)
	if err := sc.Validate(); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestNewSpaceWorkerParams(t *testing.T) {
	uCtx := facade.NewUserContext("user1")
	params := NewSpaceWorkerParams(uCtx, "space1")
	if params == nil {
		t.Fatal("expected non-nil params")
	}
	if params.SpaceModuleEntry.ID != const4contactus.ExtensionID {
		t.Errorf("params.SpaceModuleEntry.ID = %q, want %q", params.SpaceModuleEntry.ID, const4contactus.ExtensionID)
	}
}

func TestRunSpaceWorker(t *testing.T) {
	orig := runModuleSpaceWorkerWithUserCtx
	t.Cleanup(func() {
		runModuleSpaceWorkerWithUserCtx = orig
	})

	var calledRunner bool
	var calledWorker bool
	runModuleSpaceWorkerWithUserCtx = func(
		ctx facade.ContextWithUser,
		spaceID coretypes.SpaceID,
		moduleID coretypes.ExtID,
		data *SpaceContacts,
		worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *SpaceWorkerParams) error,
	) error {
		calledRunner = true
		if spaceID != "space1" {
			t.Errorf("spaceID = %q, want space1", spaceID)
		}
		if moduleID != const4contactus.ExtensionID {
			t.Errorf("moduleID = %q, want %q", moduleID, const4contactus.ExtensionID)
		}
		return worker(ctx, nil, nil)
	}

	uCtx := facade.NewContextWithUserID(context.Background(), "user1")
	err := RunSpaceWorker(uCtx, "space1", func(ctx context.Context, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
		calledWorker = true
		return errors.New("worker error")
	})

	if !calledRunner {
		t.Error("expected runner to be called")
	}
	if !calledWorker {
		t.Error("expected worker to be called")
	}
	if err == nil || err.Error() != "worker error" {
		t.Errorf("unexpected err: %v", err)
	}
}
