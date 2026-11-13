package room4meetingus

// First real call (2026-11-13): two of the room-owner gaps the host
// integrator reproduced on v0.5.0. (b) SettleIntentFailure is the owning
// operation that finishes an IntentRecovery job; (c) the original roster can
// enter through the scheduled end, including its final minute, under a
// decision the product bounds at that end.

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// ---- (c) short horizon ---------------------------------------------------------

// boundAtEnd makes the authority bound every decision at the scheduled end
// (CommittedMe: the original roster's permission lasts only until then).
func boundAtEnd(e *env) time.Time {
	end := baseSchedule().EndsAt
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		if d.ValidUntil.After(end) {
			d.ValidUntil = end
		}
		return d, nil
	})
	return end
}

// v0.5.0: 30 s before the scheduled end such a decision (30 s left) was
// below MinDecisionHorizon and refused as authority_unavailable, a SERVICE
// refusal that forces session review. Now: a real entry whose token expires
// exactly at the scheduled end.
func TestShortHorizonEntryBeforeTheEnd(t *testing.T) {
	for _, before := range []time.Duration{59 * time.Second, 45 * time.Second, MinTokenRemaining} {
		t.Run(before.String(), func(t *testing.T) {
			e := newEnv(t)
			end := boundAtEnd(e)
			e.clk.Set(tStart)
			e.mustAdmit("u1", 1) // someone is in the room already (the reconnect case)
			e.clk.Set(end.Add(-before))
			if s := e.state("u2"); !s.Open || s.Reason != "" {
				t.Fatalf("state %+v", s)
			}
			res := e.mustAdmit("u2", 2)
			if !res.CredentialExpiresAt.Equal(end) || res.CredentialExpiresAt.Sub(e.clk.Now()) < MinTokenRemaining ||
				res.CredentialExpiresAt.After(e.gate(1).ClosesAt) {
				t.Fatalf("token expires %v (end %v)", res.CredentialExpiresAt, end)
			}
			if adm := e.admission("u2", 2); !adm.PlannedExpiry.Equal(end) || !adm.DecisionValidUntil.Equal(end) {
				t.Fatalf("%+v", adm)
			}
		})
	}
}

// In the final MinTokenRemaining before the end no token could leave the
// client the time it needs to join, so the entry is the typed POLICY
// refusal ended: nothing allocated, nothing minted, never a service failure.
func TestShortHorizonFinalSecondsAreEnded(t *testing.T) {
	for _, before := range []time.Duration{MinTokenRemaining - time.Nanosecond, 29 * time.Second, 10 * time.Second, time.Second} {
		t.Run(before.String(), func(t *testing.T) {
			e := newEnv(t)
			end := boundAtEnd(e)
			e.clk.Set(end.Add(-before))
			// State is unchanged: as in the close's final seconds, it shows
			// the room open (to the people in it); only a new entry is refused
			if s := e.state("u2"); !s.Open || s.Reason != "" {
				t.Fatalf("state %+v", s)
			}
			res := e.enter("u2", 2)
			if res.Outcome != OutcomeRefused || res.Reason != c.ReasonEnded || res.Class != c.ClassPolicy {
				t.Fatalf("%+v", res)
			}
			if a := e.attempt("u2", 2); a.State != AttemptRefusedPolicy || a.Reason != c.ReasonEnded {
				t.Fatalf("%+v", a)
			}
			e.assertNothingAllocated()
		})
	}
}

// A decision shorter than the horizon that ALSO ends before the scheduled end
// is still malformed (authority_unavailable): the relaxation is bounded by
// the end, not a general shortening.
func TestShortHorizonDecisionShortOfTheEnd(t *testing.T) {
	e := newEnv(t)
	end := baseSchedule().EndsAt
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.ValidUntil = end.Add(-time.Second)
		return d, nil
	})
	e.clk.Set(end.Add(-45 * time.Second))
	if res := e.enter("u1", 1); res.Reason != c.ReasonAuthorityUnavailable {
		t.Fatalf("%+v", res)
	}
	// and far from the end the 60 s horizon is unchanged
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.ValidUntil = q.At.Add(c.MinDecisionHorizon - time.Second)
		return d, nil
	})
	e.clk.Set(tStart)
	if res := e.enter("u1", 2); res.Reason != c.ReasonAuthorityUnavailable {
		t.Fatalf("%+v", res)
	}
}

