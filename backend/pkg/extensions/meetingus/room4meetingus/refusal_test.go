package room4meetingus

import (
	"errors"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// assertNothingAllocated: no room, epoch, locator or canonical meeting, and no provider call.
func (e *env) assertNothingAllocated() {
	e.t.Helper()
	if e.roomExists() || e.tr.ensures.Load() != 0 || e.tr.tokens.Load() != 0 || e.http.creates.Load() != 0 || e.fake.RoomCount() != 0 {
		e.t.Fatalf("allocated: room=%v ensures=%d tokens=%d", e.roomExists(), e.tr.ensures.Load(), e.tr.tokens.Load())
	}
	var g GateRecord
	if e.get(EpochKey(loc, 1), &g) {
		e.t.Fatal("epoch exists")
	}
}

func TestEveryAuthorityRefusalReason(t *testing.T) {
	for _, r := range []c.Reason{c.ReasonNotFound, c.ReasonNotBooked, c.ReasonAcceptanceRequired, c.ReasonAcceptancePending,
		c.ReasonNotAcceptedStarted, c.ReasonSuspendedForFunding, c.ReasonOpensLater, c.ReasonEnded, c.ReasonMoved,
		c.ReasonCancelled, c.ReasonRevokedMisconduct, c.ReasonAuthorityUnavailable, c.ReasonSkipped} {
		t.Run(string(r), func(t *testing.T) {
			e := newEnv(t)
			e.auth.Set(c.EntryDecision{Reason: r}, nil)
			res := e.enter("u1", 1)
			wantAttempt := AttemptRefusedPolicy
			if r == c.ReasonAuthorityUnavailable {
				wantAttempt = AttemptRefusedService
			}
			if res.Outcome != OutcomeRefused || res.Reason != r || res.Class != r.Class() || res.Attempt != wantAttempt ||
				res.Credential.Reveal() != "" {
				t.Fatalf("%+v", res)
			}
			if a := e.attempt("u1", 1); a.State != wantAttempt || a.Reason != r || a.Class != r.Class() {
				t.Fatal(a)
			}
			e.assertNothingAllocated()
			// a non-member never causes a schedule read (except opens_later, for the instant)
			if r != c.ReasonOpensLater && e.sched.Calls() != 0 {
				t.Fatal("schedule read for a refused person")
			}
		})
	}
}

func TestRoomSideRefusals(t *testing.T) {
	now := tStart.Add(-5 * time.Minute)
	good := allow("u1", now)
	cases := map[string]struct {
		set  func(e *env)
		role c.Role
		want c.Reason
	}{
		"authority error":      {set: func(e *env) { e.auth.Set(c.EntryDecision{}, errors.New("down")) }, want: c.ReasonAuthorityUnavailable},
		"unknown reason":       {set: func(e *env) { e.auth.Set(c.EntryDecision{Reason: "whatever"}, nil) }, want: c.ReasonAuthorityUnavailable},
		"room-only reason":     {set: func(e *env) { e.auth.Set(c.EntryDecision{Reason: c.ReasonTooManyDevices}, nil) }, want: c.ReasonAuthorityUnavailable},
		"allowed with reason":  {set: decisionMod(good, func(d *c.EntryDecision) { d.Reason = c.ReasonSkipped }), want: c.ReasonAuthorityUnavailable},
		"no decision id":       {set: decisionMod(good, func(d *c.EntryDecision) { d.DecisionID = "" }), want: c.ReasonAuthorityUnavailable},
		"expired decision":     {set: decisionMod(good, func(d *c.EntryDecision) { d.ValidUntil = now }), want: c.ReasonAuthorityUnavailable},
		"bad contact":          {set: decisionMod(good, func(d *c.EntryDecision) { d.ContactID = "a/b" }), want: c.ReasonAuthorityUnavailable},
		"bad kind":             {set: decisionMod(good, func(d *c.EntryDecision) { d.Kind = "admin" }), want: c.ReasonAuthorityUnavailable},
		"zero devices":         {set: decisionMod(good, func(d *c.EntryDecision) { d.MaxDevices = 0 }), want: c.ReasonAuthorityUnavailable},
		"too many devices":     {set: decisionMod(good, func(d *c.EntryDecision) { d.MaxDevices = 100 }), want: c.ReasonAuthorityUnavailable},
		"other space":          {set: decisionMod(good, func(d *c.EntryDecision) { d.SpaceID = "space2" }), want: c.ReasonNotFound},
		"schedule error":       {set: func(e *env) { e.sched.Set(c.Schedule{}, errors.New("down")) }, want: c.ReasonScheduleUnavailable},
		"schedule other id":    {set: schedMod(func(s *c.Schedule) { s.MeetingID = "x" }), want: c.ReasonScheduleUnavailable},
		"schedule no revision": {set: schedMod(func(s *c.Schedule) { s.OccurrenceRevision = "" }), want: c.ReasonScheduleUnavailable},
		"schedule no opening":  {set: schedMod(func(s *c.Schedule) { s.OpensAt = time.Time{} }), want: c.ReasonScheduleUnavailable},
		"opens after start":    {set: schedMod(func(s *c.Schedule) { s.OpensAt = s.StartsAt.Add(time.Second) }), want: c.ReasonScheduleUnavailable},
		"ends before start":    {set: schedMod(func(s *c.Schedule) { s.EndsAt = s.StartsAt }), want: c.ReasonScheduleUnavailable},
		"too long":             {set: schedMod(func(s *c.Schedule) { s.EndsAt = s.OpensAt.Add(24 * time.Hour) }), want: c.ReasonScheduleUnavailable},
		"bad extension":        {set: schedMod(func(s *c.Schedule) { s.ExtensionMinutes = 61 }), want: c.ReasonScheduleUnavailable},
		"bad kind of session":  {set: schedMod(func(s *c.Schedule) { s.Kind = "webinar" }), want: c.ReasonScheduleUnavailable},
		"cancelled":            {set: schedMod(func(s *c.Schedule) { s.Cancelled = true }), want: c.ReasonCancelled},
		"after the end":        {set: func(e *env) { e.clk.Set(tStart.Add(20 * time.Minute)) }, want: c.ReasonEnded},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if tc.set != nil {
				tc.set(e)
			}
			role := tc.role
			if role == "" {
				role = c.RoleParticipant
			}
			res, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: role})
			if err != nil || res.Outcome != OutcomeRefused || res.Reason != tc.want || res.Class != tc.want.Class() {
				t.Fatalf("%+v %v", res, err)
			}
			if a := e.attempt("u1", 1); a.Reason != tc.want || a.State != attemptStateFor(tc.want) {
				t.Fatal(a)
			}
			e.assertNothingAllocated()
		})
	}
}

