//go:build firestore_e2e

package e2e4scrumus

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
	"github.com/strongo/random"
)

// TestScrumE2E drives the daily-scrum core loop against a REAL Firestore emulator:
// create a real user + team space -> GetScrum (empty scrum, roster materialised) ->
// AddTask -> GetScrum (task visible) -> read the canonical document straight from
// the emulator and assert the task persisted at
// spaces/{spaceID}/ext/scrumus/meetings/{meetingID}.
func TestScrumE2E(t *testing.T) {
	ctx := context.Background()
	// A per-run suffix keeps the test idempotent so it can be executed repeatedly
	// against the same (long-lived) emulator without colliding on ids left by an
	// earlier run.
	run := strings.ToLower(random.ID(6))

	u1 := authUser{uid: "e2eScrumUser1" + run, email: "scrum1-" + run + "@e2e.example", fullName: "Alice One"}
	overrideAuthUserInfo(t, map[string]authUser{u1.uid: u1})

	ctx = setupEmulatorDB(t, ctx)

	// 1. A real user record + a real team space owned by that user.
	createRealUser(t, u1)
	spaceID := createTeamSpace(t, u1.uid, "E2E Scrum Team "+run)
	memberID := seedSpaceMembership(t, spaceID, u1, "member1")
	t.Logf("space created: %s, member: %s", spaceID, memberID)

	ctx1 := facade.NewContextWithUserID(ctx, u1.uid)

	// The scrum meeting id is the meeting date. Use today so AddTask's date-window
	// validation accepts it.
	meetingID := time.Now().Format("2006-01-02")

	getScrum := func() dbo4scrumus.Scrum {
		t.Helper()
		scrum, err := facade4scrumus.GetScrum(ctx1, facade4scrumus.GetScrumRequest{
			SpaceID:   spaceID,
			MeetingID: meetingID,
		})
		if err != nil {
			t.Fatalf("GetScrum failed: %v", err)
		}
		return scrum
	}

	// 2. GetScrum on a not-yet-started scrum: returns an empty scrum with the space
	//    roster materialised (member visible, no tasks). Meeting contacts are keyed
	//    by the multi-space id "{spaceID}_{contactID}".
	scrum := getScrum()
	rosterKey := string(dbmodels.NewSpaceItemID(spaceID, memberID))
	if _, ok := scrum.Contacts[rosterKey]; !ok {
		t.Errorf("GetScrum (empty): member %q not in roster; contacts=%v", rosterKey, scrum.Contacts)
	}
	if status := scrum.Statuses[memberID]; status != nil && len(status.ByType["todo"]) != 0 {
		t.Errorf("GetScrum (empty): expected no todo tasks, got %+v", status.ByType["todo"])
	}

	// 3. AddTask via the real facade.
	if _, err := facade4scrumus.AddTask(ctx1, facade4scrumus.AddTaskRequest{
		TaskRequest: newTaskRequest(spaceID, meetingID, memberID, "todo", "t1"),
		Title:       "Ship the standup",
	}); err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}

	// 4. GetScrum again: the task is now visible for the member.
	assertTodoTask(t, getScrum().Statuses[memberID], "Ship the standup")

	// 5. Read the canonical document straight from the emulator and assert the task
	//    persisted at spaces/{spaceID}/ext/scrumus/meetings/{meetingID}.
	stored := readScrumDoc(t, spaceID, meetingID)
	assertTodoTask(t, stored.Statuses[memberID], "Ship the standup")
	t.Logf("canonical scrum doc verified at spaces/%s/ext/scrumus/meetings/%s", spaceID, meetingID)

	// Grab the id the todo task was persisted with (AddTask mints a random id when
	// the request omits one — but here we passed "t1").
	todoTask := findTaskByTitle(t, stored.Statuses[memberID].ByType["todo"], "Ship the standup")

	// 6. Mark the task complete: it moves from the member's "todo" array into the
	//    "done" array.
	if err := facade4scrumus.SetTaskCompletion(ctx1, facade4scrumus.SetTaskCompletionRequest{
		SetCompletionTaskRequest: facade4scrumus.SetCompletionTaskRequest{
			TaskRequest: newTaskRequest(spaceID, meetingID, memberID, "", todoTask.ID),
		},
		IsCompleted: true,
	}); err != nil {
		t.Fatalf("SetTaskCompletion(true) failed: %v", err)
	}

	// 7. Canonical doc: the task is now under "done", not "todo".
	stored = readScrumDoc(t, spaceID, meetingID)
	assertNoTaskWithID(t, stored.Statuses[memberID].ByType["todo"], todoTask.ID, "todo after completion")
	if got := findTaskByTitle(t, stored.Statuses[memberID].ByType["done"], "Ship the standup"); got.ID != todoTask.ID {
		t.Errorf("completed task id mismatch: want %q, got %q", todoTask.ID, got.ID)
	}
	t.Logf("task %q moved todo->done in canonical doc", todoTask.ID)

	// 8. Un-complete: the task moves back from "done" to "todo".
	if err := facade4scrumus.SetTaskCompletion(ctx1, facade4scrumus.SetTaskCompletionRequest{
		SetCompletionTaskRequest: facade4scrumus.SetCompletionTaskRequest{
			TaskRequest: newTaskRequest(spaceID, meetingID, memberID, "", todoTask.ID),
		},
		IsCompleted: false,
	}); err != nil {
		t.Fatalf("SetTaskCompletion(false) failed: %v", err)
	}

	stored = readScrumDoc(t, spaceID, meetingID)
	assertNoTaskWithID(t, stored.Statuses[memberID].ByType["done"], todoTask.ID, "done after un-completion")
	assertTodoTask(t, stored.Statuses[memberID], "Ship the standup")
	t.Logf("task %q moved done->todo in canonical doc", todoTask.ID)
}

func findTaskByTitle(t *testing.T, tasks []*dbo4scrumus.Task, wantTitle string) *dbo4scrumus.Task {
	t.Helper()
	for _, task := range tasks {
		if task.Title == wantTitle {
			return task
		}
	}
	t.Fatalf("task %q not found among %d tasks: %+v", wantTitle, len(tasks), tasks)
	return nil
}

func assertNoTaskWithID(t *testing.T, tasks []*dbo4scrumus.Task, id, where string) {
	t.Helper()
	for _, task := range tasks {
		if task.ID == id {
			t.Errorf("task id %q unexpectedly present in %s: %+v", id, where, tasks)
			return
		}
	}
}

func newTaskRequest(spaceID coretypes.SpaceID, meetingID, memberID, taskType, taskID string) facade4scrumus.TaskRequest {
	var r facade4scrumus.TaskRequest
	r.SpaceID = spaceID
	r.MeetingID = meetingID
	r.ContactID = memberID
	r.Type = taskType
	r.Task = taskID
	return r
}

func assertTodoTask(t *testing.T, status *dbo4scrumus.MemberStatus, wantTitle string) {
	t.Helper()
	if status == nil {
		t.Fatalf("member status is nil, want a %q todo task", wantTitle)
	}
	tasks := status.ByType["todo"]
	for _, task := range tasks {
		if task.Title == wantTitle {
			return
		}
	}
	t.Errorf("todo task %q not found; got %d todo tasks: %+v", wantTitle, len(tasks), tasks)
}
