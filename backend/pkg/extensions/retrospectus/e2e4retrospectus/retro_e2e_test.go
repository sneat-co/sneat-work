//go:build firestore_e2e

package e2e4retrospectus

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/facade4retrospectus"
	"github.com/strongo/random"
)

// TestRetroE2E drives the full retrospectus flow against a REAL Firestore
// emulator and then reads the persisted documents straight from the emulator to
// assert the item-tree shape, votes and discuss order.
func TestRetroE2E(t *testing.T) {
	ctx := context.Background()
	// A per-run suffix keeps the test idempotent so it can be executed repeatedly
	// against the same (long-lived) emulator without colliding on ids left by an
	// earlier run.
	run := strings.ToLower(random.ID(6))

	u1 := authUser{uid: "e2eUser1" + run, email: "user1-" + run + "@e2e.example", fullName: "Alice One"}
	u2 := authUser{uid: "e2eUser2" + run, email: "user2-" + run + "@e2e.example", fullName: "Bob Two"}
	overrideAuthUserInfo(t, map[string]authUser{u1.uid: u1, u2.uid: u2})

	ctx = setupEmulatorDB(t, ctx)

	// 1. Two real user records + a real team space owned by user1.
	createRealUser(t, u1)
	createRealUser(t, u2)
	spaceID := createTeamSpace(t, u1.uid, "E2E Retro Team "+run)
	// Ensure both users are full members (see seedSpaceMembership doc).
	seedSpaceMembership(t, spaceID, u1, "member1")
	seedSpaceMembership(t, spaceID, u2, "member2")
	t.Logf("space created: %s", spaceID)

	ctx1 := facade.NewContextWithUserID(ctx, u1.uid)
	ctx2 := facade.NewContextWithUserID(ctx, u2.uid)

	meetingID := "e2e-retro-" + run

	// 2. Start the retrospective meeting.
	if _, _, err := facade4retrospectus.StartRetrospective(ctx1, facade4retrospectus.StartRetrospectiveRequest{
		RetroRequest:       newRetroRequest(spaceID, meetingID),
		DurationsInMinutes: facade4retrospectus.RetroDurations{Feedback: 2, Review: 5},
	}); err != nil {
		t.Fatalf("StartRetrospective: %v", err)
	}

	// 3. Feedback items from 2 different users, good & bad types.
	//    user1: two good, one bad; user2: one good, one bad.

	// Space-level add during the feedback stage MUST remain rejected: feedback
	// items live on the user's personal retro doc until review starts, and
	// Retrospective.Validate forbids items on the space retro in the feedback
	// stage. This is correct-by-design and is asserted (not "pinned as a bug").
	assertSpaceAddRejectedInFeedback(t, ctx1, spaceID, meetingID)

	// Feedback collection is the input to the phase-4 review step. It is now driven
	// entirely through the REAL AddRetroItem facade (upcoming path), which persists
	// to the canonical users/{uid}/retrospectives/{spaceID} document that
	// moveRetroItemsFromUsers reads. addFeedbackItem asserts the facade returns a
	// non-empty minted item ID (the whole point of the fix) and returns that id,
	// which later steps (moves/votes) use directly.
	goodA := addFeedbackItem(t, ctx1, spaceID, dbo4retrospectus.RetroItemTypeGood, "Good deploys")
	goodB := addFeedbackItem(t, ctx1, spaceID, dbo4retrospectus.RetroItemTypeGood, "Great teamwork")
	badA := addFeedbackItem(t, ctx1, spaceID, dbo4retrospectus.RetroItemTypeBad, "Flaky tests")
	goodC := addFeedbackItem(t, ctx2, spaceID, dbo4retrospectus.RetroItemTypeGood, "Fast reviews")
	badB := addFeedbackItem(t, ctx2, spaceID, dbo4retrospectus.RetroItemTypeBad, "Slow CI")

	// Assert the feedback items really landed in the canonical user-retro docs,
	// each with a minted id and its requested type, before review consumes them.
	assertUserRetroItems(t, spaceID, u1.uid, map[string]string{
		goodA: dbo4retrospectus.RetroItemTypeGood,
		goodB: dbo4retrospectus.RetroItemTypeGood,
		badA:  dbo4retrospectus.RetroItemTypeBad,
	})
	assertUserRetroItems(t, spaceID, u2.uid, map[string]string{
		goodC: dbo4retrospectus.RetroItemTypeGood,
		badB:  dbo4retrospectus.RetroItemTypeBad,
	})

	// 4. Start review — backend seeds per-type container nodes.
	if _, err := facade4retrospectus.StartRetroReview(ctx1, newRetroRequest(spaceID, meetingID)); err != nil {
		t.Fatalf("StartRetroReview: %v", err)
	}

	// Sanity: after review the root items must be exactly the per-type containers.
	assertContainerShape(t, spaceID, meetingID, map[string]int{
		dbo4retrospectus.RetroItemTypeGood: 3,
		dbo4retrospectus.RetroItemTypeBad:  2,
	})

	// 5a. Root-level column move using type-as-parent encoding: move badB out of
	//     the "bad" container and drop it under the "good" container root (parent
	//     is the type id "good").
	if err := facade4retrospectus.MoveRetroItem(ctx1, facade4retrospectus.MoveRetroItemRequest{
		Request: newRetroRequest(spaceID, meetingID),
		Item:    badB,
		From:    dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeBad, Index: 1},
		To:      dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeGood, Index: 3},
	}); err != nil {
		t.Fatalf("MoveRetroItem (column move, type-as-parent): %v", err)
	}

	// 5b. Grouping-under-card move (real parent id): nest goodB under goodA.
	if err := facade4retrospectus.MoveRetroItem(ctx1, facade4retrospectus.MoveRetroItemRequest{
		Request: newRetroRequest(spaceID, meetingID),
		Item:    goodB,
		From:    dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeGood, Index: 1},
		To:      dbo4retrospectus.TreePosition{Parent: goodA, Index: 0},
	}); err != nil {
		t.Fatalf("MoveRetroItem (group under card, real parent): %v", err)
	}

	// 6. Vote as both users (3-vote budget each). Distribute:
	//    user1: goodA=2, goodC=1 ; user2: goodA=1, badA=2.
	vote(t, ctx1, spaceID, meetingID, goodA, 2)
	vote(t, ctx1, spaceID, meetingID, goodC, 1)
	vote(t, ctx2, spaceID, meetingID, goodA, 1)
	vote(t, ctx2, spaceID, meetingID, badA, 2)

	// 7 & 8. Read the canonical document straight from the emulator and assert.
	retro := readRetroDoc(t, spaceID, meetingID)

	assertVotes(t, retro, map[string]map[string]int{
		goodA: {u1.uid: 2, u2.uid: 1},
		goodC: {u1.uid: 1},
		badA:  {u2.uid: 2},
	})

	// Verify the post-move tree shape:
	//   good container: [goodA(children:[goodB]), goodC, badB]
	//   bad  container: [badA]
	good := containerByType(t, retro, dbo4retrospectus.RetroItemTypeGood)
	bad := containerByType(t, retro, dbo4retrospectus.RetroItemTypeBad)
	if got := childIDs(good); !equalStringSets(got, []string{goodA, goodC, badB}) {
		t.Errorf("good container children = %v, want set {%s,%s,%s}", got, goodA, goodC, badB)
	}
	if got := childIDs(bad); !equalStringSets(got, []string{badA}) {
		t.Errorf("bad container children = %v, want set {%s}", got, badA)
	}
	// goodB must now be nested under goodA.
	goodANode := findChild(good, goodA)
	if goodANode == nil {
		t.Fatalf("goodA not found under good container")
	}
	if got := childIDs(goodANode); !equalStringSets(got, []string{goodB}) {
		t.Errorf("goodA children = %v, want set {%s}", got, goodB)
	}

	// 7. Discuss order = votes descending computed from stored data.
	order := discussOrder(retro)
	if len(order) == 0 {
		t.Fatal("discuss order is empty")
	}
	// Total votes: goodA=3 (2+1), badA=2, goodC=1. goodA must be first.
	if order[0].id != goodA {
		t.Errorf("discuss order[0] = %s (votes %d), want %s (goodA, 3 votes)", order[0].id, order[0].votes, goodA)
	}
	// Ensure strictly non-increasing votes.
	for i := 1; i < len(order); i++ {
		if order[i].votes > order[i-1].votes {
			t.Errorf("discuss order not votes-descending at %d: %+v", i, order)
			break
		}
	}
	// The top three by votes must be goodA(3), badA(2), goodC(1) in that order.
	wantTop := []voteRank{{goodA, 3}, {badA, 2}, {goodC, 1}}
	for i, w := range wantTop {
		if i >= len(order) {
			t.Fatalf("discuss order shorter than expected: %+v", order)
		}
		if order[i].id != w.id || order[i].votes != w.votes {
			t.Errorf("discuss order[%d] = %+v, want %+v", i, order[i], w)
		}
	}
	t.Logf("discuss order: %+v", order)
}

