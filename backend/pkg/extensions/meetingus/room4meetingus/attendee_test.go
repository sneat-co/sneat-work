package room4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var subject = c.Subject{Product: product, SpaceID: space, MeetingID: meetingID}

func consentOf(uid string, a c.ConsentAnswer, wording string) c.ConsentChange {
	return c.ConsentChange{Subject: subject, UserID: uid, Answer: a, Wording: wording}
}

func removalOf(uid, by string, r c.Reason) c.Removal {
	return c.Removal{Subject: subject, UserID: uid, By: by, Reason: r}
}

func (e *env) consent(uid string, a c.ConsentAnswer, wording string) *c.Attendee {
	e.t.Helper()
	at, err := e.svc.SetConsent(e.ctx, consentOf(uid, a, wording))
	if err != nil {
		e.t.Fatal(err)
	}
	return at
}

func (e *env) attendee(uid string) *c.Attendee {
	e.t.Helper()
	at, err := e.svc.Attendee(e.ctx, subject, uid)
	if err != nil {
		e.t.Fatal(err)
	}
	return at
}

// storedAttendee is the attendee document exactly as stored (field names
// and nesting), as indented JSON.
func (e *env) storedAttendee(uid string) string {
	e.t.Helper()
	var m map[string]any
	if !e.get(AttendeeKey(loc, uid), &m) {
		e.t.Fatal("no attendee record for", uid)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b) + "\n"
}

func (e *env) noAttendeeWrites() {
	e.t.Helper()
	if w := e.db.writtenJSON(); strings.Contains(w, "/attendees/") {
		e.t.Fatalf("an attendee record was written:\n%s", w)
	}
	if e.has(AttendeeKey(loc, "u1")) {
		e.t.Fatal("an attendee record exists")
	}
}

// The golden record: every field of the approved shape (sheet C, Appendix
// C), stored by a consent and then a removal, read back as stored.
func TestAttendeeGoldenFullRecord(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	e.clk.Set(tStart.Add(12 * time.Minute))
	if _, err := e.svc.Remove(e.ctx, removalOf("u1", "host01", c.ReasonRevokedMisconduct)); err != nil {
		t.Fatal(err)
	}
	got := e.storedAttendee("u1")
	const path = "testdata/attendee-full.json"
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("%s differs from the stored record:\n%s", path, got)
	}
}

// Declining stores nothing: no record is created and nothing is written,
// and neither is a withdrawal of a consent never given, nor the stored
// answer sent again. All are accepted (no error).
func TestDecliningWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	for _, a := range []c.ConsentAnswer{c.ConsentDeclined, c.ConsentWithdrawn} {
		at, err := e.svc.SetConsent(e.ctx, consentOf("u1", a, "broadcast-v1"))
		if err != nil || at != nil {
			t.Fatalf("%s: %+v %v", a, at, err)
		}
	}
	e.noAttendeeWrites()
	if e.attendee("u1") != nil {
		t.Fatal("a record to read")
	}

	// with a stored yes: declining again changes nothing, nor does the same yes
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	before := e.storedAttendee("u1")
	n := len(e.db.writtenJSON())
	e.clk.Set(tStart.Add(time.Minute))
	e.consent("u1", c.ConsentDeclined, "broadcast-v1")
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	if e.storedAttendee("u1") != before || len(e.db.writtenJSON()) != n {
		t.Fatal("a repeat or a decline was stored")
	}
	w, err := e.prepareConsent(consentOf("u1", c.ConsentDeclined, "broadcast-v1"))
	if err != nil || w.Changed() || w.Stored == nil || w.Attendee != w.Stored {
		t.Fatalf("%+v %v", w, err)
	}
}

