package contract4meetingus

import (
	"errors"
	"slices"
)

// Show kinds (AskStage). The roles rule (owner, 2026-11-16, "Yes, roles
// rule"): a person's kind in a show room MIRRORS the role their contact holds
// on the show in Calendarius (rolesOfItem: host, moderator, speaker;
// calendarius dbo4calendarius/participant_role.go). The product reads the
// role through the Calendarius show-role resolver at every authorisation, so
// the kind is set at entry, rechecked on every reconnect, and removing the
// role blocks re-entry. Nothing beyond the mirrored value is stored. A
// caller (queued) is never in the room; a guest is a speaker. KindOrganizer
// is Calendarius's "organizer": the Space's owner or admin, who enters
// backstage (owner, Q2, 2026-11-16) without holding a show role.
const (
	KindHost      ParticipantKind = "host"
	KindModerator ParticipantKind = "moderator"
	KindSpeaker   ParticipantKind = "speaker"
	KindOrganizer ParticipantKind = "organizer"
	// KindViewer is a view-only show participant (askstage spec
	// video-without-stream): their token can receive but never send, and
	// they start with camera and microphone off. A viewer is never on air,
	// never a speaker and never passes the broadcast gate. ShowKinds does not
	// include it: a show binding that admits viewers lists it explicitly
	// (append(ShowKinds(), KindViewer)).
	KindViewer ParticipantKind = "viewer"
)

// MaxKindSet bounds a KindSet: every known kind once.
const MaxKindSet = 7

// ErrInvalidKind: an unknown participant kind, or a kind set with an
// unknown or repeated kind or more than MaxKindSet entries.
var ErrInvalidKind = errors.New("meetingus: invalid participant kind")

// GroupKinds are the group-call kinds (CommittedMe): member and mentor. It is
// what a binding admits when it names no kinds.
func GroupKinds() []ParticipantKind { return []ParticipantKind{KindMember, KindMentor} }

// ShowKinds are the show kinds: host, moderator, speaker and organizer.
func ShowKinds() []ParticipantKind {
	return []ParticipantKind{KindHost, KindModerator, KindSpeaker, KindOrganizer}
}

// Validate accepts only a known kind.
func (k ParticipantKind) Validate() error {
	switch k {
	case KindMember, KindMentor, KindHost, KindModerator, KindSpeaker, KindOrganizer, KindViewer:
		return nil
	}
	return ErrInvalidKind
}

// ViewOnly reports whether the kind may only watch and listen (KindViewer).
func (k ParticipantKind) ViewOnly() bool { return k == KindViewer }

// KindSet is the set of kinds a product's room admits. Empty means
// GroupKinds, so a product that names none keeps the member and mentor
// behaviour.
type KindSet []ParticipantKind

// Validate checks at most MaxKindSet known, distinct kinds.
func (s KindSet) Validate() error {
	if len(s) > MaxKindSet {
		return ErrInvalidKind
	}
	for i, k := range s {
		if k.Validate() != nil || slices.Contains(s[:i], k) {
			return ErrInvalidKind
		}
	}
	return nil
}

// Admits reports whether a decision of kind k is admissible under the set.
// An unknown kind is never admitted.
func (s KindSet) Admits(k ParticipantKind) bool {
	if k.Validate() != nil {
		return false
	}
	if len(s) == 0 {
		return slices.Contains(GroupKinds(), k)
	}
	return slices.Contains(s, k)
}
