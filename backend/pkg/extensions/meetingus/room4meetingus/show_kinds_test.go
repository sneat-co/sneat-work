package room4meetingus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
)

// withKinds sets the test product binding's admitted kinds (single-product
// tests; the per-product wiring itself is tested by showEnv below).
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

const showProduct = coretypes.ExtID("askstage")

var showLoc = Location{Product: showProduct, SpaceID: space, MeetingID: meetingID}

// showEnv is ONE Service with two products bound through WithProduct:
// commitius (no Kinds: member and mentor) and askstage (Kinds: the show
// kinds), each with its own authority.
type showEnv struct {
	*env
	showAuth *roomtest.Authority
}

func newShowEnv(t *testing.T) *showEnv {
	t.Helper()
	showAuth := roomtest.NewAuthority(c.EntryDecision{})
	e := newEnv(t, WithProduct(ProductBinding{Product: showProduct, Authority: showAuth,
		Schedule: roomtest.NewSchedule(baseSchedule()), Meetings: meetingFactory{ext: showProduct}, Kinds: c.ShowKinds()}))
	e.clk.Set(tStart)
	return &showEnv{env: e, showAuth: showAuth}
}

func (e *showEnv) enterAt(l Location, uid string, n int) EnterResult {
	e.t.Helper()
	res, err := e.svc.Enter(e.ctx, EnterRequest{UserID: uid, Location: l, RequestID: rid(n), Role: c.RoleParticipant})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func malformed(t *testing.T, res EnterResult) {
	t.Helper()
	if res.Outcome != OutcomeRefused || res.Reason != c.ReasonAuthorityUnavailable || res.Credential.Reveal() != "" {
		t.Fatalf("%+v", res)
	}
}

// A binding that names no kinds (CommittedMe today) admits exactly member
// and mentor, as before; the show kinds are malformed decisions for it, and
// a refusal allocates nothing.
func TestDefaultBindingKindsUnchanged(t *testing.T) {
	for _, k := range []c.ParticipantKind{c.KindMember, c.KindMentor} {
		e := newEnv(t)
		e.auth.Decide(kindDecision(k))
		e.mustAdmit("u1", 1)
	}
	for _, k := range []c.ParticipantKind{c.KindHost, c.KindModerator, c.KindSpeaker, "admin", ""} {
		e := newEnv(t)
		e.auth.Decide(kindDecision(k))
		malformed(t, e.enter("u1", 1))
		e.assertNothingAllocated()
	}
}

// Two products on one Service: each binding's own kinds apply to its own
// rooms only. The stored admission and the gate's participant entry carry
// the kind; refusals allocate nothing.
func TestKindsArePerProductBinding(t *testing.T) {
	for _, k := range c.ShowKinds() {
		e := newShowEnv(t)
		wantParticipants := 1
		if k == c.KindSpeaker {
			// Exercise admission, not just kind recognition: a speaker needs
			// a real show-room turn and consent under the new room gate.
			e.showAuth.Decide(kindDecision(c.KindHost))
			if res := e.enterAt(showLoc, "u_host01", 10); res.Outcome != OutcomeAdmitted {
				t.Fatalf("host setup: %+v", res)
			}
			sub := c.Subject{Product: showProduct, SpaceID: space, MeetingID: meetingID}
			st, err := e.svc.SetStage(e.ctx, c.StageChange{Subject: sub, By: "u_host01", OnAir: []string{"u_host01"},
				Prompt: &c.StagePrompt{PromptID: "p1", UserID: "u1", QuestionID: "q1"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.svc.SetStage(e.ctx, c.StageChange{Subject: sub, Rev: st.Rev, By: "u_host01", OnAir: []string{"u_host01", "u1"},
				Turn: &c.StageTurn{UserID: "u1", PromptID: "p1", EndsAt: e.clk.Now().Add(time.Minute)}}); err != nil {
				t.Fatal(err)
			}
			if _, err = e.svc.SetConsent(e.ctx, c.ConsentChange{Subject: sub, UserID: "u1", Answer: c.ConsentYes, Wording: "broadcast-v1"}); err != nil {
				t.Fatal(err)
			}
			wantParticipants = 2
		}
		e.showAuth.Decide(kindDecision(k))
		if res := e.enterAt(showLoc, "u1", 1); res.Outcome != OutcomeAdmitted {
			t.Fatalf("%s: %+v", k, res)
		}
		var adm AdmissionRecord
		if !e.get(AdmissionKey(showLoc, 1, AttemptID("u1", rid(1))), &adm) || adm.Kind != k {
			t.Fatalf("%s: stored kind %q", k, adm.Kind)
		}
		var g GateRecord
		if !e.get(EpochKey(showLoc, 1), &g) || len(g.Participants) != wantParticipants {
			t.Fatalf("%s: gate %+v", k, g.Participants)
		}
		found := false
		for _, participant := range g.Participants {
			if participant.UserID == "u1" {
				found = true
				if participant.Kind != string(k) {
					t.Fatalf("%s: gate kind %q", k, participant.Kind)
				}
			} else if participant.UserID != "u_host01" || participant.Kind != string(c.KindHost) {
				t.Fatalf("unexpected gate participant: %+v", participant)
			}
		}
		if !found {
			t.Fatal("admitted user missing from gate")
		}
		// the same kind from the commitius authority is malformed in commitius's room
		e.auth.Decide(kindDecision(k))
		malformed(t, e.enterAt(loc, "u2", 2))
		if e.has(RoomKey(loc)) {
			t.Fatal("a refusal allocated a commitius room")
		}
	}
	for _, k := range c.GroupKinds() {
		e := newShowEnv(t)
		e.showAuth.Decide(kindDecision(k))
		malformed(t, e.enterAt(showLoc, "u1", 1))
		if e.has(RoomKey(showLoc)) || e.tr.ensures.Load() != 0 || e.tr.tokens.Load() != 0 {
			t.Fatal("a refusal allocated")
		}
		e.auth.Decide(kindDecision(k))
		e.mustAdmit("u1", 2) // still admitted in commitius's room
	}
}

// State follows each product's kinds too.
func TestStateFollowsBindingKinds(t *testing.T) {
	e := newShowEnv(t)
	e.showAuth.Decide(kindDecision(c.KindMember))
	res, err := e.svc.State(e.ctx, StateRequest{UserID: "u1", Location: showLoc})
	if err != nil || res.Reason != c.ReasonAuthorityUnavailable {
		t.Fatalf("%+v %v", res, err)
	}
	e.showAuth.Decide(kindDecision(c.KindHost))
	if res, err = e.svc.State(e.ctx, StateRequest{UserID: "u1", Location: showLoc}); err != nil || res.Reason != "" {
		t.Fatalf("%+v %v", res, err)
	}
}

// SettleIntentFailure judges the press with the failed product's own kinds:
// a show kind settles normally, a group kind is a malformed decision there.
func TestSettleIntentFailureFollowsBindingKinds(t *testing.T) {
	e := newShowEnv(t)
	fail := func(uid string, n int, k c.ParticipantKind) (StatusResult, error) {
		e.showAuth.Decide(kindDecision(k))
		calls := len(e.rec.calls)
		e.db.failRW = func(int) error { return errors.New("storage down") }
		_, err := e.svc.Enter(e.ctx, EnterRequest{UserID: uid, Location: showLoc, RequestID: rid(n), Role: c.RoleParticipant})
		e.db.failRW = nil
		if !errors.Is(err, ErrServiceUnavailable) || len(e.rec.calls) != calls+1 {
			t.Fatal(err)
		}
		return e.svc.SettleIntentFailure(e.ctx, e.rec.calls[calls])
	}
	if res, err := fail("u1", 1, c.KindHost); err != nil || res.Reason != c.ReasonStorageUnavailable {
		t.Fatalf("host: %+v %v", res, err)
	}
	if _, err := fail("u2", 2, c.KindMember); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("member in a show room: %v", err)
	}
}

// AuthorizeMember uses the binding the Service holds for loc.Product, never
// the one passed in: another product's binding, or a hand-built binding,
// cannot authorise a room (fail closed).
func TestAuthorizeMemberUsesTheBoundBinding(t *testing.T) {
	e := newShowEnv(t)
	show, _ := e.svc.Product(showProduct)
	group, _ := e.svc.Product(product)
	check := func(b ProductBinding, l Location) (m Member, ok bool, err error) {
		if terr := e.svc.ro(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			m, ok, err = e.svc.AuthorizeMember(ctx, tx, b, "u1", l, e.clk.Now())
			return nil
		}); terr != nil {
			t.Fatal(terr)
		}
		return m, ok, err
	}
	e.showAuth.Decide(kindDecision(c.KindHost))
	if m, ok, err := check(show, showLoc); err != nil || !ok || m.Kind != c.KindHost {
		t.Fatal(m, ok, err)
	}
	// the show binding presented for commitius's room: refused, no authority asked
	asked := len(e.showAuth.Queries())
	if _, ok, err := check(show, loc); ok || err != nil || len(e.showAuth.Queries()) != asked {
		t.Fatal("cross-product binding authorised a room", ok, err)
	}
	// commitius's binding presented for the show's room: refused
	if _, ok, err := check(group, showLoc); ok || err != nil {
		t.Fatal(ok, err)
	}
	// an unbound product: refused
	other := Location{Product: "other", SpaceID: space, MeetingID: meetingID}
	if _, ok, err := check(ProductBinding{Product: "other", Authority: e.showAuth, Kinds: c.ShowKinds()}, other); ok || err != nil {
		t.Fatal(ok, err)
	}
	// A same-product binding must still use the registered authority and kinds.
	alternate := roomtest.NewAuthority(c.EntryDecision{})
	e.showAuth.Decide(func(c.EntryQuery) (c.EntryDecision, error) {
		return c.EntryDecision{Reason: c.ReasonNotFound}, nil
	})
	alternate.Decide(kindDecision(c.KindMember))
	substituted := show
	substituted.Authority = alternate
	substituted.Kinds = c.GroupKinds()
	if _, ok, err := check(substituted, showLoc); ok || err != nil || len(alternate.Queries()) != 0 {
		t.Fatalf("same-product binding replaced the registered authority: ok=%v, err=%v", ok, err)
	}
	// group kinds through commitius's own binding still work
	e.auth.Decide(kindDecision(c.KindMember))
	if m, ok, err := check(group, loc); err != nil || !ok || m.Kind != c.KindMember {
		t.Fatal(m, ok, err)
	}
}

// The binding's Kinds are copied in and out: changing the slice passed to
// WithProduct, or the one Product returns, changes nothing in the room.
func TestKindsAreCopied(t *testing.T) {
	kinds := c.ShowKinds()
	showAuth := roomtest.NewAuthority(c.EntryDecision{})
	e := newEnv(t, WithProduct(ProductBinding{Product: showProduct, Authority: showAuth,
		Schedule: roomtest.NewSchedule(baseSchedule()), Meetings: meetingFactory{ext: showProduct}, Kinds: kinds}))
	kinds[0] = c.KindMember
	b, _ := e.svc.Product(showProduct)
	if b.Kinds[0] != c.KindHost {
		t.Fatal("the room kept the caller's slice")
	}
	b.Kinds[0] = c.KindMember
	if again, _ := e.svc.Product(showProduct); again.Kinds[0] != c.KindHost {
		t.Fatal("Product returned the room's own slice")
	}
	e.clk.Set(tStart)
	showAuth.Decide(kindDecision(c.KindMember))
	res, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: showLoc, RequestID: rid(1), Role: c.RoleParticipant})
	if err != nil {
		t.Fatal(err)
	}
	malformed(t, res)
}

func TestConfigRefusesBadKinds(t *testing.T) {
	tooMany := make([]c.ParticipantKind, c.MaxKindSet+1)
	for i := range tooMany {
		tooMany[i] = c.KindMember
	}
	for name, kinds := range map[string][]c.ParticipantKind{
		"unknown":   {"admin"},
		"duplicate": {c.KindHost, c.KindHost},
		"blank":     {""},
		"too many":  tooMany,
		"spaced":    {c.ParticipantKind(strings.ToUpper(string(c.KindHost)))},
	} {
		if _, err := New(append(validOpts(), withKinds(kinds...))...); !errors.Is(err, ErrInvalidConfig) {
			t.Error(name, err)
		}
	}
	if _, err := New(append(validOpts(), withKinds(c.ShowKinds()...))...); err != nil {
		t.Fatal(err)
	}
}