// The log rule (owner, 2026-11-15): every change is accepted; past
// MaxConsentLog entries the FIRST entry and the newest nine are kept.
func TestConsentLogKeepsFirstAndNewestNine(t *testing.T) {
	e := newEnv(t)
	answers := []c.ConsentAnswer{c.ConsentYes, c.ConsentWithdrawn}
	const changes = 14
	for i := range changes {
		e.clk.Set(tStart.Add(time.Duration(i) * time.Minute))
		at := e.consent("u1", answers[i%2], "broadcast-v1")
		want := min(i+1, c.MaxConsentLog)
		if len(at.ConsentLog) != want {
			t.Fatalf("change %d: %d entries, want %d", i+1, len(at.ConsentLog), want)
		}
	}
	at := e.attendee("u1")
	log := at.ConsentLog
	if len(log) != c.MaxConsentLog {
		t.Fatalf("%d entries", len(log))
	}
	if !log[0].At.Equal(tStart) || log[0].Answer != c.ConsentYes {
		t.Fatalf("the first entry was not kept: %+v", log[0])
	}
	for k := 1; k < c.MaxConsentLog; k++ { // the newest nine: changes 6..14
		i := changes - c.MaxConsentLog + k
		if wantAt := tStart.Add(time.Duration(i) * time.Minute); !log[k].At.Equal(wantAt) || log[k].Answer != answers[i%2] {
			t.Fatalf("entry %d: %+v, want change %d", k, log[k], i+1)
		}
	}
	last := log[len(log)-1]
	if b := at.Consents.Broadcast; b.Answer != last.Answer || !b.At.Equal(last.At) || b.Wording != "broadcast-v1" {
		t.Fatalf("current %+v, last %+v", b, last)
	}
	for _, en := range log {
		if en.Purpose != c.ConsentPurposeBroadcast {
			t.Fatalf("%+v", en)
		}
	}
}

func TestAppendConsentLog(t *testing.T) {
	en := func(n int) c.ConsentLogEntry { return c.ConsentLogEntry{Wording: string(rune('a' + n))} }
	words := func(l []c.ConsentLogEntry) string {
		var s string
		for _, x := range l {
			s += x.Wording
		}
		return s
	}
	var log []c.ConsentLogEntry
	for i := range 10 {
		log = appendConsentLog(log, en(i))
	}
	if got := words(log); got != "abcdefghij" {
		t.Fatal(got)
	}
	if got := words(appendConsentLog(log, en(10))); got != "acdefghijk" {
		t.Fatal(got)
	}
	if words(log) != "abcdefghij" {
		t.Fatal("the stored log was changed in place")
	}
	// a stored log already over the bound (written by hand) still comes back at the bound
	long := append(append([]c.ConsentLogEntry{}, log...), en(10), en(11))
	if got := words(appendConsentLog(long, en(12))); got != "aefghijklm" {
		t.Fatal(got)
	}
}

// A new wording is a change even with the same answer; a withdrawal of a
// withdrawal with another wording is too.
func TestConsentWordingIsPartOfTheChange(t *testing.T) {
	e := newEnv(t)
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	if at := e.consent("u1", c.ConsentYes, "broadcast-v2"); len(at.ConsentLog) != 2 || at.Consents.Broadcast.Wording != "broadcast-v2" {
		t.Fatalf("%+v", at)
	}
	e.consent("u1", c.ConsentWithdrawn, "broadcast-v2")
	if at := e.consent("u1", c.ConsentWithdrawn, "broadcast-v3"); len(at.ConsentLog) != 4 {
		t.Fatalf("%+v", at)
	}
}

// Updates are field-level: a consent change keeps every other field of the
// record (a removal, and a field this code does not know), and a removal
// keeps the consents.
func TestAttendeeUpdatesAreFieldLevel(t *testing.T) {
	e := newEnv(t)
	e.put(AttendeeKey(loc, "u1"), map[string]any{"future": "kept"})
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	if _, err := e.svc.Remove(e.ctx, removalOf("u1", "host01", "")); err != nil {
		t.Fatal(err)
	}
	e.consent("u1", c.ConsentWithdrawn, "broadcast-v1") // a removed person may still withdraw
	var m map[string]any
	e.get(AttendeeKey(loc, "u1"), &m)
	if m["future"] != "kept" || m["removed"] == nil || m["consents"] == nil || m["consentLog"] == nil {
		t.Fatalf("%+v", m)
	}
	at := e.attendee("u1")
	if at.Removed.Reason != c.ReasonNotFound || at.Consents.Broadcast.Answer != c.ConsentWithdrawn || len(at.ConsentLog) != 2 {
		t.Fatalf("%+v", at)
	}
}

