package room4meetingus

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
)

const (
	roomsCollection      = "rooms"
	epochsCollection     = "epochs"
	admissionsCollection = "admissions"
	attemptsCollection   = "entryAttempts"
	locatorsCollection   = "roomLocators"
	// credentialLogCollection holds retired credential entries of an epoch.
	credentialLogCollection = "credentialLog"
	// connectionsCollection holds one connection-history document per alias of an epoch.
	connectionsCollection = "connections"
	// revocationsCollection holds one revocation per revoked user of a room (C3).
	revocationsCollection = "revocations"
	// attendeesCollection holds one attendee record per person of a room
	// who has something to record (AskStage sheet C).
	attendeesCollection = "attendees"
	// sweepsCollection is the lifecycle work queue (one record per epoch with work due).
	sweepsCollection = "roomSweeps"
	// parkedSweepsCollection holds queue rows Tick could not sweep (dead letters).
	parkedSweepsCollection = "roomSweepsParked"
)

// RevocationKey is .../rooms/{id}/revocations/{userID}.
func RevocationKey(l Location, userID string) *record.Key {
	return record.NewKeyWithParentAndID(RoomKey(l), revocationsCollection, userID)
}

// AttendeeKey is .../rooms/{id}/attendees/{userID}.
func AttendeeKey(l Location, userID string) *record.Key {
	return record.NewKeyWithParentAndID(RoomKey(l), attendeesCollection, userID)
}

// SweepKey is ext/meetingus/roomSweeps/{digest(product, space, meeting, epoch)}.
func SweepKey(l Location, epoch int) *record.Key {
	return record.NewKeyWithParentAndID(extKey(), sweepsCollection, sweepID(l, epoch))
}

// ParkedSweepKey is ext/meetingus/roomSweepsParked/{id}: a dead-lettered queue row.
func ParkedSweepKey(id string) *record.Key {
	return record.NewKeyWithParentAndID(extKey(), parkedSweepsCollection, id)
}

func sweepID(l Location, epoch int) string {
	return digest("sweep", string(l.Product), string(l.SpaceID), l.MeetingID, strconv.Itoa(epoch))[:40]
}

var (
	productPattern   = regexp.MustCompile(`^[a-z][a-z0-9]{1,31}$`)
	idPattern        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	accountPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// Location names one room: the product's meeting in a space.
type Location struct {
	Product   coretypes.ExtID
	SpaceID   coretypes.SpaceID
	MeetingID string
}

// valid: every key of l can be built. The space id must also be one a space
// key accepts (coretypes.ValidateSpaceID: dbo4spaceus panics on any other,
// for example one with a hyphen), so no entry point
// that validates a Location ever reaches a panicking key builder.
func (l Location) valid() bool {
	return productPattern.MatchString(string(l.Product)) && idPattern.MatchString(string(l.SpaceID)) &&
		coretypes.ValidateSpaceID(l.SpaceID) == nil && idPattern.MatchString(l.MeetingID)
}

// RoomKey is spaces/{s}/ext/meetingus/rooms/{product~meetingID}. The product
// cannot contain "~", so the id is unambiguous.
func RoomKey(l Location) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(l.SpaceID, const4meetingus.ExtensionID, roomsCollection, string(l.Product)+"~"+l.MeetingID)
}

// EpochKey is the gate document of an epoch.
func EpochKey(l Location, epoch int) *record.Key {
	return record.NewKeyWithParentAndID(RoomKey(l), epochsCollection, strconv.Itoa(epoch))
}

// AdmissionKey is an admission of an epoch.
func AdmissionKey(l Location, epoch int, admissionID string) *record.Key {
	return record.NewKeyWithParentAndID(EpochKey(l, epoch), admissionsCollection, admissionID)
}

// AttemptKey is ext/meetingus/entryAttempts/{attemptID}: a neutral path keyed
// by the user, independent of the (unconfirmed) space the client named.
func AttemptKey(attemptID string) *record.Key {
	return record.NewKeyWithParentAndID(extKey(), attemptsCollection, attemptID)
}

// CredentialLogKey is .../epochs/{e}/credentialLog/{admissionID}: a retired
// credential ledger entry moved out of the gate.
func CredentialLogKey(l Location, epoch int, admissionID string) *record.Key {
	return record.NewKeyWithParentAndID(EpochKey(l, epoch), credentialLogCollection, admissionID)
}

// ConnectionsKey is .../epochs/{e}/connections/{alias}: the connection
// history of one alias (one person) in the epoch.
func ConnectionsKey(l Location, epoch int, alias string) *record.Key {
	return record.NewKeyWithParentAndID(EpochKey(l, epoch), connectionsCollection, alias)
}

// ExtKey is ext/meetingus: the parent of the module's neutral (space-less) collections.
func ExtKey() *record.Key { return extKey() }

func extKey() *record.Key { return record.NewKeyWithID("ext", string(const4meetingus.ExtensionID)) }

// LocatorKey is ext/meetingus/roomLocators/{digest(account, mode, room)}.
func LocatorKey(account, mode, roomName string) *record.Key {
	return record.NewKeyWithParentAndID(extKey(), locatorsCollection,
		digest("locator", account, mode, roomName))
}

// AttemptID is the per-user id of a request, "{userID}~{requestID}": two
// users sending the same request id never share an attempt or an admission.
// Both parts are validated ([A-Za-z0-9_-]), so "~" is unambiguous.
func AttemptID(userID, requestID string) string { return userID + "~" + requestID }

// digest is SHA-256 (hex) over length-prefixed parts, so no two part lists collide.
func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p)) + ":" + p))
	}
	return hex.EncodeToString(h.Sum(nil))
}
