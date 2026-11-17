package contract4meetingus

import (
	"errors"
	"slices"
	"testing"
)

func TestParticipantKindValidate(t *testing.T) {
	for _, k := range []ParticipantKind{KindMember, KindMentor, KindHost, KindModerator, KindSpeaker, KindOrganizer} {
		if err := k.Validate(); err != nil {
			t.Errorf("%q: %v", k, err)
		}
	}
	for _, k := range []ParticipantKind{"", "admin", "Host", "guest", "caller", "participant"} {
		if err := k.Validate(); !errors.Is(err, ErrInvalidKind) {
			t.Errorf("%q: %v", k, err)
		}
	}
}

func TestKindSets(t *testing.T) {
	if !slices.Equal(GroupKinds(), []ParticipantKind{KindMember, KindMentor}) {
		t.Fatal(GroupKinds())
	}
	if !slices.Equal(ShowKinds(), []ParticipantKind{KindHost, KindModerator, KindSpeaker, KindOrganizer}) {
		t.Fatal(ShowKinds())
	}
	g := GroupKinds()
	g[0] = KindHost // a copy: the caller cannot change the set
	if GroupKinds()[0] != KindMember {
		t.Fatal("GroupKinds is shared")
	}
	s := ShowKinds()
	s[0] = KindMember
	if ShowKinds()[0] != KindHost {
		t.Fatal("ShowKinds is shared")
	}
}

func TestKindSetValidate(t *testing.T) {
	good := []KindSet{nil, {}, {KindMember}, KindSet(GroupKinds()), KindSet(ShowKinds()),
		{KindMember, KindMentor, KindHost, KindModerator, KindSpeaker, KindOrganizer}}
	for _, s := range good {
		if err := s.Validate(); err != nil {
			t.Errorf("%v: %v", s, err)
		}
	}
	bad := []KindSet{{KindHost, KindHost}, {"admin"}, {KindMember, ""},
		{KindMember, KindMentor, KindHost, KindModerator, KindSpeaker, KindOrganizer, KindMember}}
	for _, s := range bad {
		if err := s.Validate(); !errors.Is(err, ErrInvalidKind) {
			t.Errorf("%v: %v", s, err)
		}
	}
}

func TestKindSetAdmits(t *testing.T) {
	var none KindSet // empty: the group kinds, so a binding that names none is unchanged
	if !none.Admits(KindMember) || !none.Admits(KindMentor) || none.Admits(KindHost) || none.Admits("admin") {
		t.Fatal("empty set must admit exactly member and mentor")
	}
	show := KindSet(ShowKinds())
	if !show.Admits(KindHost) || !show.Admits(KindModerator) || !show.Admits(KindSpeaker) || show.Admits(KindMember) || show.Admits("") {
		t.Fatal("show set")
	}
	if (KindSet{"admin"}).Admits("admin") {
		t.Fatal("an unknown kind is never admitted, even when listed")
	}
}