// Removal writes the existing revocation (unchanged behaviour: entry refuses
// the person) and Removed with the revocation's time and reason.
func TestRemovalMirrorsTheRevocation(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u2", 1)
	e.clk.Set(tStart.Add(time.Minute))
	at, err := e.svc.Remove(e.ctx, removalOf("u1", "host01", c.ReasonRevokedMisconduct))
	if err != nil {
		t.Fatal(err)
	}
	var rv RevocationRecord
	if !e.get(RevocationKey(loc, "u1"), &rv) {
		t.Fatal("no revocation")
	}
	if rv.UserID != "u1" || rv.Reason != c.ReasonRevokedMisconduct || !rv.RevokedAt.Equal(e.clk.Now()) {
		t.Fatalf("%+v", rv)
	}
	want := c.AttendeeRemoval{At: rv.RevokedAt, By: "host01", Reason: rv.Reason}
	if !sameRemoval(at.Removed, want) || at.Consents != nil || at.ConsentLog != nil {
		t.Fatalf("%+v", at)
	}
	if !e.has(SweepKey(loc, 1)) {
		t.Fatal("the room's epoch was not queued")
	}
	if res := e.enter("u1", 2); res.Reason != c.ReasonRevokedMisconduct {
		t.Fatalf("%+v", res)
	}

	// a second removal keeps the first: no attendee or revocation write
	// (the sweep after it may write the room's own records)
	n := len(e.db.writtenJSON())
	e.clk.Set(tStart.Add(2 * time.Minute))
	again, err := e.svc.Remove(e.ctx, removalOf("u1", "host02", ""))
	if err != nil || !sameRemoval(again.Removed, want) {
		t.Fatalf("%+v %v", again, err)
	}
	if w := e.db.writtenJSON()[n:]; strings.Contains(w, "/attendees/") || strings.Contains(w, "/revocations/") {
		t.Fatalf("a repeat removal wrote:\n%s", w)
	}
}

// A person revoked through RoomLifecycle.Revoke (no attendee record) and
// removed later: Removed takes the revocation's time and reason, the
// revocation is kept as it was.
func TestRemovalAfterAnEarlierRevoke(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.revoke("u1", "")
	e.clk.Set(tStart.Add(time.Minute))
	at, err := e.svc.Remove(e.ctx, removalOf("u1", "host01", c.ReasonRevokedMisconduct))
	if err != nil {
		t.Fatal(err)
	}
	var rv RevocationRecord
	e.get(RevocationKey(loc, "u1"), &rv)
	if rv.Reason != c.ReasonNotFound || !rv.RevokedAt.Equal(tStart) {
		t.Fatalf("the revocation changed: %+v", rv)
	}
	if want := (c.AttendeeRemoval{At: tStart, By: "host01", Reason: c.ReasonNotFound}); !sameRemoval(at.Removed, want) {
		t.Fatalf("%+v", at.Removed)
	}
	if e.roomExists() || e.has(SweepKey(loc, 1)) {
		t.Fatal("a removal before anyone entered allocated something")
	}
}

func sameRemoval(got *c.AttendeeRemoval, want c.AttendeeRemoval) bool {
	return got != nil && got.At.Equal(want.At) && got.By == want.By && got.Reason == want.Reason
}

func (e *env) prepareConsent(ch c.ConsentChange) (w c.AttendeeWrite, err error) {
	err = e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		w, err = e.svc.PrepareConsentInTx(ctx, tx, ch)
		return err
	})
	return w, err
}