// --- helpers -----------------------------------------------------------------

func newRetroRequest(spaceID coretypes.SpaceID, meetingID string) facade4retrospectus.RetroRequest {
	var r facade4retrospectus.RetroRequest
	r.SpaceID = spaceID
	r.MeetingID = meetingID
	return r
}

// assertSpaceAddRejectedInFeedback asserts the correct-by-design semantics that a
// space-level AddRetroItem is rejected while the space retrospective is in the
// feedback stage. Feedback items must live on the user's personal retro doc until
// review starts; Retrospective.Validate forbids items on the space retro in the
// feedback stage. This preserves the intended policy and guards against a
// regression that would let feedback items leak onto the space retro early.
func assertSpaceAddRejectedInFeedback(t *testing.T, ctx facade.ContextWithUser, spaceID coretypes.SpaceID, meetingID string) {
	t.Helper()
	spaceReq := facade4retrospectus.AddRetroItemRequest{Title: "probe-space"}
	spaceReq.SpaceID = spaceID
	spaceReq.MeetingID = meetingID
	spaceReq.Type = dbo4retrospectus.RetroItemTypeGood
	if _, err := facade4retrospectus.AddRetroItem(ctx, spaceReq); err == nil {
		t.Errorf("AddRetroItem to space retro in feedback stage should be rejected, but succeeded")
	}
}

