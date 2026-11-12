package consent4meetingus_test

import (
	"errors"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

func groupFields() c.DisclosureFields {
	return c.DisclosureFields{
		Version: 3, Kind: c.KindGroup, MissedMemberSharing: true, SettingActor: c.ActorMentor,
		GrantRoutes:   []c.GrantRoute{c.RouteAllParticipants, c.RouteGroupAdmin},
		Viewers:       []c.Viewer{c.ViewerParticipants, c.ViewerMissedMembers, c.ViewerModeratorsOnReport},
		RetentionDays: 30,
	}
}

func TestHashDisclosure_StableAndSensitive(t *testing.T) {
	base := groupFields()
	h := c.HashDisclosure(base)
	if len(h) != 64 || h != c.HashDisclosure(groupFields()) {
		t.Fatalf("hash not stable: %q", h)
	}
	// Golden value pins the canonical encoding; changing it invalidates all stored consents.
	const golden = "f870afa40682aede47b4031a2f42c63fd964eec9087ff4f3f96d665e2b649673"
	if h != golden {
		t.Fatalf("encoding changed: %s", h)
	}
	mut := map[string]func(*c.DisclosureFields){
		"version":   func(f *c.DisclosureFields) { f.Version++ },
		"kind":      func(f *c.DisclosureFields) { f.Kind = c.KindOneToOne },
		"sharing":   func(f *c.DisclosureFields) { f.MissedMemberSharing = false },
		"actor":     func(f *c.DisclosureFields) { f.SettingActor = c.ActorCreator },
		"routes":    func(f *c.DisclosureFields) { f.GrantRoutes = f.GrantRoutes[:1] },
		"viewers":   func(f *c.DisclosureFields) { f.Viewers = f.Viewers[:2] },
		"retention": func(f *c.DisclosureFields) { f.RetentionDays = 31 },
	}
	for name, m := range mut {
		f := groupFields()
		m(&f)
		if c.HashDisclosure(f) == h {
			t.Errorf("hash insensitive to %s", name)
		}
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
	// Input slices are not reordered.
	in := []c.Viewer{"z", "a"}
	f := groupFields()
	f.Viewers = in
	c.HashDisclosure(f)
	if in[0] != "z" {
		t.Error("input mutated")
	}
}

func TestValidateAndNewDisclosure(t *testing.T) {
	oneToOne := c.DisclosureFields{Version: 1, Kind: c.KindOneToOne, Viewers: []c.Viewer{c.ViewerParticipants, c.ViewerModeratorsOnReport}, RetentionDays: 30}
	tests := []struct {
		name string
		f    func() c.DisclosureFields
		ok   bool
	}{
		{"group ok", groupFields, true},
		{"group sharing off ok", func() c.DisclosureFields {
			f := groupFields()
			f.MissedMemberSharing = false
			f.Viewers = []c.Viewer{c.ViewerParticipants}
			return f
		}, true},
		{"one-to-one ok", func() c.DisclosureFields { return oneToOne }, true},
		{"bad version", func() c.DisclosureFields { f := groupFields(); f.Version = 0; return f }, false},
		{"bad retention", func() c.DisclosureFields { f := groupFields(); f.RetentionDays = 0; return f }, false},
		{"bad kind", func() c.DisclosureFields { f := groupFields(); f.Kind = "x"; return f }, false},
		{"group no actor", func() c.DisclosureFields { f := groupFields(); f.SettingActor = ""; return f }, false},
		{"group one route", func() c.DisclosureFields {
			f := groupFields()
			f.GrantRoutes = []c.GrantRoute{c.RouteGroupAdmin}
			return f
		}, false},
		{"group other route", func() c.DisclosureFields {
			f := groupFields()
			f.GrantRoutes = []c.GrantRoute{c.RouteAllParticipants}
			return f
		}, false},
		{"group sharing mismatch", func() c.DisclosureFields { f := groupFields(); f.MissedMemberSharing = false; return f }, false},
		{"121 sharing", func() c.DisclosureFields { o := oneToOne; o.MissedMemberSharing = true; return o }, false},
		{"121 missed viewer", func() c.DisclosureFields { o := oneToOne; o.Viewers = []c.Viewer{c.ViewerMissedMembers}; return o }, false},
		{"121 actor", func() c.DisclosureFields { o := oneToOne; o.SettingActor = c.ActorMentor; return o }, false},
		{"121 routes", func() c.DisclosureFields { o := oneToOne; o.GrantRoutes = []c.GrantRoute{c.RouteGroupAdmin}; return o }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.f()
			d, err := c.NewDisclosure(f)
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