// Atomic with what they accompany: the Prepare methods only read, so the
// product can read and write more in the same transaction and Apply last
// (the harness fails a read after a write); a failed Apply commits nothing.
func TestAttendeeWritesComposeInOneTransaction(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u2", 1)
	other := record.NewRecordWithData(record.NewKeyWithID("probe", "p1"), map[string]any{"n": 1})
	err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cw, err := e.svc.PrepareConsentInTx(ctx, tx, consentOf("u1", c.ConsentYes, "broadcast-v1"))
		if err != nil {
			return err
		}
		rw, err := e.svc.PrepareRemovalInTx(ctx, tx, removalOf("u3", "host01", c.ReasonRevokedMisconduct))
		if err != nil {
			return err
		}
		// Prepare both attendee writes before the real stage writer reads
		// and writes the room. Apply must perform no further reads.
		if _, err := e.svc.SetStageInTx(ctx, tx, stageChange(0, "u_host01")); err != nil {
			return err
		}
		if err := tx.Set(ctx, other); err != nil {
			return err
		}
		if !cw.Changed() || !rw.Changed() || cw.Stored != nil || cw.Attendee.Consents.Broadcast.Answer != c.ConsentYes {
			t.Errorf("%+v %+v", cw, rw)
		}
		if err := cw.Apply(ctx, tx); err != nil {
			return err
		}
		return rw.Apply(ctx, tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.attendee("u1") == nil || e.attendee("u3").Removed == nil || !e.has(RevocationKey(loc, "u3")) {
		t.Fatal("not stored")
	}

	if st, err := e.svc.Stage(e.ctx, stageSubject); err != nil || st == nil || st.Rev != 1 || !reflect.DeepEqual(st.OnAir, []string{"u_host01"}) {
		t.Fatalf("stage not committed: %+v %v", st, err)
	}
}

// Failure after the stage, consent and revocation writes must roll all of
// them back, including the sweep queued by removal. Existing data survives.
func TestAttendeeStageTransactionRollsBack(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u2", 1)
	e.consent("u1", c.ConsentYes, "broadcast-v1")
	beforeConsent := e.attendee("u1")
	beforeStage := e.setStage(stageChange(0, "u_host01", "u3"))
	beforeWrites := e.db.writtenJSON()
	beforeSweep, hadSweep := e.sweepQueued(1)
	injected := errors.New("synthetic final attendee write failure")
	e.db.fault = func(op, key string) error {
		if op == "write" && strings.HasSuffix(key, "/attendees/u3") {
			return injected
		}
		return nil
	}
	err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cw, err := e.svc.PrepareConsentInTx(ctx, tx, consentOf("u1", c.ConsentWithdrawn, "broadcast-v1"))
		if err != nil {
			return err
		}
		rw, err := e.svc.PrepareRemovalInTx(ctx, tx, removalOf("u3", "host01", c.ReasonRevokedMisconduct))
		if err != nil {
			return err
		}
		if _, err := e.svc.SetStageInTx(ctx, tx, stageChange(beforeStage.Rev, "u_host01")); err != nil {
			return err
		}
		if err := cw.Apply(ctx, tx); err != nil {
			return err
		}
		return rw.Apply(ctx, tx)
	})
	e.db.fault = nil
	if !errors.Is(err, injected) {
		t.Fatalf("expected final attendee write failure, got %v", err)
	}
	st, stageErr := e.svc.Stage(e.ctx, stageSubject)
	if stageErr != nil || !reflect.DeepEqual(st, &beforeStage) || !reflect.DeepEqual(e.attendee("u1"), beforeConsent) {
		t.Fatalf("existing stage/consent changed: %+v %v", st, stageErr)
	}
	afterSweep, hasSweep := e.sweepQueued(1)
	if hasSweep != hadSweep || !reflect.DeepEqual(afterSweep, beforeSweep) || e.has(RevocationKey(loc, "u3")) || e.has(AttendeeKey(loc, "u3")) || e.db.writtenJSON() != beforeWrites {
		t.Fatal("partial transaction committed")
	}
}

