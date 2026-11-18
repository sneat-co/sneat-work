//go:build firestoreemulator

package room4meetingus

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"testing"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Run with -tags firestoreemulator against a disposable loopback emulator.
// The actual adapter decodes the string document ID and applies Firestore's
// cursor across pages, including a page containing only a foreign merchant.
func TestPhysicalStreamInventory(t *testing.T) {
	addr := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if host, _, err := net.SplitHostPort(addr); err != nil || host != "127.0.0.1" {
		t.Fatal("FIRESTORE_EMULATOR_HOST must point to a loopback emulator")
	}
	ctx := t.Context()
	client, err := firestore.NewClient(ctx, "demo-askstage-stream-inventory")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx = facade.WithSneatDB(ctx, dalgo2firestore.NewDatabase("(default)", client))
	env := newEnv(t, withRoomKind(RoomShow))
	var nonce [8]byte
	rand.Read(nonce[:])
	target := coretypes.ExtID("inventory" + hex.EncodeToString(nonce[:]))
	binding := env.svc.cf.products[product]
	binding.Product = target
	env.svc.cf.products[target] = binding
	for _, spec := range []struct{ account, product, meeting string }{
		{env.svc.cf.account, string(target), "show1"}, {env.svc.cf.account, string(target), "show2"},
		{"foreign", string(target), "show3"}, {env.svc.cf.account, "privatefollow", "private_id"},
	} {
		name, err := p.NewGroupRoomName(env.svc.cf.mode)
		if err != nil {
			t.Fatal(err)
		}
		locator := &LocatorRecord{Product: spec.product, Account: spec.account, Mode: string(env.svc.cf.mode), RoomName: name, SpaceID: string(loc.SpaceID), MeetingID: spec.meeting, Epoch: 1}
		id := LocatorKey(locator.Account, locator.Mode, name).ID.(string)
		doc := client.Collection("ext").Doc("meetingus").Collection(locatorsCollection).Doc(id)
		if _, err := doc.Create(ctx, locator); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := doc.Delete(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	after := ""
	seen := map[string]int{}
	for i := 0; ; i++ {
		page, err := env.svc.ListStreamRecoveryCandidates(ctx, target, after, 1)
		if err != nil {
			t.Fatal(i, err)
		}
		for _, loc := range page.Locations {
			seen[loc.MeetingID]++
		}
		if page.After == "" {
			if i != 3 {
				t.Fatal("expected three scoped rows", i)
			}
			break
		}
		if i > 3 || page.After <= after {
			t.Fatal("cursor did not advance")
		}
		after = page.After
	}
	if len(seen) != 2 || seen["show1"] != 1 || seen["show2"] != 1 {
		t.Fatal(seen)
	}
}
