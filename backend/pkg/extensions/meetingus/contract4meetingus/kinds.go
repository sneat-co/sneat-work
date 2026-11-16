package contract4meetingus

import (
	"errors"
	"slices"
)

// Show kinds (AskStage). They are the Calendarius show role names, so a show
// has one vocabulary: a guest is a speaker invited before the show, and a
// caller becomes a speaker when the host lets them in (backstage
// docs/askstage/VIDEO_ROOM_BUILD_PLAN.md, open question 5; a working default
// that awaits the owner).
const (
	KindHost      ParticipantKind = "host"
	KindModerator ParticipantKind = "moderator"
	KindSpeaker   ParticipantKind = "speaker"
)

// MaxKindSet bounds a KindSet: every known kind once.
const MaxKindSet = 5

// ErrInvalidKind: an unknown participant kind, or a kind set with an
// unknown or repeated kind or more than MaxKindSet entries.
var ErrInvalidKind = errors.New("meetingus: invalid participant kind")

// GroupKinds are the group-call kinds (CommittedMe): member and mentor. It is
// what a binding admits when it names no kinds.
func GroupKinds() []ParticipantKind { return []ParticipantKind{KindMember, KindMentor} }

// ShowKinds are the show kinds: host, moderator and speaker.
func ShowKinds() []ParticipantKind { return []ParticipantKind{KindHost, KindModerator, KindSpeaker} }

// Validate accepts only a known kind.
func (k ParticipantKind) Validate() error {
	switch k {
	case KindMember, KindMentor, KindHost, KindModerator, KindSpeaker:
		return nil
	}
	return ErrInvalidKind
}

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
