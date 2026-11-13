package roomconsent4meetingus

// Follow-up A6: the policy-gated per-member consent status
// (room_consent_members).

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func rosterOf(users ...string) []c.SessionMember {
	out := make([]c.SessionMember, len(users))
	for i, u := range users {
		kind := c.KindMember
		if strings.HasPrefix(u, "mentor") {
			kind = c.KindMentor
		}
		out[i] = c.SessionMember{ContactID: "c-" + u, UserID: u, Kind: kind}
	}
	return out
}

// membersEnv: a room with u1..u3 and mentor1, the roster of the four, the
// product showing the member status, and a series request open.
func membersEnv(t *testing.T) (*env, *roomtest.Roster) {
	roster := roomtest.NewRoster(rosterOf("u1", "u2", "u3", "mentor1")...)
	e := newEnv(t, func(b *room4meetingus.ProductBinding) { b.ConsentMemberStatusVisible, b.Roster = true, roster })
	e.inRoom(gateWith("u1", "u2", "u3", "mentor1"))
	if res := e.ask("u1", ScopeSeries); res.Outcome != OutcomeRequested {
		t.Fatal(res)
	}
	return e, roster
}

func (e *env) members(uid string) MembersView {
	e.t.Helper()
	v, err := e.cs.Members(e.ctx, MembersRequest{UserID: uid, Location: loc})
	if err != nil {
		e.t.Fatalf("members for %s: %v", uid, err)
	}
	return v
}

func statuses(v MembersView) string {
	parts := make([]string, len(v.Members))
	for i, m := range v.Members {
		parts[i] = m.ContactID + "=" + m.Status
	}
	return strings.Join(parts, ",")
}

func TestMembersAgreedIsWhatTheGateCounts(t *testing.T) {
	e, _ := membersEnv(t)
	e.answered("u1", YesSeries)
	e.answered("u3", YesSeries)
	if got := statuses(e.members("u2")); got != "c-mentor1=not_agreed,c-u1=agreed,c-u2=not_agreed,c-u3=agreed" {
		t.Fatal(got)
	}
	e.answered("u2", YesSeries)
	e.answered("mentor1", YesSeries)
	v := e.members("mentor1")
	if ok, _, _, _ := e.mayRecord(); !ok || strings.Contains(statuses(v), MemberNotAgreed) {
		t.Fatal(ok, statuses(v))
	}
	// a call refusal, a held reduction, a closed stream, a cancelled meeting:
	// not agreed, as the gate says
	e.answered("u3", NoCall)
	e.put(HoldKey(loc, "u1"), &HoldRecord{Product: string(product), UserID: "u1", Entries: []HoldEntry{
		{Scope: HoldCall, Series: series, MeetingID: meetingID, CommandID: "h:x", Choice: NoCall, At: e.clk.Now(), BasedOnSeq: -1}}})
	e.invalidStreamAfter("mentor1")
	if got := statuses(e.members("u2")); got != "c-mentor1=not_agreed,c-u1=not_agreed,c-u2=agreed,c-u3=not_agreed" {
		t.Fatal(got)
	}
	s := baseSchedule()
	s.Cancelled = true
	e.sched.Set(s, nil)
	if got := statuses(e.members("u2")); strings.Contains(got, "="+MemberAgreed) {
		t.Fatal("a cancelled meeting records nobody", got)
	}
}

// invalidStreamAfter appends an event the domain refuses to uid's stream
// (its summary is then closed).
func (e *env) invalidStreamAfter(uid string) {
	e.t.Helper()
	n := len(e.stream(uid))
	bad := consent.Event{Seq: n + 1, Purpose: consent.PurposeRecording, Type: consent.EventWithdrawn, User: consent.UserID(uid),
		Scope: consent.Scope{Kind: consent.ScopeSeries}, At: e.clk.Now()}
	if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return consentstore4meetingus.On(tx).AppendStored(ctx, streamKey(loc, series, uid), n, []consent.Event{bad}, nil, e.clk.Now())
	}); err != nil {
		e.t.Fatal(err)
	}
}

// Two states only: a refusal, no answer, a withdrawal and a stale yes give
// byte-identical lists (and etags).
func TestMembersRefusedLooksLikeUnanswered(t *testing.T) {
	lists := map[string]string{}
	for _, mode := range []string{"unanswered", "refused", "withdrawn", "stale"} {
		e, _ := membersEnv(t)
		e.answered("u1", YesSeries)
		switch mode {
		case "refused":
			e.answered("u2", NoSeries)
		case "withdrawn":
			e.answered("u2", YesSeries)
			e.answered("u2", WithdrawSeries)
		case "stale":
			e.answered("u2", YesSeries)
			d := baseDisclosure()
			d.Version = 2
			e.disc.Set(d, nil)
			e.clk.Add(time.Minute)
			e.ask("u1", ScopeSeries)
			e.answered("u1", YesSeries)
		}
		lists[mode] = mustJSON(t, e.members("u3"))
	}
	for mode, l := range lists {
		if l != lists["unanswered"] {
			t.Fatalf("%s differs:\n%s\n%s", mode, l, lists["unanswered"])
		}
	}
}