func decisionMod(d c.EntryDecision, f func(*c.EntryDecision)) func(*env) {
	return func(e *env) {
		f(&d)
		e.auth.Set(d, nil)
	}
}

func schedMod(f func(*c.Schedule)) func(*env) {
	return func(e *env) {
		s := baseSchedule()
		f(&s)
		e.sched.Set(s, nil)
	}
}

func TestOpensAtBoundary(t *testing.T) {
	// T-6: opens_later with the authoritative instant; nothing allocated at all.
	e := newEnv(t)
	e.clk.Set(tStart.Add(-6 * time.Minute))
	res := e.enter("u1", 1)
	if res.Outcome != OutcomeRefused || res.Reason != c.ReasonOpensLater || res.OpensAt != tStart.Add(-5*time.Minute) {
		t.Fatalf("%+v", res)
	}
	e.assertNothingAllocated()
	var m map[string]any
	if e.get(RoomKey(loc).Parent(), &m) {
		t.Fatal("module doc written")
	}
	if a := e.attempt("u1", 1); a.OpensAt == nil || !a.OpensAt.Equal(tStart.Add(-5*time.Minute)) {
		t.Fatal(a)
	}
	// one second before T-5 still allocates nothing
	e.clk.Set(tStart.Add(-5*time.Minute - time.Second))
	if res := e.enter("u1", 2); res.Reason != c.ReasonOpensLater {
		t.Fatal(res)
	}
	e.assertNothingAllocated()
	// exactly T-5 admits
	e.clk.Set(tStart.Add(-5 * time.Minute))
	e.mustAdmit("u1", 3)
	// the repeated refused request returns the same refusal, without asking the authority again
	n := len(e.auth.Queries())
	if res := e.enter("u1", 1); res.Reason != c.ReasonOpensLater || res.OpensAt != tStart.Add(-5*time.Minute) || len(e.auth.Queries()) != n {
		t.Fatal(res)
	}
}