func TestAttendeeRefusals(t *testing.T) {
	e := newEnv(t)
	bad := c.Subject{Product: product, SpaceID: space, MeetingID: "bad id"}
	unbound := c.Subject{Product: "other", SpaceID: space, MeetingID: meetingID}
	for _, ch := range []c.ConsentChange{
		{Subject: bad, UserID: "u1", Answer: c.ConsentYes, Wording: "w1"},
		{Subject: unbound, UserID: "u1", Answer: c.ConsentYes, Wording: "w1"},
		{Subject: subject, UserID: "u 1", Answer: c.ConsentYes, Wording: "w1"},
		{Subject: subject, UserID: "u1", Answer: "maybe", Wording: "w1"},
		{Subject: subject, UserID: "u1", Answer: "", Wording: "w1"},
		{Subject: subject, UserID: "u1", Answer: c.ConsentYes, Wording: ""},
		{Subject: subject, UserID: "u1", Answer: c.ConsentDeclined, Wording: "w/1"},
	} {
		if _, err := e.svc.SetConsent(e.ctx, ch); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%+v: %v", ch, err)
		}
	}
	for _, r := range []c.Removal{
		{Subject: bad, UserID: "u1", By: "h1"},
		{Subject: unbound, UserID: "u1", By: "h1"},
		{Subject: subject, UserID: "u 1", By: "h1"},
		{Subject: subject, UserID: "u1", By: ""},
		{Subject: subject, UserID: "u1", By: "h1", Reason: c.ReasonSuspendedForFunding},
	} {
		if _, err := e.svc.Remove(e.ctx, r); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	for _, q := range []struct {
		s   c.Subject
		uid string
	}{{bad, "u1"}, {unbound, "u1"}, {subject, "u/1"}} {
		if _, err := e.svc.Attendee(e.ctx, q.s, q.uid); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%+v: %v", q, err)
		}
	}
	e.noAttendeeWrites()
}

func TestAttendeeStorageFaults(t *testing.T) {
	e := newEnv(t)
	e.db.fault = failNth("read", "/attendees/u1", 1)
	if _, err := e.svc.SetConsent(e.ctx, consentOf("u1", c.ConsentYes, "w1")); err == nil {
		t.Fatal("consent read")
	}
	e.db.fault = failNth("read", "/attendees/u1", 1)
	if _, err := e.svc.Remove(e.ctx, removalOf("u1", "h1", "")); err == nil {
		t.Fatal("removal read")
	}
	e.db.fault = failNth("read", "/attendees/u1", 1)
	if _, err := e.svc.Attendee(e.ctx, subject, "u1"); err == nil {
		t.Fatal("attendee read")
	}
	e.db.fault = failNth("write", "/attendees/u1", 1)
	if _, err := e.svc.SetConsent(e.ctx, consentOf("u1", c.ConsentYes, "w1")); err == nil {
		t.Fatal("consent create")
	}
	e.db.fault = nil
	e.consent("u1", c.ConsentYes, "w1")
	e.db.fault = failNth("write", "/attendees/u1", 1)
	if _, err := e.svc.SetConsent(e.ctx, consentOf("u1", c.ConsentWithdrawn, "w1")); err == nil {
		t.Fatal("consent update")
	}
	e.db.fault = failNth("write", "/attendees/u1", 1)
	if _, err := e.svc.Remove(e.ctx, removalOf("u1", "h1", "")); err == nil {
		t.Fatal("removal update")
	}
	e.db.fault = nil
	if at := e.attendee("u1"); at.Removed != nil || at.Consents.Broadcast.Answer != c.ConsentYes {
		t.Fatalf("a failed write was stored: %+v", at)
	}
	e.db.fault = failNth("write", "/revocations/u1", 1)
	if _, err := e.svc.Remove(e.ctx, removalOf("u1", "h1", "")); err == nil {
		t.Fatal("revocation write")
	}
	e.db.fault = nil
}

// After the commit Remove sweeps the room at once; a failed sweep is left to
// Tick and the removal still succeeds (as Revoke).
func TestRemoveSweepsTheRoom(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.db.fault = failNth("read", "/revocations/u1", 2) // the sweep's read of the revocations
	if _, err := e.svc.Remove(e.ctx, removalOf("u1", "h1", c.ReasonRevokedMisconduct)); err != nil {
		t.Fatal(err)
	}
	e.db.fault = nil
	if g := e.gate(1); g.ejectionOf("u1") >= 0 {
		t.Fatal("swept despite the fault")
	}
	e.tick()
	if g := e.gate(1); g.ejectionOf("u1") < 0 {
		t.Fatal("not ejected by Tick")
	}

	e2 := newEnv(t)
	e2.clk.Set(tStart)
	e2.mustAdmit("u1", 1)
	if _, err := e2.svc.Remove(e2.ctx, removalOf("u1", "h1", c.ReasonRevokedMisconduct)); err != nil {
		t.Fatal(err)
	}
	if g := e2.gate(1); g.ejectionOf("u1") < 0 {
		t.Fatal("not swept at once")
	}
}

