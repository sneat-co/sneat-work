package contract4meetingus

import "testing"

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
