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
	RetentionDays       int          // deletion after this many days
	// SettingActorRef is the opaque reference of the person who can change
	// the setting and approve access alone (mentor or creator). Only its
	// SHA-256 enters the hash: if that person changes, the disclosure
	// changes and consents lapse. Empty for one-to-one.
	SettingActorRef string
	// Wording identifies the prompt text (template id + version + text
	// digest) and Locale its language. A wording or locale change changes
	// the hash.
	Wording string
	Locale  string
}

// HashDisclosure returns the stable hash of the fields. Whoever changes any
// field MUST also issue a new, higher Disclosure.Version for the series.
//
// Canonical encoding (v2), hashed with SHA-256 and rendered as lowercase hex:
// the line "consent4meetingus.disclosure.v2", then one line per field in the
// fixed order version, kind, sharing, actor, actorref (SHA-256 hex of the
// opaque ref, or empty), routes, viewers, retention, wording, locale.
// Strings are length-prefixed ("name=<len>:<value>") so no value can imitate
// another field; booleans are 1/0; lists are encoded as a count followed by
// length-prefixed elements, sorted, so list order does not matter. Nothing
// else (maps, timestamps, locale) takes part.
func HashDisclosure(f DisclosureFields) string {
	var b strings.Builder
	b.WriteString("consent4meetingus.disclosure.v2\n")
	fmt.Fprintf(&b, "version=%d\n", f.Version)
	writeStr(&b, "kind", string(f.Kind))
	sharing := 0
	if f.MissedMemberSharing {
		sharing = 1
	}
	fmt.Fprintf(&b, "sharing=%d\n", sharing)
	writeStr(&b, "actor", string(f.SettingActor))
	ref := ""
	if f.SettingActorRef != "" {
		s := sha256.Sum256([]byte(f.SettingActorRef))
		ref = hex.EncodeToString(s[:])
	}
	writeStr(&b, "actorref", ref)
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
	writeStr(&b, "wording", f.Wording)
	writeStr(&b, "locale", f.Locale)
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

// MaxRetentionDays is the upper bound accepted for the product's retention.
const MaxRetentionDays = 365

// Validate checks the fields describe a coherent disclosure variant.
// retentionDays is the product's retention (30), supplied by the caller; the
// fields must state exactly that value, and it must be within 1..MaxRetentionDays.
// Viewers and grant routes must be exactly the defined sets: a group
// discloses participants and moderators-on-report, plus missed members iff
// the setting allows; both grant routes. One-to-one has no missed-member
// sharing, setting actor, actor ref or grant routes.
func (f DisclosureFields) Validate(retentionDays int) error {
	if retentionDays < 1 || retentionDays > MaxRetentionDays || f.RetentionDays != retentionDays ||
		f.Version <= 0 || f.Wording == "" || f.Locale == "" || len(f.Locale) > 35 {
		return ErrInvalidDisclosure
	}
	want := []Viewer{ViewerParticipants, ViewerModeratorsOnReport}
	switch f.Kind {
	case KindOneToOne:
		if f.MissedMemberSharing || f.SettingActor != "" || f.SettingActorRef != "" || len(f.GrantRoutes) > 0 {
			return ErrInvalidDisclosure
		}
	case KindGroup:
		if f.SettingActor != ActorMentor && f.SettingActor != ActorCreator || f.SettingActorRef == "" {
			return ErrInvalidDisclosure
		}
		routes := slices.Clone(f.GrantRoutes)
		slices.Sort(routes)
		if !slices.Equal(routes, []GrantRoute{RouteAllParticipants, RouteGroupAdmin}) {
			return ErrInvalidDisclosure
		}
		if f.MissedMemberSharing {
			want = append(want, ViewerMissedMembers)
		}
	default:
		return ErrInvalidDisclosure
	}
	viewers := slices.Clone(f.Viewers)
	slices.Sort(viewers)
	slices.Sort(want)
	if !slices.Equal(viewers, want) {
		return ErrInvalidDisclosure
	}
	return nil
}

// NewDisclosure validates the fields (see Validate) and returns the
// Disclosure to record.
func NewDisclosure(f DisclosureFields, retentionDays int) (Disclosure, error) {
	if err := f.Validate(retentionDays); err != nil {
		return Disclosure{}, err
	}
	return Disclosure{Version: f.Version, Hash: HashDisclosure(f), Kind: f.Kind}, nil
}
