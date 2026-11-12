package consent4meetingus_test

import (
	"errors"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

const retention = 30

func groupFields() c.DisclosureFields {
	return c.DisclosureFields{
		Version: 3, Kind: c.KindGroup, MissedMemberSharing: true, SettingActor: c.ActorMentor, SettingActorRef: "user-mentor-1",
		GrantRoutes:   []c.GrantRoute{c.RouteAllParticipants, c.RouteGroupAdmin},
		Viewers:       []c.Viewer{c.ViewerParticipants, c.ViewerMissedMembers, c.ViewerModeratorsOnReport},
		RetentionDays: retention, Wording: "recording-consent-v1:abc123", Locale: "en-IE",
	}
}

func TestHashDisclosure_StableAndSensitive(t *testing.T) {
	h := c.HashDisclosure(groupFields())
	if len(h) != 64 || h != c.HashDisclosure(groupFields()) {
		t.Fatalf("hash not stable: %q", h)
	}
	// Golden value pins the canonical encoding (v2); changing it invalidates
	// every stored consent, so it needs a new encoding line and a new Version.
	const golden = "b3dee7720cb762cb9f96570227b711d7d29df3223c3b80532df3138750b70aa7"
	if h != golden {
		t.Fatalf("encoding changed: %s", h)
	}
	mut := map[string]func(*c.DisclosureFields){
		"version":   func(f *c.DisclosureFields) { f.Version++ },
		"kind":      func(f *c.DisclosureFields) { f.Kind = c.KindOneToOne },
		"sharing":   func(f *c.DisclosureFields) { f.MissedMemberSharing = false },
		"actor":     func(f *c.DisclosureFields) { f.SettingActor = c.ActorCreator },
		"actorref":  func(f *c.DisclosureFields) { f.SettingActorRef = "user-mentor-2" },
		"routes":    func(f *c.DisclosureFields) { f.GrantRoutes = f.GrantRoutes[:1] },
		"viewers":   func(f *c.DisclosureFields) { f.Viewers = f.Viewers[:2] },
		"retention": func(f *c.DisclosureFields) { f.RetentionDays = 31 },
		"wording":   func(f *c.DisclosureFields) { f.Wording = "recording-consent-v2:def456" },
		"locale":    func(f *c.DisclosureFields) { f.Locale = "ga-IE" },
	}
	for name, m := range mut {
		f := groupFields()
		m(&f)
		if c.HashDisclosure(f) == h {
			t.Errorf("hash insensitive to %s", name)
		}
	}
	f := groupFields()
	f.SettingActorRef = ""
	if c.HashDisclosure(f) == h {
		t.Error("empty actor ref must differ")
	}
}

func TestHashDisclosure_ListOrderAndAmbiguity(t *testing.T) {
	a, b := groupFields(), groupFields()
	b.Viewers = []c.Viewer{c.ViewerModeratorsOnReport, c.ViewerParticipants, c.ViewerMissedMembers}
	b.GrantRoutes = []c.GrantRoute{c.RouteGroupAdmin, c.RouteAllParticipants}
	if c.HashDisclosure(a) != c.HashDisclosure(b) {
		t.Error("list order must not matter")
	}
	x, y := groupFields(), groupFields()
	x.Viewers = []c.Viewer{"a", "bc"}
	y.Viewers = []c.Viewer{"ab", "c"}
	if c.HashDisclosure(x) == c.HashDisclosure(y) {
		t.Error("length-prefixing must separate list elements")
	}
	in := []c.Viewer{"z", "a"}
	f := groupFields()
	f.Viewers = in
	c.HashDisclosure(f)
	if in[0] != "z" {
		t.Error("input mutated")
	}
}

func TestValidateAndNewDisclosure(t *testing.T) {
	oneToOne := func() c.DisclosureFields {
		return c.DisclosureFields{Version: 1, Kind: c.KindOneToOne, Viewers: []c.Viewer{c.ViewerParticipants, c.ViewerModeratorsOnReport},
			RetentionDays: retention, Wording: "recording-consent-121-v1:abc", Locale: "en-IE"}
	}
	mod := func(f func(*c.DisclosureFields)) func() c.DisclosureFields {
		return func() c.DisclosureFields { g := groupFields(); f(&g); return g }
	}
	mod1 := func(f func(*c.DisclosureFields)) func() c.DisclosureFields {
		return func() c.DisclosureFields { g := oneToOne(); f(&g); return g }
	}
	tests := []struct {
		name string
		f    func() c.DisclosureFields
		ret  int
		ok   bool
	}{
		{"group ok", groupFields, retention, true},
		{"group sharing off ok", mod(func(f *c.DisclosureFields) {
			f.MissedMemberSharing = false
			f.Viewers = []c.Viewer{c.ViewerParticipants, c.ViewerModeratorsOnReport}
		}), retention, true},
		{"group creator ok", mod(func(f *c.DisclosureFields) { f.SettingActor = c.ActorCreator }), retention, true},
		{"one-to-one ok", oneToOne, retention, true},
		{"bad version", mod(func(f *c.DisclosureFields) { f.Version = 0 }), retention, false},
		{"retention differs from product", groupFields, 60, false},
		{"retention 3650 even if product says so", mod(func(f *c.DisclosureFields) { f.RetentionDays = 3650 }), 3650, false},
		{"retention zero", mod(func(f *c.DisclosureFields) { f.RetentionDays = 0 }), 0, false},
		{"fields retention wrong", mod(func(f *c.DisclosureFields) { f.RetentionDays = 3650 }), retention, false},
		{"no wording", mod(func(f *c.DisclosureFields) { f.Wording = "" }), retention, false},
		{"no locale", mod(func(f *c.DisclosureFields) { f.Locale = "" }), retention, false},
		{"locale too long", mod(func(f *c.DisclosureFields) { f.Locale = "0123456789012345678901234567890123456" }), retention, false},
		{"bad kind", mod(func(f *c.DisclosureFields) { f.Kind = "x" }), retention, false},
		{"group no actor", mod(func(f *c.DisclosureFields) { f.SettingActor = "" }), retention, false},
		{"group unknown actor", mod(func(f *c.DisclosureFields) { f.SettingActor = "moderator" }), retention, false},
		{"group no actor ref", mod(func(f *c.DisclosureFields) { f.SettingActorRef = "" }), retention, false},
		{"group one route", mod(func(f *c.DisclosureFields) { f.GrantRoutes = []c.GrantRoute{c.RouteGroupAdmin} }), retention, false},
		{"group extra route", mod(func(f *c.DisclosureFields) { f.GrantRoutes = append(f.GrantRoutes, "anyone") }), retention, false},
		{"group duplicate route", mod(func(f *c.DisclosureFields) {
			f.GrantRoutes = []c.GrantRoute{c.RouteGroupAdmin, c.RouteGroupAdmin}
		}), retention, false},
		{"public viewer", mod(func(f *c.DisclosureFields) { f.Viewers = []c.Viewer{"public"} }), retention, false},
		{"extra viewer", mod(func(f *c.DisclosureFields) { f.Viewers = append(f.Viewers, "public") }), retention, false},
		{"missing moderators viewer", mod(func(f *c.DisclosureFields) {
			f.Viewers = []c.Viewer{c.ViewerParticipants, c.ViewerMissedMembers}
		}), retention, false},
		{"group sharing mismatch", mod(func(f *c.DisclosureFields) { f.MissedMemberSharing = false }), retention, false},
		{"group missed viewer absent", mod(func(f *c.DisclosureFields) {
			f.Viewers = []c.Viewer{c.ViewerParticipants, c.ViewerModeratorsOnReport}
		}), retention, false},
		{"121 sharing", mod1(func(f *c.DisclosureFields) { f.MissedMemberSharing = true }), retention, false},
		{"121 missed viewer", mod1(func(f *c.DisclosureFields) { f.Viewers = append(f.Viewers, c.ViewerMissedMembers) }), retention, false},
		{"121 actor", mod1(func(f *c.DisclosureFields) { f.SettingActor = c.ActorMentor }), retention, false},
		{"121 actor ref", mod1(func(f *c.DisclosureFields) { f.SettingActorRef = "x" }), retention, false},
		{"121 routes", mod1(func(f *c.DisclosureFields) { f.GrantRoutes = []c.GrantRoute{c.RouteGroupAdmin} }), retention, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.f()
			d, err := c.NewDisclosure(f, tt.ret)
			if tt.ok {
				if err != nil || d.Hash != c.HashDisclosure(f) || d.Version != f.Version || d.Kind != f.Kind {
					t.Fatalf("got %+v %v", d, err)
				}
				return
			}
			if !errors.Is(err, c.ErrInvalidDisclosure) || d != (c.Disclosure{}) {
				t.Fatalf("got %+v %v", d, err)
			}
		})
	}
	if c.ErrInvalidDisclosure.Error() == "" {
		t.Fatal("empty error text")
	}
}
