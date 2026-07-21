package dbo4scrumus

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestScrumField_Tags pins the JSON/Firestore field names of the scrum DBOs.
//
// Background: several scrum fields carried rename-artifact tags that diverged
// both from the frontend contract (@sneat/ext-scrumspace-scrummodels) and from
// the facade's own update paths — the "ContactID-class disease":
//   - MemberStatus.Member was tagged "members" (plural) while the field is
//     singular and the frontend IStatus.member is singular;
//   - Scrum.ScrumIDs was tagged "scrumIDs" while the facade wrote updates to
//     "scrumIds.next" and the frontend IScrumDbo.scrumIds is lower-cased.
//
// These guards fail loudly if the artifact tags are ever reintroduced.
func TestScrumField_Tags(t *testing.T) {
	assertTags := func(t *testing.T, rt reflect.Type, field, wantJSON, wantFirestore string) {
		t.Helper()
		f, ok := rt.FieldByName(field)
		if !assert.Truef(t, ok, "%s has no field %q", rt.Name(), field) {
			return
		}
		assert.Equalf(t, wantJSON, f.Tag.Get("json"), "%s.%s json tag", rt.Name(), field)
		assert.Equalf(t, wantFirestore, f.Tag.Get("firestore"), "%s.%s firestore tag", rt.Name(), field)
	}

	t.Run("MemberStatus", func(t *testing.T) {
		rt := reflect.TypeOf(MemberStatus{})
		assertTags(t, rt, "Member", "member", "member")
		assertTags(t, rt, "ByType", "byType,omitempty", "byType,omitempty")
		assertTags(t, rt, "Metrics", "metrics,omitempty", "metrics,omitempty")
	})

	t.Run("Scrum", func(t *testing.T) {
		rt := reflect.TypeOf(Scrum{})
		assertTags(t, rt, "ScrumIDs", "scrumIds,omitempty", "scrumIds,omitempty")
		assertTags(t, rt, "RisksCount", "risksCount,omitempty", "risksCount,omitempty")
		assertTags(t, rt, "QuestionsCount", "questionsCount,omitempty", "questionsCount,omitempty")
		assertTags(t, rt, "Statuses", "statuses,omitempty", "statuses,omitempty")
	})

	t.Run("Task", func(t *testing.T) {
		rt := reflect.TypeOf(Task{})
		assertTags(t, rt, "ID", "id", "id")
		assertTags(t, rt, "Title", "title", "title")
		assertTags(t, rt, "ThumbUps", "thumbUps,omitempty", "thumbUps,omitempty")
		assertTags(t, rt, "Comments", "comments,omitempty", "comments,omitempty")
	})

	t.Run("Comment", func(t *testing.T) {
		rt := reflect.TypeOf(Comment{})
		assertTags(t, rt, "ID", "id", "id")
		assertTags(t, rt, "Message", "message", "message")
		assertTags(t, rt, "By", "by,omitempty", "by,omitempty")
	})

	t.Run("ScrumMember", func(t *testing.T) {
		rt := reflect.TypeOf(ScrumMember{})
		assertTags(t, rt, "ID", "id", "id")
		assertTags(t, rt, "Title", "title", "title")
	})

	t.Run("ScrumIDs", func(t *testing.T) {
		rt := reflect.TypeOf(ScrumIDs{})
		assertTags(t, rt, "Prev", "prev,omitempty", "prev,omitempty")
		assertTags(t, rt, "Next", "next,omitempty", "next,omitempty")
	})

	// Explicit guard: the "ContactID"/"members" artifacts must never reappear on
	// any MemberStatus or Scrum tag.
	for _, rt := range []reflect.Type{reflect.TypeOf(MemberStatus{}), reflect.TypeOf(Scrum{})} {
		for i := 0; i < rt.NumField(); i++ {
			tag := string(rt.Field(i).Tag)
			assert.NotContainsf(t, tag, "ContactID", "%s.%s must not carry the ContactID artifact", rt.Name(), rt.Field(i).Name)
		}
	}
}
