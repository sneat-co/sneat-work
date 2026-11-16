package room4meetingus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// withKinds sets the test product binding's admitted kinds.
func withKinds(k ...c.ParticipantKind) Option {
	return func(cf *config) {
		b := cf.products[product]
		b.Kinds = k
		cf.products[product] = b
	}
}

func kindDecision(kind c.ParticipantKind) func(c.EntryQuery) (c.EntryDecision, error) {
	return func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.Kind = kind
		return d, nil
	}
}

// A binding that names no kinds (CommittedMe today) admits exactly member
// and mentor, as before; the show kinds are malformed decisions for it.
func TestDefaultBindingKindsUnchanged(t *testing.T) {
	for _, k := range []c.ParticipantKind{c.KindMember, c.KindMentor} {
		e := newEnv(t)
		e.auth.Decide(kindDecision(k))
		e.mustAdmit("u1", 1)
	}
	for _, k := range []c.ParticipantKind{c.KindHost, c.KindModerator, c.KindSpeaker, "admin"} {
		e := newEnv(t)
		e.auth.Decide(kindDecision(k))
		if res := e.enter("u1", 1); res.Outcome != OutcomeRefused || res.Reason != c.ReasonAuthorityUnavailable {
			t.Fatalf("%s: %+v", k, res)
		}
		e.assertNothingAllocated()
	}
}

// A show binding admits host and moderator, stores the kind on the
// admission, and refuses member and mentor. A speaker also needs a stage
// turn and consent (speaker_gate_test.go).
func TestShowBindingKinds(t *testing.T) {
	for _, k := range []c.ParticipantKind{c.KindHost, c.KindModerator} {
		e := newEnv(t, withKinds(c.ShowKinds()...))
		e.auth.Decide(kindDecision(k))
		e.mustAdmit("u1", 1)
		adm := e.admission("u1", 1)
		if adm.Kind != k {
			t.Fatalf("stored kind %q, want %q", adm.Kind, k)
		}
	}
	for _, k := range []c.ParticipantKind{c.KindMember, c.KindMentor} {
		e := newEnv(t, withKinds(c.ShowKinds()...))
		e.auth.Decide(kindDecision(k))
		if res := e.enter("u1", 1); res.Outcome != OutcomeRefused || res.Reason != c.ReasonAuthorityUnavailable {
			t.Fatalf("%s: %+v", k, res)
		}
	}
}

// The agenda's membership check follows the binding's kinds too.
func TestAuthorizeMemberFollowsBindingKinds(t *testing.T) {
	e := newEnv(t, withKinds(c.ShowKinds()...))
	b, _ := e.svc.Product(product)
	now := e.clk.Now()
	check := func(kind c.ParticipantKind) (m Member, ok bool, err error) {
		e.auth.Decide(kindDecision(kind))
		if terr := e.svc.ro(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			m, ok, err = e.svc.AuthorizeMember(ctx, tx, b, "u1", loc, now)
			return nil
		}); terr != nil {
			t.Fatal(terr)
		}
		return m, ok, err
	}
	if m, ok, err := check(c.KindHost); err != nil || !ok || m.Kind != c.KindHost {
		t.Fatal(m, ok, err)
	}
	if _, _, err := check(c.KindMember); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatal(err)
	}
}

func TestConfigRefusesBadKinds(t *testing.T) {
	for name, kinds := range map[string][]c.ParticipantKind{
		"unknown":   {"admin"},
		"duplicate": {c.KindHost, c.KindHost},
	} {
		if _, err := New(append(validOpts(), withKinds(kinds...))...); !errors.Is(err, ErrInvalidConfig) {
			t.Error(name, err)
		}
	}
	if _, err := New(append(validOpts(), withKinds(c.ShowKinds()...))...); err != nil {
		t.Fatal(err)
	}
}