// addFeedbackItem drives the REAL AddRetroItem facade (upcoming path) for a
// feedback item and asserts the fix: the facade mints and returns a non-empty
// item id. It returns the minted id so later steps address the item by its real
// persisted id.
func addFeedbackItem(t *testing.T, ctx facade.ContextWithUser, spaceID coretypes.SpaceID, itemType, title string) string {
	t.Helper()
	req := facade4retrospectus.AddRetroItemRequest{Title: title}
	req.SpaceID = spaceID
	req.MeetingID = facade4retrospectus.UpcomingRetrospectiveID
	req.Type = itemType
	resp, err := facade4retrospectus.AddRetroItem(ctx, req)
	if err != nil {
		t.Fatalf("AddRetroItem(upcoming, %q): %v", title, err)
	}
	if resp.ID == "" {
		t.Fatalf("AddRetroItem(upcoming, %q) returned empty item id; fix must mint a real id", title)
	}
	return resp.ID
}

// assertUserRetroItems reads the canonical user retrospective document
// users/{uid}/retrospectives/{spaceID} straight from the emulator and asserts it
// contains exactly the expected items (by minted id) with the expected types and
// a By attribution. This proves AddRetroItem persisted to the canonical doc.
func assertUserRetroItems(t *testing.T, spaceID coretypes.SpaceID, uid string, wantTypesByID map[string]string) {
	t.Helper()
	if emulatorClient == nil {
		t.Fatal("emulatorClient is nil (setupEmulatorDB not called?)")
	}
	docRef := emulatorClient.
		Collection("users").Doc(uid).
		Collection(dbo4retrospectus.UserRetrospectivesCollection).Doc(string(spaceID))
	snap, err := docRef.Get(context.Background())
	if err != nil {
		t.Fatalf("reading canonical user retro doc %s: %v", docRef.Path, err)
	}
	retro := new(dbo4retrospectus.Retrospective)
	if err = snap.DataTo(retro); err != nil {
		t.Fatalf("decoding user retro doc %s: %v", docRef.Path, err)
	}
	if len(retro.Items) != len(wantTypesByID) {
		t.Fatalf("user %s retro doc has %d items, want %d; items=%+v", uid, len(retro.Items), len(wantTypesByID), retro.Items)
	}
	for _, it := range retro.Items {
		wantType, ok := wantTypesByID[it.ID]
		if !ok {
			t.Errorf("user %s retro doc has unexpected item id %q", uid, it.ID)
			continue
		}
		if it.ID == "" {
			t.Errorf("user %s retro doc has item with empty id: %+v", uid, it)
		}
		if it.Type != wantType {
			t.Errorf("user %s item %q type=%q, want %q", uid, it.ID, it.Type, wantType)
		}
		if it.By == nil || it.By.UserID != uid {
			t.Errorf("user %s item %q has wrong By attribution: %+v", uid, it.ID, it.By)
		}
	}
}

func vote(t *testing.T, ctx facade.ContextWithUser, spaceID coretypes.SpaceID, meetingID, itemID string, points int) {
	t.Helper()
	req := facade4retrospectus.VoteItemRequest{Points: points}
	req.SpaceID = spaceID
	req.MeetingID = meetingID
	req.Item = itemID
	req.Type = dbo4retrospectus.RetroItemTypeGood // type is required by validation but not used for lookup
	if err := facade4retrospectus.VoteItem(ctx, req); err != nil {
		t.Fatalf("VoteItem(%s, %d): %v", itemID, points, err)
	}
}