func TestAuthorityOpensLaterCarriesTheInstant(t *testing.T) {
	e := newEnv(t)
	e.auth.Set(c.EntryDecision{Reason: c.ReasonOpensLater}, nil)
	if res := e.enter("u1", 1); res.OpensAt != tStart.Add(-5*time.Minute) {
		t.Fatal(res)
	}
	// with a broken schedule the refusal stands without an instant
	e.sched.Set(c.Schedule{}, nil)
	if res := e.enter("u1", 2); res.Reason != c.ReasonOpensLater || !res.OpensAt.IsZero() {
		t.Fatal(res)
	}
	e.assertNothingAllocated()
}

func TestInvalidRequests(t *testing.T) {
	e := newEnv(t)
	for name, r := range map[string]EnterRequest{
		"no user":       {Location: loc, RequestID: rid(1), Role: c.RoleParticipant},
		"long user":     {UserID: string(make([]byte, 129)), Location: loc, RequestID: rid(1), Role: c.RoleParticipant},
		"bad product":   {UserID: "u1", Location: Location{Product: "Bad~", SpaceID: space, MeetingID: meetingID}, RequestID: rid(1), Role: c.RoleParticipant},
		"bad space":     {UserID: "u1", Location: Location{Product: product, SpaceID: "a/b", MeetingID: meetingID}, RequestID: rid(1), Role: c.RoleParticipant},
		"bad meeting":   {UserID: "u1", Location: Location{Product: product, SpaceID: space, MeetingID: ""}, RequestID: rid(1), Role: c.RoleParticipant},
		"short request": {UserID: "u1", Location: loc, RequestID: "short", Role: c.RoleParticipant},
		"no role":       {UserID: "u1", Location: loc, RequestID: rid(1)},
		"unknown role":  {UserID: "u1", Location: loc, RequestID: rid(1), Role: "host"},
		"long role":     {UserID: "u1", Location: loc, RequestID: rid(1), Role: c.Role(strings.Repeat("x", 6000))},
		"bad user id":   {UserID: "u/1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant},
	} {
		if _, err := e.svc.Enter(e.ctx, r); !errors.Is(err, ErrInvalidRequest) {
			t.Error(name, err)
		}
	}
	// a non-participant role is refused with nothing written
	if res, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleWatching}); err != nil ||
		res.Reason != c.ReasonRoleRefused || res.Class != c.ClassPolicy || e.db.writtenJSON() != "" || len(e.auth.Queries()) != 0 {
		t.Fatal(res, err)
	}
	// an unbound product is not_found, with no intent and no allocation
	res, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: Location{Product: "other", SpaceID: space, MeetingID: meetingID},
		RequestID: rid(1), Role: c.RoleParticipant})
	if err != nil || res.Reason != c.ReasonNotFound || len(e.auth.Queries()) != 0 || e.db.writtenJSON() != "" {
		t.Fatal(res, err)
	}
	e.assertNothingAllocated()
}
