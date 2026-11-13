package contract4meetingus

import (
	"errors"
	"testing"
	"time"
)

func TestReasonClasses(t *testing.T) {
	policy := []Reason{ReasonNotFound, ReasonNotBooked, ReasonAcceptanceRequired, ReasonAcceptancePending, ReasonNotAcceptedStarted,
		ReasonSuspendedForFunding, ReasonOpensLater, ReasonEnded, ReasonMoved, ReasonCancelled, ReasonRevokedMisconduct, ReasonSkipped}
	for _, r := range policy {
		if r.Class() != ClassPolicy || !r.FromProduct() {
			t.Error(r)
		}
	}
	if ReasonAuthorityUnavailable.Class() != ClassService || !ReasonAuthorityUnavailable.FromProduct() {
		t.Error(ReasonAuthorityUnavailable)
	}
	for r, want := range map[Reason]Class{ReasonRoleRefused: ClassPolicy, ReasonTooManyDevices: ClassPolicy,
		ReasonScheduleUnavailable: ClassService, ReasonProviderUnavailable: ClassService, ReasonStorageUnavailable: ClassService,
		ReasonAdmissionExpired: ClassService, ReasonDecisionExpired: ClassService, ReasonTokenTooShort: ClassService,
		ReasonRoomBusy: ClassService, ReasonRateLimited: ClassRetry, ReasonPresenceUnavailable: ClassService, ReasonCheckingDevices: ClassRetry} {
		if r.Class() != want || r.FromProduct() {
			t.Error(r)
		}
	}
	if Reason("").Class() != "" || Reason("other").FromProduct() {
		t.Error("unknown reason classified")
	}
}

func TestPeerOrMentorRights(t *testing.T) {
	for _, tc := range []struct {
		kind      ParticipantKind
		connected bool
		mentorLed bool
		want      bool
	}{
		{KindMember, true, false, true},
		{KindMember, false, false, false},
		{KindMentor, true, false, false},
		{KindMentor, true, true, true},
		{KindMentor, false, true, false},
		{KindMember, true, true, false},
	} {
		got := PeerOrMentorRights(RecordingQuery{Kind: tc.kind, Connected: tc.connected}, tc.mentorLed)
		if got.CanRequest != tc.want || got.CanControl != tc.want {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

func TestRevocationReason(t *testing.T) {
	for r, want := range map[Reason]Reason{"": ReasonNotFound, ReasonRevokedMisconduct: ReasonRevokedMisconduct,
		ReasonNotFound: ReasonNotFound} {
		if got, ok := RevocationReason(r); !ok || got != want {
			t.Fatal(r, got, ok)
		}
	}
	// departure, a removal vote and a funding refusal are the entry
	// authority's answers, never revocations (D-310)
	for _, r := range []Reason{ReasonSuspendedForFunding, ReasonNotBooked, ReasonAcceptanceRequired, ReasonOpensLater, ReasonEnded,
		ReasonMoved, ReasonCancelled, ReasonAuthorityUnavailable, ReasonTooManyDevices, "unknown"} {
		if _, ok := RevocationReason(r); ok {
			t.Fatal(r)
		}
	}
}

func TestRoomOpenError(t *testing.T) {
	at := time.Date(2027, 1, 15, 9, 30, 0, 0, time.UTC)
	var err error = &RoomOpenError{ClosesAt: at}
	if !errors.Is(err, ErrRoomOpen) || errors.Is(err, errors.New("other")) || err.Error() != "meetingus: the room is open until 2027-01-15T09:30:00Z" {
		t.Fatal(err)
	}
}