func walkItems(items []*dbo4retrospectus.RetroItem) []*dbo4retrospectus.RetroItem {
	var out []*dbo4retrospectus.RetroItem
	for _, it := range items {
		out = append(out, it)
		out = append(out, walkItems(it.Children)...)
	}
	return out
}

func containerByType(t *testing.T, retro *dbo4retrospectus.Retrospective, itemType string) *dbo4retrospectus.RetroItem {
	t.Helper()
	for _, it := range retro.Items {
		if it.ID == itemType && it.Type == itemType {
			return it
		}
	}
	t.Fatalf("container for type %q not found; roots=%v", itemType, childIDs(&dbo4retrospectus.RetroItem{Children: retro.Items}))
	return nil
}

func childIDs(item *dbo4retrospectus.RetroItem) []string {
	ids := make([]string, 0, len(item.Children))
	for _, c := range item.Children {
		ids = append(ids, c.ID)
	}
	return ids
}

func findChild(parent *dbo4retrospectus.RetroItem, id string) *dbo4retrospectus.RetroItem {
	for _, c := range parent.Children {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]int, len(a))
	for _, v := range a {
		m[v]++
	}
	for _, v := range b {
		m[v]--
		if m[v] < 0 {
			return false
		}
	}
	return true
}

func assertContainerShape(t *testing.T, spaceID coretypes.SpaceID, meetingID string, wantChildren map[string]int) {
	t.Helper()
	retro := readRetroDoc(t, spaceID, meetingID)
	if len(retro.Items) != len(wantChildren) {
		t.Fatalf("after review: got %d root containers, want %d; roots=%v",
			len(retro.Items), len(wantChildren), childIDs(&dbo4retrospectus.RetroItem{Children: retro.Items}))
	}
	for _, c := range retro.Items {
		if c.Type != c.ID {
			t.Errorf("container %q has Type=%q (want equal to id)", c.ID, c.Type)
		}
		want, ok := wantChildren[c.ID]
		if !ok {
			t.Errorf("unexpected container type %q", c.ID)
			continue
		}
		if len(c.Children) != want {
			t.Errorf("container %q has %d children, want %d", c.ID, len(c.Children), want)
		}
		for _, child := range c.Children {
			if child.Type != c.ID {
				t.Errorf("child %q under container %q has type %q, want %q", child.ID, c.ID, child.Type, c.ID)
			}
		}
	}
}

func assertVotes(t *testing.T, retro *dbo4retrospectus.Retrospective, want map[string]map[string]int) {
	t.Helper()
	byID := map[string]*dbo4retrospectus.RetroItem{}
	for _, it := range walkItems(retro.Items) {
		byID[it.ID] = it
	}
	for itemID, votes := range want {
		it := byID[itemID]
		if it == nil {
			t.Errorf("voted item %q not found in tree", itemID)
			continue
		}
		if len(it.VotesByUser) != len(votes) {
			t.Errorf("item %q votesByUser=%v, want %v", itemID, it.VotesByUser, votes)
		}
		for uid, pts := range votes {
			if it.VotesByUser[uid] != pts {
				t.Errorf("item %q votes[%s]=%d, want %d", itemID, uid, it.VotesByUser[uid], pts)
			}
		}
	}
}

type voteRank struct {
	id    string
	votes int
}

// discussOrder computes the votes-descending discuss order from the stored tree:
// total votes per node (sum across users), sorted descending. Ties are broken by
// id for determinism. Container nodes (id == type) are excluded.
func discussOrder(retro *dbo4retrospectus.Retrospective) []voteRank {
	isContainer := map[string]bool{}
	for _, c := range retro.Items {
		if c.ID == c.Type {
			isContainer[c.ID] = true
		}
	}
	var ranks []voteRank
	for _, it := range walkItems(retro.Items) {
		if isContainer[it.ID] {
			continue
		}
		total := 0
		for _, v := range it.VotesByUser {
			total += v
		}
		if total > 0 {
			ranks = append(ranks, voteRank{id: it.ID, votes: total})
		}
	}
	sort.Slice(ranks, func(i, j int) bool {
		if ranks[i].votes != ranks[j].votes {
			return ranks[i].votes > ranks[j].votes
		}
		return ranks[i].id < ranks[j].id
	})
	return ranks
}