// A CommittedMe room never gets an attendee record: the existing entry,
// revocation and close paths write none.
func TestCommittedMeFlowsWriteNoAttendee(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.mustAdmit("u1", 1)
	e.mustAdmit("u2", 2)
	e.revoke("u2", c.ReasonRevokedMisconduct)
	e.tick()
	e.clk.Set(tStart.Add(time.Hour))
	e.tick()
	if w := e.db.writtenJSON(); strings.Contains(w, "/attendees/") || strings.Contains(w, "consentLog") {
		t.Fatalf("an attendee record was written:\n%s", w)
	}
}

// A stored removal with no revocation (the revocation document lost, for
// example deleted by hand): the removal writes the revocation again, so
// entry refuses the person, and keeps the stored removal.
func TestRemovalRestoresAMissingRevocation(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	first := c.AttendeeRemoval{At: tStart.Add(-time.Hour), By: "host01", Reason: c.ReasonRevokedMisconduct}
	e.put(AttendeeKey(loc, "u1"), &c.Attendee{Removed: &first})
	at, err := e.svc.Remove(e.ctx, removalOf("u1", "host02", c.ReasonRevokedMisconduct))
	if err != nil || !sameRemoval(at.Removed, first) {
		t.Fatalf("%+v %v", at, err)
	}
	if !e.has(RevocationKey(loc, "u1")) || !sameRemoval(e.attendee("u1").Removed, first) {
		t.Fatal("not restored")
	}
	if res := e.enter("u1", 1); res.Reason != c.ReasonRevokedMisconduct {
		t.Fatalf("%+v", res)
	}
}

// Separate preparations must not silently overwrite the same new attendee.
func TestSeparateAbsentAttendeeWritesDoNotLoseFields(t *testing.T) {
	for _, removalFirst := range []bool{false, true} {
		t.Run(fmt.Sprint("removalFirst=", removalFirst), func(t *testing.T) {
			e := newEnv(t)
			e.clk.Set(tStart)
			e.mustAdmit("u2", 1)
			beforeSweep, hadSweep := e.sweepQueued(1)
			// Use the underlying DAL here: the strict transaction harness rejects
			// duplicate full writes before the storage adapter can demonstrate them.
			err := e.db.DB.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				cw, err := e.svc.PrepareConsentInTx(ctx, tx, consentOf("u1", c.ConsentYes, "broadcast-v1"))
				if err != nil {
					return err
				}
				rw, err := e.svc.PrepareRemovalInTx(ctx, tx, removalOf("u1", "host01", c.ReasonRevokedMisconduct))
				if err != nil {
					return err
				}
				writes := []c.AttendeeWrite{cw, rw}
				if removalFirst {
					writes[0], writes[1] = writes[1], writes[0]
				}
				for _, w := range writes {
					if err := w.Apply(ctx, tx); err != nil {
						return err
					}
				}
				return nil
			})
			if err == nil {
				t.Fatal("duplicate attendee creation should fail closed")
			}
			afterSweep, hasSweep := e.sweepQueued(1)
			if e.attendee("u1") != nil || e.has(RevocationKey(loc, "u1")) || hasSweep != hadSweep || !reflect.DeepEqual(afterSweep, beforeSweep) {
				t.Fatal("failed duplicate creation committed partial changes")
			}
		})
	}
}