// Access: not_found for a product without the policy, a stranger, a member
// the authority admits who is not on the roster, and a viewer whose kind
// differs from the roster's; consent_unavailable for an invalid roster or
// no valid disclosure; a roster failure is service_unavailable.
func TestMembersAccess(t *testing.T) {
	e, roster := membersEnv(t)
	for _, uid := range []string{"stranger1", "u9"} {
		if v := e.members(uid); v.Reason != string(c.ReasonNotFound) || mustJSON(t, v) != `{"reason":"not_found"}` {
			t.Fatal(uid, mustJSON(t, v))
		}
	}
	off := newEnv(t)
	if v, err := off.cs.Members(off.ctx, MembersRequest{UserID: "u1", Location: loc}); err != nil || v.Reason != string(c.ReasonNotFound) {
		t.Fatal("the policy is off by default", v, err)
	}
	if v, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u1", Location: room4meetingus.Location{Product: noConsent, SpaceID: space, MeetingID: meetingID}}); err != nil ||
		v.Reason != string(c.ReasonNotFound) {
		t.Fatal(v, err)
	}
	wrongKind := rosterOf("u1", "u2", "u3", "mentor1")
	wrongKind[1].Kind = c.KindMentor
	for name, r := range map[string][]c.SessionMember{
		"too long":       rosterOf(strings.Split(strings.Repeat("x,", MaxListedMembers)+"u2", ",")...),
		"duplicate user": append(rosterOf("u1", "u2"), c.SessionMember{ContactID: "c-other", UserID: "u2", Kind: c.KindMember}),
		"bad id":         {{ContactID: "c u1", UserID: "u1", Kind: c.KindMember}},
		"bad kind":       {{ContactID: "c-u2", UserID: "u2", Kind: "observer"}},
	} {
		roster.Set(r, nil)
		if v := e.members("u2"); v.Reason != ReasonConsentUnavailable {
			t.Fatal(name, v)
		}
	}
	roster.Set(wrongKind, nil)
	if v := e.members("u2"); v.Reason != string(c.ReasonNotFound) {
		t.Fatal("kind differs from the authority's", v)
	}
	roster.Set(rosterOf("u1", "u2"), errors.New("down"))
	if _, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u2", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	roster.Set(rosterOf("u1", "u2"), nil)
	e.disc.Set(c.ConsentDisclosure{}, errors.New("down"))
	if v := e.members("u2"); v.Reason != ReasonConsentUnavailable {
		t.Fatal(v)
	}
	e.disc.Set(baseDisclosure(), nil)
	e.sched.Set(baseSchedule(), errors.New("down"))
	if _, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u2", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e.sched.Set(baseSchedule(), nil)
	e.auth.Decide(func(c.EntryQuery) (c.EntryDecision, error) { return c.EntryDecision{}, errors.New("authority down") })
	if _, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u2", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
}

// Requests: invalid ones are refused before anything is read; the rate
// limit applies; an unchanged list is notModified; read failures of holds
// and summaries are service_unavailable.
func TestMembersRequestsAndReads(t *testing.T) {
	e, _ := membersEnv(t)
	for _, req := range []MembersRequest{{UserID: "a b", Location: loc}, {UserID: "u1", Location: room4meetingus.Location{Product: product, SpaceID: "a-b", MeetingID: meetingID}},
		{UserID: "u1", Location: loc, ETag: strings.Repeat("e", 65)}} {
		if _, err := e.cs.Members(e.ctx, req); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Fatal(req, err)
		}
	}
	v := e.members("u2")
	if nm, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u2", Location: loc, ETag: v.ETag}); err != nil || mustJSON(t, nm) != `{"notModified":true}` {
		t.Fatal(nm, err)
	}
	// reads: three small documents per person (head, call summary, hold), never an event
	var mu sync.Mutex
	stream, holds := 0, 0
	e.db.setFault(func(op, key string) error {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(key, "/events/"):
			return errors.New("an event read")
		case strings.Contains(key, "recordingConsents/"):
			stream++
		case strings.Contains(key, holdsCollection):
			holds++
		}
		return nil
	})
	e.members("u2")
	e.db.setFault(nil)
	if stream != 2*4 || holds != 4 {
		t.Fatal("reads", stream, holds)
	}
	for _, part := range []string{holdsCollection, "recordingConsents/"} {
		e.db.setFault(func(op, key string) error {
			if strings.Contains(key, part) {
				return errors.New("down")
			}
			return nil
		})
		if _, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u2", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
			t.Fatal(part, err)
		}
		e.db.setFault(nil)
	}
	e.lim.set(room4meetingus.OpConsentMembers, true)
	var rl *room4meetingus.RateLimitedError
	if _, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u2", Location: loc}); !errors.As(err, &rl) {
		t.Fatal(err)
	}
}

// The per-viewer view is unchanged by the member-status policy: its bytes
// are the same with the policy on and off.
func TestMembersPolicyLeavesTheViewAlone(t *testing.T) {
	on, _ := membersEnv(t)
	off := newEnv(t)
	off.inRoom(gateWith("u1", "u2", "u3", "mentor1"))
	off.ask("u1", ScopeSeries)
	for _, e := range []*env{on, off} {
		e.answered("u1", YesSeries)
		e.answered("u2", NoSeries)
	}
	if a, b := mustJSON(t, on.view("u3")), mustJSON(t, off.view("u3")); a != b {
		t.Fatalf("\n%s\n%s", a, b)
	}
}
