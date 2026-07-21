package dbo4retrospectus

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRetroItem_FieldTags pins the Firestore/JSON field names of RetroItem.
// Background: RetroItem.ID was previously mis-tagged as "ContactID" and RetroItem.By
// was firestore-tagged "id" — a rename artifact cleaned up in phase 1 (PR #206). The
// frontend IRetroItem contract addresses these as "id" and "by". This regression guard
// fails loudly if the artifact tags are ever reintroduced.
func TestRetroItem_FieldTags(t *testing.T) {
	tests := []struct {
		field         string
		wantFirestore string
		wantJSON      string
	}{
		{"ID", "id", "id"},
		{"Type", "type,omitempty", "type,omitempty"},
		{"Title", "title,omitempty", "title,omitempty"},
		{"Created", "created", "created"},
		{"By", "by,omitempty", "by,omitempty"},
		{"Children", "children,omitempty", "children,omitempty"},
		{"VotesByUser", "votesByUser,omitempty", "votesByUser,omitempty"},
	}
	rt := reflect.TypeOf(RetroItem{})
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			f, ok := rt.FieldByName(tt.field)
			if !assert.Truef(t, ok, "RetroItem has no field %q", tt.field) {
				return
			}
			assert.Equalf(t, tt.wantFirestore, f.Tag.Get("firestore"),
				"RetroItem.%s firestore tag", tt.field)
			assert.Equalf(t, tt.wantJSON, f.Tag.Get("json"),
				"RetroItem.%s json tag", tt.field)
		})
	}

	// Explicit guard: the "ContactID" artifact must never reappear on any RetroItem tag.
	for i := 0; i < rt.NumField(); i++ {
		tag := string(rt.Field(i).Tag)
		assert.NotContainsf(t, tag, "ContactID", "RetroItem.%s must not carry the ContactID artifact", rt.Field(i).Name)
	}
}

// TestRetroUser_FieldTags pins the author (By) sub-record field names.
func TestRetroUser_FieldTags(t *testing.T) {
	tests := []struct {
		field         string
		wantFirestore string
		wantJSON      string
	}{
		{"UserID", "userId", "userId"},
		{"Title", "title", "title"},
	}
	rt := reflect.TypeOf(RetroUser{})
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			f, ok := rt.FieldByName(tt.field)
			if !assert.Truef(t, ok, "RetroUser has no field %q", tt.field) {
				return
			}
			assert.Equalf(t, tt.wantFirestore, f.Tag.Get("firestore"), "RetroUser.%s firestore tag", tt.field)
			assert.Equalf(t, tt.wantJSON, f.Tag.Get("json"), "RetroUser.%s json tag", tt.field)
		})
	}
}