// The edge moves to the close during the informal extension: a reconnect
// under a decision valid through the close gets a token bounded by it, and
// the close's final seconds are ended.
func TestShortHorizonExtensionEdge(t *testing.T) {
	e, sess, _ := twoConnected(t)
	_ = sess
	closes := e.gate(1).ClosesAt
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.ValidUntil = closes
		return d, nil
	})
	e.clk.Set(closes.Add(-45 * time.Second))
	if res := e.mustAdmit("u1", 3); !res.CredentialExpiresAt.Equal(closes) {
		t.Fatalf("%+v", res)
	}
	e.clk.Set(closes.Add(-20 * time.Second))
	if res := e.enter("u1", 4); res.Reason != c.ReasonEnded || res.Class != c.ClassPolicy {
		t.Fatalf("%+v", res)
	}
}

// The token caps of tx2 and tx3 name the end when the end is what binds.
func TestTokenCapReasons(t *testing.T) {
	ends, closes := tStart.Add(20*time.Minute), tStart.Add(30*time.Minute)
	gate := &GateRecord{EndsAt: ends, ClosesAt: closes}
	for _, tc := range []struct {
		name  string
		valid time.Time
		now   time.Time
		want  c.Reason
	}{
		{"decision before the end", ends.Add(-time.Second), ends.Add(-time.Minute), c.ReasonDecisionExpired},
		{"decision at the end", ends, ends.Add(-time.Minute), c.ReasonEnded},
		{"decision in the extension, before the end", ends.Add(time.Minute), ends.Add(-time.Minute), c.ReasonEnded},
		{"decision in the extension, during it", ends.Add(time.Minute), ends.Add(30 * time.Second), c.ReasonDecisionExpired},
		{"the close binds", closes.Add(time.Hour), ends.Add(time.Minute), c.ReasonEnded},
	} {
		adm := &AdmissionRecord{DecisionValidUntil: tc.valid}
		if _, got := tokenCap(adm, verdict{dec: c.EntryDecision{ValidUntil: tc.valid}}, gate, tc.now); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

// tx3: a token the provider issued exactly at an end-bound cap that has less
// than MinTokenRemaining left when it is revealed (the clock moved between
// tx2 and tx3) is ended, not token_too_short.
func TestShortHorizonTx3(t *testing.T) {
	e := newEnv(t)
	end := boundAtEnd(e)
	e.clk.Set(end.Add(-MinTokenRemaining))
	e.svc.hooks.afterMint = func() { e.clk.Add(time.Second) }
	if res := e.enter("u1", 1); res.Reason != c.ReasonEnded || res.Credential.Reveal() != "" {
		t.Fatalf("%+v", res)
	}
	// a token issued SHORTER than the cap is still the provider's fault
	e2 := newEnv(t)
	boundAtEnd(e2)
	e2.clk.Set(end.Add(-50 * time.Second))
	e2.tr.tokenOverride = func(r p.TokenRequest) (p.Credential, error) {
		return p.NewIssuedCredential("eyJ.short.sig", e2.clk.Now().Add(10*time.Second)), nil
	}
	if res := e2.enter("u1", 1); res.Reason != c.ReasonTokenTooShort {
		t.Fatalf("%+v", res)
	}
}

// ---- (b) intent recovery -----------------------------------------------------

// failIntent makes the next Enter's intent write fail and returns the
// failure the IntentRecovery hook received.
func failIntent(t *testing.T, e *env, uid string, n int) IntentFailure {
	t.Helper()
	calls := len(e.rec.calls)
	e.db.failRW = func(int) error { return errors.New("storage down") }
	_, err := e.svc.Enter(e.ctx, EnterRequest{UserID: uid, Location: loc, RequestID: rid(n), Role: c.RoleParticipant})
	e.db.failRW = nil
	if !errors.Is(err, ErrServiceUnavailable) || len(e.rec.calls) != calls+1 {
		t.Fatal(err, e.rec.calls)
	}
	return e.rec.calls[calls]
}

func TestIntentFailureCarriesRequesterAndRole(t *testing.T) {
	e := newEnv(t)
	f := failIntent(t, e, "u1", 1)
	if f.UserID != "u1" || f.Role != c.RoleParticipant || f.AttemptID != AttemptID("u1", rid(1)) || f.RequesterVerified ||
		f.Product != product || f.SpaceID != space || f.MeetingID != meetingID || !f.At.Equal(e.clk.Now()) {
		t.Fatalf("%+v", f)
	}
}

func TestSettleIntentFailureVerifiedRequester(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	f := failIntent(t, e, "u1", 1)
	e.clk.Add(5 * time.Minute) // the host task runs later
	asked := len(e.auth.Queries())
	res, err := e.svc.SettleIntentFailure(e.ctx, f)
	if err != nil || res.Attempt != AttemptRefusedService || res.Reason != c.ReasonStorageUnavailable || res.Class != c.ClassService {
		t.Fatalf("%+v %v", res, err)
	}
	// the authority was asked, through the room's transaction, about the press instant
	if q := e.auth.Queries(); len(q) != asked+1 || q[asked].UserID != "u1" || !q[asked].At.Equal(f.At) || q[asked].MeetingID != meetingID {
		t.Fatalf("%+v", q)
	}
	a := e.attempt("u1", 1)
	if a.State != AttemptRefusedService || a.Reason != c.ReasonStorageUnavailable || a.ReviewExcluded || a.Role != c.RoleParticipant ||
		a.location() != loc || !a.ReceivedAt.Equal(f.At) || !a.UpdatedAt.Equal(e.clk.Now()) || a.Epoch != 0 {
		t.Fatalf("%+v", a)
	}
	// replay: the recorded outcome, no second authority call, no write
	e.clk.Add(time.Minute)
	again, err := e.svc.SettleIntentFailure(e.ctx, f)
	if err != nil || again != res || len(e.auth.Queries()) != asked+1 || !e.attempt("u1", 1).UpdatedAt.Equal(a.UpdatedAt) {
		t.Fatalf("%+v %v", again, err)
	}
	// the client's own retry of the same request id gets the same answer
	if r := e.enter("u1", 1); r.Reason != c.ReasonStorageUnavailable || r.Outcome != OutcomeRefused {
		t.Fatalf("%+v", r)
	}
	if st, err := e.svc.Status(e.ctx, StatusRequest{UserID: "u1", Location: loc, RequestID: rid(1)}); err != nil || st.Attempt != AttemptRefusedService {
		t.Fatal(st, err)
	}
	e.assertNothingAllocated()
}

func TestSettleIntentFailurePolicyOutcomes(t *testing.T) {
	t.Run("not a member", func(t *testing.T) {
		e := newEnv(t)
		e.clk.Set(tStart)
		f := failIntent(t, e, "u1", 1)
		e.auth.Set(c.EntryDecision{Reason: c.ReasonNotBooked}, nil)
		res, err := e.svc.SettleIntentFailure(e.ctx, f)
		if err != nil || res.Attempt != AttemptRefusedPolicy || res.Reason != c.ReasonNotBooked {
			t.Fatalf("%+v %v", res, err)
		}
		if a := e.attempt("u1", 1); !a.ReviewExcluded || a.State != AttemptRefusedPolicy {
			t.Fatalf("%+v", a)
		}
		if e.sched.Calls() != 0 {
			t.Fatal("a non-member caused a schedule read")
		}
	})
	t.Run("another space", func(t *testing.T) {
		e := newEnv(t)
		e.clk.Set(tStart)
		f := failIntent(t, e, "u1", 1)
		d := allow("u1", tStart)
		d.SpaceID = "space2"
		e.auth.Set(d, nil)
		if res, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil || res.Reason != c.ReasonNotFound || e.attempt("u1", 1).ReviewExcluded {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("pressed before the room opened", func(t *testing.T) {
		e := newEnv(t)
		e.clk.Set(tStart.Add(-time.Hour))
		f := failIntent(t, e, "u1", 1)
		e.clk.Set(tStart)
		res, err := e.svc.SettleIntentFailure(e.ctx, f)
		if err != nil || res.Reason != c.ReasonOpensLater || !res.OpensAt.Equal(baseSchedule().OpensAt) {
			t.Fatalf("%+v %v", res, err)
		}
		if a := e.attempt("u1", 1); a.ReviewExcluded || a.OpensAt == nil || a.State != AttemptRefusedPolicy {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("pressed in the final seconds", func(t *testing.T) {
		e := newEnv(t)
		end := boundAtEnd(e)
		e.clk.Set(end.Add(-10 * time.Second))
		f := failIntent(t, e, "u1", 1)
		e.clk.Set(end.Add(time.Hour))
		if res, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil || res.Reason != c.ReasonEnded || e.attempt("u1", 1).State != AttemptRefusedPolicy {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("broken schedule, verified member", func(t *testing.T) {
		e := newEnv(t)
		e.clk.Set(tStart)
		f := failIntent(t, e, "u1", 1)
		bad := baseSchedule()
		bad.MeetingID = "other"
		e.sched.Set(bad, nil)
		if res, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil || res.Attempt != AttemptRefusedService ||
			res.Reason != c.ReasonScheduleUnavailable || e.attempt("u1", 1).ReviewExcluded {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("revoked", func(t *testing.T) {
		e := newEnv(t)
		e.clk.Set(tStart)
		f := failIntent(t, e, "u1", 1)
		e.put(RevocationKey(loc, "u1"), &RevocationRecord{UserID: "u1", Reason: c.ReasonRevokedMisconduct, RevokedAt: tStart})
		if res, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil || res.Reason != c.ReasonRevokedMisconduct || !e.attempt("u1", 1).ReviewExcluded {
			t.Fatalf("%+v %v", res, err)
		}
	})
}

// Nothing is recorded while the requester cannot be verified: the host task
// retries later. An unverified requester never forces review.
func TestSettleIntentFailureUnverified(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	f := failIntent(t, e, "u1", 1)
	down := errors.New("down")
	for _, tc := range []struct {
		name string
		set  func()
	}{
		{"authority error", func() { e.auth.Set(c.EntryDecision{}, down) }},
		{"malformed decision", func() { e.auth.Set(c.EntryDecision{Allowed: true}, nil) }},
		{"schedule error", func() { e.sched.Set(baseSchedule(), down) }},
		{"storage", func() { e.db.failRW = func(int) error { return down } }},
		{"attempt read", func() { e.db.fault = failNth("read", "entryAttempts", 1) }},
		{"revocation read", func() { e.db.fault = failNth("read", "revocations", 1) }},
		{"attempt write", func() { e.db.fault = failNth("write", "entryAttempts", 1) }},
	} {
		tc.set()
		if _, err := e.svc.SettleIntentFailure(e.ctx, f); !errors.Is(err, ErrServiceUnavailable) {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if e.has(AttemptKey(f.AttemptID)) {
			t.Fatalf("%s: recorded", tc.name)
		}
		e.auth.Set(allow("u1", tStart), nil)
		e.sched.Set(baseSchedule(), nil)
		e.db.failRW, e.db.fault = nil, nil
	}
	if res, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil || res.Attempt != AttemptRefusedService {
		t.Fatalf("%+v %v", res, err)
	}
}

// An intent that exists (the failed write did commit, or the client retried
// the same request) is never changed: its state is reported.
func TestSettleIntentFailureExistingIntent(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	f := failIntent(t, e, "u1", 1)
	// the failed write committed after all: an unbound received intent
	e.put(AttemptKey(f.AttemptID), &AttemptRecord{UserID: "u1", Product: string(product), SpaceID: string(space), MeetingID: meetingID,
		Role: c.RoleParticipant, State: AttemptReceived, ReceivedAt: f.At, UpdatedAt: f.At})
	asked := len(e.auth.Queries())
	// it may still be in flight: retry later, nothing written, nobody asked
	if _, err := e.svc.SettleIntentFailure(e.ctx, f); !errors.Is(err, ErrServiceUnavailable) || len(e.auth.Queries()) != asked ||
		e.attempt("u1", 1).State != AttemptReceived {
		t.Fatal(err)
	}
	// past the work and settle timeouts nothing can still run it: settled as a fresh one, in the same record
	e.clk.Add(e.svc.cf.work + e.svc.cf.settle)
	res, err := e.svc.SettleIntentFailure(e.ctx, f)
	if a := e.attempt("u1", 1); err != nil || res.Attempt != AttemptRefusedService || res.Reason != c.ReasonStorageUnavailable ||
		!a.ReceivedAt.Equal(f.At) || a.State != AttemptRefusedService {
		t.Fatalf("%+v %v %+v", res, err, a)
	}
	if q := e.auth.Queries(); len(q) != asked+1 || !q[asked].At.Equal(f.At) {
		t.Fatalf("%+v", q)
	}
	// one bound to an admission is the later reconciliation's: reported as received
	e2 := newEnv(t)
	e2.clk.Set(tStart)
	g := failIntent(t, e2, "u1", 1)
	e2.put(AttemptKey(g.AttemptID), &AttemptRecord{UserID: "u1", Product: string(product), SpaceID: string(space), MeetingID: meetingID,
		Role: c.RoleParticipant, State: AttemptReceived, Epoch: 1, AdmissionID: g.AttemptID, ReceivedAt: g.At, UpdatedAt: g.At})
	e2.clk.Add(e2.svc.cf.work + e2.svc.cf.settle)
	if res, err := e2.svc.SettleIntentFailure(e2.ctx, g); err != nil || res.Attempt != AttemptReceived || e2.attempt("u1", 1).State != AttemptReceived {
		t.Fatalf("%+v %v", res, err)
	}
	// an admitted one is returned as it is
	e.mustAdmit("u1", 2)
	h := failIntent(t, e, "u1", 3)
	h.AttemptID = AttemptID("u1", rid(2))
	if res, err := e.svc.SettleIntentFailure(e.ctx, h); err != nil || res.Attempt != AttemptAdmitted {
		t.Fatalf("%+v %v", res, err)
	}
	// the same request id for another room is invalid, nothing written
	other := f
	other.MeetingID = "other"
	if _, err := e.svc.SettleIntentFailure(e.ctx, other); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
}

// m3: the failure carries the press, not the (later) failure of the write.
func TestIntentFailureAtIsThePress(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	pressed := e.clk.Now()
	e.db.failRW = func(int) error { e.clk.Add(10 * time.Second); return errors.New("storage down") }
	if _, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant}); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e.db.failRW = nil
	if f := e.rec.calls[0]; !f.At.Equal(pressed) || e.clk.Now().Equal(pressed) {
		t.Fatalf("%v, pressed %v", f.At, pressed)
	}
	if _, err := e.svc.SettleIntentFailure(e.ctx, e.rec.calls[0]); err != nil || !e.attempt("u1", 1).ReceivedAt.Equal(pressed) {
		t.Fatal(err)
	}
}

// m7: a press slightly ahead of this instance's clock is retried, not dropped.
func TestSettleIntentFailureClockSkew(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	f := failIntent(t, e, "u1", 1)
	f.At = e.clk.Now().Add(MaxRecoverySkew)
	if _, err := e.svc.SettleIntentFailure(e.ctx, f); !errors.Is(err, ErrServiceUnavailable) || e.has(AttemptKey(f.AttemptID)) {
		t.Fatal(err)
	}
	e.clk.Add(MaxRecoverySkew)
	if res, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil || res.Attempt != AttemptRefusedService {
		t.Fatalf("%+v %v", res, err)
	}
}

// Two copies of one task (at-least-once delivery) store one outcome.
func TestSettleIntentFailureDuplicateTasks(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	f := failIntent(t, e, "u1", 1)
	var wg sync.WaitGroup
	results := make([]StatusResult, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); results[i], errs[i] = e.svc.SettleIntentFailure(e.ctx, f) }()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || results[0] != results[1] || results[0].Attempt != AttemptRefusedService {
		t.Fatal(results, errs)
	}
}

func TestSettleIntentFailureInvalid(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	good := failIntent(t, e, "u1", 1)
	for name, mutate := range map[string]func(*IntentFailure){
		"unbound product":  func(f *IntentFailure) { f.Product = "other" },
		"bad location":     func(f *IntentFailure) { f.MeetingID = "a/b" },
		"bad user":         func(f *IntentFailure) { f.UserID = "u 1" },
		"no user":          func(f *IntentFailure) { f.UserID = "" },
		"other user":       func(f *IntentFailure) { f.UserID = "u2" },
		"no separator":     func(f *IntentFailure) { f.AttemptID = "u1" },
		"bad request id":   func(f *IntentFailure) { f.AttemptID = AttemptID("u1", "short") },
		"watching":         func(f *IntentFailure) { f.Role = c.RoleWatching },
		"no role":          func(f *IntentFailure) { f.Role = "" },
		"no instant":       func(f *IntentFailure) { f.At = time.Time{} },
		"far future":       func(f *IntentFailure) { f.At = e.clk.Now().Add(MaxRecoverySkew + time.Second) },
		"verified claimed": func(f *IntentFailure) { f.RequesterVerified = true },
	} {
		f := good
		mutate(&f)
		if _, err := e.svc.SettleIntentFailure(e.ctx, f); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if e.has(AttemptKey(good.AttemptID)) {
		t.Fatal("an invalid failure recorded an outcome")
	}
}

// ---- step 1 and recovery decide alike (review of PR 85, M1) ----------------

// outcome is the class of a press's first-step decision: "admissible" (step
// 1 admitted it to the epoch; recovery stores storage_unavailable),
// "unverified" (nothing verified the requester), or the stored refusal
// (state, reason, review flag).
func outcome(a AttemptRecord) string {
	switch {
	case a.Epoch > 0, a.State == AttemptRefusedService && a.Reason == c.ReasonStorageUnavailable && !a.ReviewExcluded:
		return "admissible"
	case a.Reason == c.ReasonAuthorityUnavailable:
		return "unverified"
	}
	return fmt.Sprintf("%s/%s/excluded=%v", a.State, a.Reason, a.ReviewExcluded)
}

// TestFirstStepParity runs each press through Enter (step 1) and through a
// failed intent settled by SettleIntentFailure a minute later, and requires
// the same outcome class.
func TestFirstStepParity(t *testing.T) {
	inRoom := func(e *env, uid string) { e.clk.Set(tStart); e.mustAdmit(uid, 9) }
	for _, tc := range []struct {
		name  string
		want  string
		setup func(e *env) // sets the clock to the press
	}{
		{"admissible", "admissible", func(e *env) { e.clk.Set(tStart) }},
		{"not booked", "refused_policy/not_booked/excluded=true", func(e *env) {
			e.clk.Set(tStart)
			e.auth.Set(c.EntryDecision{Reason: c.ReasonNotBooked}, nil)
		}},
		{"another space", "refused_policy/not_found/excluded=false", func(e *env) {
			e.clk.Set(tStart)
			e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
				d := allow(q.UserID, q.At)
				d.SpaceID = "space2"
				return d, nil
			})
		}},
		{"before opening", "refused_policy/opens_later/excluded=false", func(e *env) { e.clk.Set(tStart.Add(-time.Hour)) }},
		{"short decision mid-session", "unverified", func(e *env) {
			e.clk.Set(tStart)
			e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
				d := allow(q.UserID, q.At)
				d.ValidUntil = q.At.Add(10 * time.Second)
				return d, nil
			})
		}},
		{"exactly 60 s before the end", "admissible", func(e *env) { e.clk.Set(boundAtEnd(e).Add(-c.MinDecisionHorizon)) }},
		{"final seconds", "refused_policy/ended/excluded=false", func(e *env) { e.clk.Set(boundAtEnd(e).Add(-10 * time.Second)) }},
		{"broken schedule", "refused_service/schedule_unavailable/excluded=false", func(e *env) {
			e.clk.Set(tStart)
			bad := baseSchedule()
			bad.MeetingID = "other"
			e.sched.Set(bad, nil)
		}},
		{"revoked", "refused_policy/revoked_misconduct/excluded=true", func(e *env) {
			e.clk.Set(tStart)
			e.put(RevocationKey(loc, "u1"), &RevocationRecord{UserID: "u1", Reason: c.ReasonRevokedMisconduct, RevokedAt: tStart})
		}},
		{"extension, nobody ever entered", "refused_policy/ended/excluded=false", func(e *env) { e.clk.Set(tStart.Add(22 * time.Minute)) }},
		{"extension, never entered this epoch", "refused_policy/ended/excluded=false", func(e *env) {
			inRoom(e, "u2")
			e.clk.Set(tStart.Add(22 * time.Minute))
		}},
		{"extension, a reconnect", "admissible", func(e *env) {
			inRoom(e, "u1")
			e.clk.Set(tStart.Add(22 * time.Minute))
		}},
		{"gate cancelled before the press", "refused_policy/cancelled/excluded=false", func(e *env) {
			inRoom(e, "u2")
			e.editGate(func(g *GateRecord) { g.beginClose(CloseCancelled, tStart.Add(time.Minute)) })
			e.clk.Set(tStart.Add(2 * time.Minute))
		}},
		{"gate emptied before the press", "refused_policy/ended/excluded=false", func(e *env) {
			inRoom(e, "u1")
			e.editGate(func(g *GateRecord) { g.beginClose(CloseEmptied, tStart.Add(21*time.Minute)) })
			e.clk.Set(tStart.Add(22 * time.Minute))
		}},
		{"epoch past its deadline", "refused_policy/ended/excluded=false", func(e *env) {
			inRoom(e, "u1")
			e.editGate(func(g *GateRecord) { g.ClosesAt = tStart.Add(time.Minute) })
			e.clk.Set(tStart.Add(2 * time.Minute))
		}},
		{"another provider account", "refused_service/provider_unavailable/excluded=false", func(e *env) {
			inRoom(e, "u2")
			e.editGate(func(g *GateRecord) { g.Account = "other" })
			e.clk.Set(tStart.Add(time.Minute))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			tc.setup(e)
			e.enter("u1", 1)
			if got := outcome(e.attempt("u1", 1)); got != tc.want {
				t.Fatalf("step 1: %s, want %s", got, tc.want)
			}
			r := newEnv(t)
			tc.setup(r)
			pressed := r.clk.Now()
			f := failIntent(t, r, "u1", 1)
			r.clk.Add(time.Minute)
			_, err := r.svc.SettleIntentFailure(r.ctx, f)
			got := "unverified"
			if err == nil {
				a := r.attempt("u1", 1)
				got = outcome(a)
				if !a.ReceivedAt.Equal(pressed) {
					t.Fatalf("received %v, pressed %v", a.ReceivedAt, pressed)
				}
			} else if !errors.Is(err, ErrServiceUnavailable) || r.has(AttemptKey(f.AttemptID)) {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("recovery: %s, want %s", got, tc.want)
			}
		})
	}
}

// A gate that closed AFTER the press does not refuse it: the press was
// admissible (the review counts the failure).
func TestSettleIntentFailureGateClosedAfterThePress(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u2", 9)
	e.clk.Set(tStart.Add(time.Minute))
	f := failIntent(t, e, "u1", 1)
	e.editGate(func(g *GateRecord) { g.beginClose(CloseCancelled, tStart.Add(2*time.Minute)) })
	e.clk.Set(tStart.Add(3 * time.Minute))
	if res, err := e.svc.SettleIntentFailure(e.ctx, f); err != nil || res.Reason != c.ReasonStorageUnavailable {
		t.Fatalf("%+v %v", res, err)
	}
}

// The room and its gate are read in the recovery transaction: a failed read
// (or a room without its gate) records nothing.
func TestSettleIntentFailureRoomUnreadable(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u2", 9)
	f := failIntent(t, e, "u1", 1)
	for name, set := range map[string]func(){
		"room read": func() { e.db.fault = failNth("read", "~"+meetingID+"$", 2) },
		"gate read": func() { e.db.fault = failNth("read", "epochs/1$", 2) },
	} {
		set()
		if _, err := e.svc.SettleIntentFailure(e.ctx, f); !errors.Is(err, ErrServiceUnavailable) || e.has(AttemptKey(f.AttemptID)) {
			t.Fatalf("%s: %v", name, err)
		}
		e.db.fault = nil
	}
	e.deleteDoc(EpochKey(loc, 1))
	if _, err := e.svc.SettleIntentFailure(e.ctx, f); !errors.Is(err, ErrServiceUnavailable) || e.has(AttemptKey(f.AttemptID)) {
		t.Fatal(err)
	}
}