func TestCombinedAttendeeChangesWithStage(t *testing.T) {
	for _, answer := range []c.ConsentAnswer{c.ConsentYes, c.ConsentDeclined, c.ConsentWithdrawn} {
		t.Run(string(answer), func(t *testing.T) {
			e := newEnv(t)
			e.clk.Set(tStart)
			e.mustAdmit("u2", 1)
			if answer == c.ConsentWithdrawn {
				e.consent("u1", c.ConsentYes, "broadcast-v1")
			}
			ch := consentOf("u1", answer, "broadcast-v1")
			r := removalOf("u1", "host01", c.ReasonRevokedMisconduct)
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				w, err := e.svc.PrepareAttendeeChangesInTx(ctx, tx, c.AttendeeChanges{Consent: &ch, Removal: &r})
				if err != nil {
					return err
				}
				if _, err := e.svc.SetStageInTx(ctx, tx, stageChange(0, "u_host01")); err != nil {
					return err
				}
				return w.Apply(ctx, tx)
			})
			if err != nil {
				t.Fatal(err)
			}
			at := e.attendee("u1")
			if at == nil || at.Removed == nil || at.Removed.Reason != c.ReasonRevokedMisconduct || !e.has(RevocationKey(loc, "u1")) || !e.has(SweepKey(loc, 1)) {
				t.Fatalf("removal missing: %+v", at)
			}
			if answer == c.ConsentDeclined {
				if at.Consents != nil || len(at.ConsentLog) != 0 {
					t.Fatal("decline stored consent")
				}
			} else {
				wantLog := 1
				if answer == c.ConsentWithdrawn {
					wantLog = 2
				}
				if at.Consents == nil || at.Consents.Broadcast.Answer != answer || len(at.ConsentLog) != wantLog {
					t.Fatalf("consent missing: %+v", at)
				}
			}
			st, err := e.svc.Stage(e.ctx, stageSubject)
			if err != nil || st == nil || st.Rev != 1 {
				t.Fatalf("stage missing: %+v %v", st, err)
			}
		})
	}
}

func TestCombinedAttendeeChangesRejectConflictsBeforeReads(t *testing.T) {
	ch := consentOf("u1", c.ConsentYes, "broadcast-v1")
	wrongUser := removalOf("u3", "host01", c.ReasonRevokedMisconduct)
	wrongRoom := removalOf("u1", "host01", c.ReasonRevokedMisconduct)
	wrongRoom.MeetingID = "other"
	for _, changes := range []c.AttendeeChanges{{}, {Consent: &ch, Removal: &wrongUser}, {Consent: &ch, Removal: &wrongRoom}} {
		e := newEnv(t)
		err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := e.svc.PrepareAttendeeChangesInTx(ctx, tx, changes)
			return err
		})
		if !errors.Is(err, ErrInvalidRequest) || len(e.db.reads) != 0 || e.db.writtenJSON() != "" {
			t.Fatalf("invalid combined request accessed storage: %v", err)
		}
	}
}

func TestCombinedAttendeeChangesRollBackWithStage(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint("existing=", existing), func(t *testing.T) {
			e := newEnv(t)
			e.clk.Set(tStart)
			e.mustAdmit("u2", 1)
			beforeSweep, hadSweep := e.sweepQueued(1)
			answer := c.ConsentYes
			if existing {
				e.consent("u1", c.ConsentYes, "broadcast-v1")
				answer = c.ConsentWithdrawn
			}
			before := e.attendee("u1")
			beforeStage := e.setStage(stageChange(0, "u_host01", "u1"))
			ch := consentOf("u1", answer, "broadcast-v1")
			r := removalOf("u1", "host01", c.ReasonRevokedMisconduct)
			injected := errors.New("synthetic combined write failure")
			e.db.fault = func(op, key string) error {
				if op == "write" && strings.HasSuffix(key, "/attendees/u1") {
					return injected
				}
				return nil
			}
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				w, err := e.svc.PrepareAttendeeChangesInTx(ctx, tx, c.AttendeeChanges{Consent: &ch, Removal: &r})
				if err != nil {
					return err
				}
				if _, err := e.svc.SetStageInTx(ctx, tx, stageChange(beforeStage.Rev, "u_host01")); err != nil {
					return err
				}
				return w.Apply(ctx, tx)
			})
			e.db.fault = nil
			if !errors.Is(err, injected) {
				t.Fatalf("expected final combined-write failure, got %v", err)
			}
			st, err := e.svc.Stage(e.ctx, stageSubject)
			afterSweep, hasSweep := e.sweepQueued(1)
			if err != nil || !reflect.DeepEqual(st, &beforeStage) || !reflect.DeepEqual(e.attendee("u1"), before) || e.has(RevocationKey(loc, "u1")) || hasSweep != hadSweep || !reflect.DeepEqual(afterSweep, beforeSweep) {
				t.Fatalf("partial combined transaction committed: %+v %v", st, err)
			}
		})
	}
}
