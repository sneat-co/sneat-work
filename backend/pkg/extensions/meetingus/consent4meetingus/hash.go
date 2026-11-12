package consent4meetingus

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// SettingActor is who set the group's missed-member setting.
type SettingActor string

// Setting actors.
const (
	ActorMentor  SettingActor = "mentor"
	ActorCreator SettingActor = "creator"
)

// GrantRoute is a way a missed member's request to watch can be granted.
type GrantRoute string

// Grant routes.
const (
	RouteAllParticipants GrantRoute = "all_participants"
	RouteGroupAdmin      GrantRoute = "group_admin"
)

// Viewer is a class of people who can watch a recording.
type Viewer string

// Viewers.
const (
	ViewerParticipants       Viewer = "participants"
	ViewerMissedMembers      Viewer = "missed_members"
	ViewerModeratorsOnReport Viewer = "moderators_on_report"
)

// DisclosureFields is everything a person is told before consenting.
// Changing any field changes the hash.
type DisclosureFields struct {
	Version             int
	Kind                Kind
	MissedMemberSharing bool         // the group's setting
	SettingActor        SettingActor // who set it (empty for one-to-one)
	GrantRoutes         []GrantRoute // both ways access can be granted (empty for one-to-one)
	Viewers             []Viewer     // who can watch
	RetentionDays       int          // deletion after this many days (30)
}

// HashDisclosure returns the stable hash of the fields.
//
// Canonical encoding (v1), hashed with SHA-256 and rendered as lowercase hex:
// the line "consent4meetingus.disclosure.v1", then one line per field in the
// fixed order version, kind, sharing, actor, routes, viewers, retention.
// Strings are length-prefixed ("name=<len>:<value>") so no value can imitate
// another field; booleans are 1/0; lists are encoded as a count followed by
// length-prefixed elements, sorted, so list order does not matter. Nothing
// else (maps, timestamps, locale) takes part.
func HashDisclosure(f DisclosureFields) string {
	var b strings.Builder
	b.WriteString("consent4meetingus.disclosure.v1\n")
	fmt.Fprintf(&b, "version=%d\n", f.Version)
	writeStr(&b, "kind", string(f.Kind))
	sharing := 0
	if f.MissedMemberSharing {
		sharing = 1
	}
	fmt.Fprintf(&b, "sharing=%d\n", sharing)
	writeStr(&b, "actor", string(f.SettingActor))
	routes := make([]string, len(f.GrantRoutes))
	for i, r := range f.GrantRoutes {
		routes[i] = string(r)
	}
	writeList(&b, "routes", routes)
	viewers := make([]string, len(f.Viewers))
	for i, v := range f.Viewers {
		viewers[i] = string(v)
	}
	writeList(&b, "viewers", viewers)
	fmt.Fprintf(&b, "retention=%d\n", f.RetentionDays)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func writeStr(b *strings.Builder, name, v string) {
	fmt.Fprintf(b, "%s=%d:%s\n", name, len(v), v)
}

func writeList(b *strings.Builder, name string, vs []string) {
	slices.Sort(vs)
	fmt.Fprintf(b, "%s=[%d\n", name, len(vs))
	for _, v := range vs {
		fmt.Fprintf(b, "%d:%s\n", len(v), v)
	}
}

// Validate checks the fields describe a coherent disclosure variant:
// one-to-one has no missed-member sharing, setting actor or grant routes.
func (f DisclosureFields) Validate() error {
	if f.Version <= 0 || f.RetentionDays <= 0 {
		return ErrInvalidDisclosure
	}
	hasMissed := slices.Contains(f.Viewers, ViewerMissedMembers)
	switch f.Kind {
	case KindOneToOne:
		if f.MissedMemberSharing || hasMissed || f.SettingActor != "" || len(f.GrantRoutes) > 0 {
			return ErrInvalidDisclosure
		}
	case KindGroup:
		if f.SettingActor != ActorMentor && f.SettingActor != ActorCreator {
			return ErrInvalidDisclosure
		}
		if !slices.Contains(f.GrantRoutes, RouteAllParticipants) || !slices.Contains(f.GrantRoutes, RouteGroupAdmin) {
			return ErrInvalidDisclosure
		}
		if f.MissedMemberSharing != hasMissed {
			return ErrInvalidDisclosure
		}
	default:
		return ErrInvalidDisclosure
	}
	return nil
}

// NewDisclosure validates the fields and returns the Disclosure to record.
func NewDisclosure(f DisclosureFields) (Disclosure, error) {
	if err := f.Validate(); err != nil {
		return Disclosure{}, err
	}
	return Disclosure{Version: f.Version, Hash: HashDisclosure(f), Kind: f.Kind}, nil
}
