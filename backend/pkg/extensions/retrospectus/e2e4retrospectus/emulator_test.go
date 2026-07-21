//go:build firestore_e2e

// Package e2e4retrospectus contains an end-to-end test that exercises the full
// retrospectus flow against a REAL Firestore emulator (not mocks).
//
// The whole package is guarded by the `firestore_e2e` build tag, so a normal
// `go test ./...` (without the tag and without the emulator) does not compile or
// run it and stays green. Run it via scripts/e2e-retrospectus.sh, which starts
// the Firestore emulator, sets FIRESTORE_EMULATOR_HOST and runs:
//
//	go test -tags firestore_e2e -run TestRetroE2E ./pkg/extensions/retrospectus/...
package e2e4retrospectus

import (
	"context"
	"os"
	"testing"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/const4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
)

// emulatorProjectID is the demo project id the emulator runs under. It matches the
// --project passed by scripts/e2e-retrospectus.sh. Overridable via env for CI.
func emulatorProjectID() string {
	if v := os.Getenv("FIRESTORE_E2E_PROJECT"); v != "" {
		return v
	}
	return "demo-sneat-e2e"
}

// newEmulatorClient creates a Firestore client that talks to the local emulator.
// The cloud.google.com/go/firestore client automatically routes to the emulator
// when FIRESTORE_EMULATOR_HOST is set (which the runner script does).
func newEmulatorClient(t *testing.T, ctx context.Context) *firestore.Client {
	t.Helper()
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is not set; skipping Firestore e2e (run via scripts/e2e-retrospectus.sh)")
	}
	client, err := firestore.NewClient(ctx, emulatorProjectID())
	if err != nil {
		t.Fatalf("failed to create Firestore emulator client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// emulatorClient holds the raw Firestore client for the running test so the
// read/assert helpers can read documents straight from the emulator.
var emulatorClient *firestore.Client

// setupEmulatorDB points facade.GetSneatDB at a real dalgo-over-firestore DB
// backed by the emulator, for the duration of the test. It returns the raw
// firestore client so the test can read documents straight from the emulator to
// assert on the persisted shape. facade.GetSneatDB is restored on cleanup.
func setupEmulatorDB(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	client := newEmulatorClient(t, ctx)
	db := dalgo2firestore.NewDatabase("(default)", client)

	emulatorClient = client
	t.Cleanup(func() {
		emulatorClient = nil
	})

	return facade.WithSneatDB(ctx, db)
}

// readRetroDoc reads the canonical retrospective document
// spaces/{spaceID}/ext/retrospectus/meetings/{meetingID} straight from the
// emulator via the Firestore SDK (bypassing dalgo) and decodes it into a
// Retrospective. This proves the data is really persisted at the canonical path.
func readRetroDoc(t *testing.T, spaceID coretypes.SpaceID, meetingID string) *dbo4retrospectus.Retrospective {
	t.Helper()
	if emulatorClient == nil {
		t.Fatal("emulatorClient is nil (setupEmulatorDB not called?)")
	}
	docRef := emulatorClient.
		Collection("spaces").Doc(string(spaceID)).
		Collection("ext").Doc(const4retrospectus.ExtensionID).
		Collection("meetings").Doc(meetingID)
	snap, err := docRef.Get(context.Background())
	if err != nil {
		t.Fatalf("reading canonical retro doc %s: %v", docRef.Path, err)
	}
	retro := new(dbo4retrospectus.Retrospective)
	if err = snap.DataTo(retro); err != nil {
		t.Fatalf("decoding retro doc %s: %v", docRef.Path, err)
	}
	return retro
}

// overrideAuthUserInfo makes sneatauth.GetUserInfo return a synthetic auth user
// for the given uid/email, so facade4auth.CreateUserRecords can create a real
// user record without a live Firebase auth backend. This is the sole "auth
// records are out of scope" seam; everything else goes through real facades.
func overrideAuthUserInfo(t *testing.T, byUID map[string]authUser) {
	t.Helper()
	original := sneatauth.GetUserInfo
	sneatauth.GetUserInfo = func(_ context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		u, ok := byUID[uid]
		if !ok {
			return &sneatauth.AuthUserInfo{
				AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: uid},
			}, nil
		}
		return &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
				UID:         uid,
				Email:       u.email,
				DisplayName: u.fullName,
				ProviderID:  "password",
			},
			EmailVerified: true,
		}, nil
	}
	t.Cleanup(func() { sneatauth.GetUserInfo = original })
}

type authUser struct {
	uid      string
	email    string
	fullName string
}
