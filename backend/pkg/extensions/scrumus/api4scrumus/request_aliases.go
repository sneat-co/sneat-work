package api4scrumus

import (
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/facade4scrumus"
)

// The Angular frontend (@sneat/ext-scrumspace-scrummodels) posts task-shaped
// request bodies using the shared meeting/member contract field names:
//
//	{ "spaceID": ..., "meeting": ..., "memberID": ..., "type": ..., "task": ... }
//
// while the Go facade DTOs use the canonical persisted names "meetingID" and
// "contactID". These small alias structs let the HTTP layer accept the frontend
// field names (and, for forward-compatibility, the canonical ones too) without
// changing the shared facade4meetingus.Request contract used by other extensions.

// taskRequestAlias captures the frontend task-request identifier fields.
type taskRequestAlias struct {
	SpaceID string `json:"spaceID"`

	// Meeting id (scrum date, YYYY-MM-DD). Frontend sends "meeting"; the canonical
	// facade field is "meetingID" — accept either.
	Meeting   string `json:"meeting"`
	MeetingID string `json:"meetingID"`

	// Member/contact id. Frontend sends "memberID"; the canonical facade field is
	// "contactID" — accept either.
	MemberID  string `json:"memberID"`
	ContactID string `json:"contactID"`

	Type string `json:"type"`
	Task string `json:"task"`
}

// Validate satisfies facade.Request so these wire bodies can be passed to
// apicore.DecodeRequestBody. Real validation runs in the facade on the mapped
// canonical request, so this is intentionally a no-op at the decode stage.
func (v taskRequestAlias) Validate() error { return nil }

// meetingID returns the canonical meeting id, preferring the explicit "meetingID"
// field and falling back to the frontend "meeting" field.
func (v taskRequestAlias) meetingID() string {
	if v.MeetingID != "" {
		return v.MeetingID
	}
	return v.Meeting
}

// contactID returns the canonical contact id, preferring the explicit "contactID"
// field and falling back to the frontend "memberID" field.
func (v taskRequestAlias) contactID() string {
	if v.ContactID != "" {
		return v.ContactID
	}
	return v.MemberID
}

// toTaskRequest maps the wire alias into the canonical facade TaskRequest.
func (v taskRequestAlias) toTaskRequest() facade4scrumus.TaskRequest {
	return facade4scrumus.TaskRequest{
		Request: facade4meetingus.Request{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: coretypes.SpaceID(v.SpaceID)},
			MeetingID:    v.meetingID(),
		},
		ContactID: v.contactID(),
		Type:      v.Type,
		Task:      v.Task,
	}
}
