package room4meetingus

import (
	"slices"
	"time"

	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

const (
	retiredNotIssued = "not_issued" // the mint was definitely not applied: no token can exist
	retiredReadback  = "readback"   // two readbacks ConfirmInterval apart left the slot out after expiry+F (ruling R2-M1)
	retiredLeave     = "leave"      // every session it explains left, and a readback after expiry+F left the slot out
)

// offAir reports whether userID may never be on air: a view-only viewer
// (c.KindViewer) by their latest revealed admission, or a person no
// credential of whom was revealed yet (Pending).
func (g *GateRecord) offAir(userID string) bool {
	pe, ok := g.participant(userID)
	return ok && (pe.Pending || pe.currentKind().ViewOnly())
}

// kindSwitch reports an admission of kind whose polarity (view-only or
// sending) differs from the person's latest revealed admission, or from any
// of their active credentials (an unrevealed one included): a viewer called
// on as a speaker, a speaker back to watching. A binding that admits viewers
// allows one device per person (checkDecision), so the person has only
// slot 1: the switch takes it at once, never waiting for presence, and its
// credential is marked Replaces: when tx3 reveals it, it supersedes every
// other active credential of the person, of either polarity, and tx3's
// device-count check (which now matters only outside viewer bindings) is
// skipped for it.
// The new token carries slot 1's provider user id, so the provider
// (enforce_unique_user_ids) drops the old connection when the new one joins.
func (g *GateRecord) kindSwitch(userID string, kind c.ParticipantKind) bool {
	if pe, ok := g.participant(userID); ok && !pe.Pending && pe.currentKind().ViewOnly() != kind.ViewOnly() {
		return true
	}
	return slices.ContainsFunc(g.Credentials, func(cr CredentialEntry) bool {
		return cr.UserID == userID && cr.active() && cr.ViewOnly != kind.ViewOnly()
	})
}

// activeOfPolarity counts the user's active credentials of one polarity.
func (g *GateRecord) activeOfPolarity(userID string, viewOnly bool) int {
	n := 0
	for _, cr := range g.Credentials {
		if cr.UserID == userID && cr.active() && cr.ViewOnly == viewOnly {
			n++
		}
	}
	return n
}

// reveal records, as tx3 reveals the credential rc of kind: the user's
// other active credentials of the other polarity (of either, when rc
// Replaces) are superseded at (their device is replaced on the same
// provider user id, so they stop holding the slot and stay in the safety
// set until retired), and the participant entry takes the kind (the first
// reveal clears Pending and sets Kind; a later one of another kind sets
// CurrentKind).
func (g *GateRecord) reveal(rc CredentialEntry, kind c.ParticipantKind, at time.Time) {
	userID := rc.UserID
	for i := range g.Credentials {
		if cr := &g.Credentials[i]; cr.UserID == userID && cr.AdmissionID != rc.AdmissionID && cr.active() &&
			(rc.Replaces || cr.ViewOnly != kind.ViewOnly()) {
			t := at
			cr.SupersededAt = &t
		}
	}
	for i := range g.Participants {
		if pe := &g.Participants[i]; pe.UserID == userID {
			if pe.Pending {
				pe.Pending, pe.Kind = false, string(kind)
			}
			pe.CurrentKind = ""
			if c.ParticipantKind(pe.Kind) != kind {
				pe.CurrentKind = string(kind)
			}
		}
	}
}

func (g *GateRecord) participant(userID string) (ParticipantEntry, bool) {
	for _, pe := range g.Participants {
		if pe.UserID == userID {
			return pe, true
		}
	}
	return ParticipantEntry{}, false
}

// aliasTaken reports whether another user already holds alias.
func (g *GateRecord) aliasTaken(alias, userID string) bool {
	for _, pe := range g.Participants {
		if pe.Alias == alias && pe.UserID != userID {
			return true
		}
	}
	return false
}

// slotBusy: a slot is busy while ANY of its credentials is active (unretired
// and not superseded) or a connection with its slot id is recorded open
// (plan R4 b-1, R4.1 ruling 1). checkSlots decides a busy slot against a
// presence readback.
func (g *GateRecord) slotBusy(userID, alias string, slot int) bool {
	for _, cr := range g.Credentials {
		if cr.UserID == userID && cr.Slot == slot && cr.active() {
			return true
		}
	}
	return g.connectionOpen(alias, slot)
}

// connectionOpen reports an open-connection marker (open or unresolved) of
// the slot id.
func (g *GateRecord) connectionOpen(alias string, slot int) bool {
	for _, cn := range g.Connections {
		if cn.Alias == alias && cn.Slot == slot && cn.LeftAt == nil {
			return true
		}
	}
	return false
}

// freeSlot is the lowest free slot in 1..maxDevices, or 0.
func (g *GateRecord) freeSlot(userID, alias string, maxDevices int) int {
	for slot := 1; slot <= maxDevices; slot++ {
		if !g.slotBusy(userID, alias, slot) {
			return slot
		}
	}
	return 0
}

// retirable reports whether a readback is due: the gate has an unretired
// credential whose expiry plus the freshness bound has passed at `at`, so a
// readback could retire it, or an unresolved contradiction that only later
// readbacks can resolve (ruling R3-m2).
func (g *GateRecord) retirable(at time.Time, freshness time.Duration) bool {
	if len(g.LiveSuperseded) > 0 {
		return true
	}
	for _, cr := range g.Credentials {
		if cr.RetiredAt == nil && !cr.expiry().Add(freshness).After(at) {
			return true
		}
	}
	return false
}

// openOf counts the user's open admissions.
func (g *GateRecord) openOf(userID string) int {
	n := 0
	for _, oa := range g.OpenAdmissions {
		if oa.UserID == userID {
			n++
		}
	}
	return n
}

func (g *GateRecord) hasOpen(admissionID string) bool {
	for _, oa := range g.OpenAdmissions {
		if oa.AdmissionID == admissionID {
			return true
		}
	}
	return false
}

func (g *GateRecord) removeOpen(admissionID string) {
	kept := g.OpenAdmissions[:0]
	for _, oa := range g.OpenAdmissions {
		if oa.AdmissionID != admissionID {
			kept = append(kept, oa)
		}
	}
	g.OpenAdmissions = kept
}

// entries is what the gate holds; MaxGateEntries caps it.
func (g *GateRecord) entries() int {
	return len(g.Participants) + len(g.OpenAdmissions) + len(g.Credentials) + len(g.Connections)
}

// gateWrite is one transaction's write of a gate. tidy runs on every gate
// write: it drops open admissions past their deadline (their admissions stay
// pending until reconciliation; tx2 refuses them as admission_expired) and
// moves retired credentials out of the gate into credentialLog documents
// written in the same transaction (blind writes of new documents, so all
// reads still come first).
type gateWrite struct {
	gate    *GateRecord
	rec     record.Record
	retired []CredentialEntry
}

func (w *gateWrite) tidy(now time.Time) {
	g := w.gate
	open := g.OpenAdmissions[:0]
	for _, oa := range g.OpenAdmissions {
		if now.Before(oa.Deadline) {
			open = append(open, oa)
		} else {
			g.ExpiredOpenCount++
		}
	}
	g.OpenAdmissions = open
	live := g.Credentials[:0]
	for _, cr := range g.Credentials {
		if cr.RetiredAt == nil {
			live = append(live, cr)
		} else {
			w.retired = append(w.retired, cr)
			g.RetiredCount++
		}
	}
	g.Credentials = live
	g.Challenges = slices.DeleteFunc(g.Challenges, func(ch DeviceChallenge) bool { return !now.Before(ch.At.Add(ChallengeTTL)) })
}

// records tidies once more and returns the gate and its credentialLog records.
func (w *gateWrite) records(loc Location, now time.Time) []record.Record {
	w.tidy(now)
	w.gate.Seq++
	recs := []record.Record{w.rec}
	for i := range w.retired {
		recs = append(recs, record.NewRecordWithData(CredentialLogKey(loc, w.gate.Epoch, w.retired[i].AdmissionID), &w.retired[i]))
	}
	w.retired = nil
	return recs
}

// credentialOf returns the index of the admission's credential entry, or -1.
func (g *GateRecord) credentialOf(admissionID string) int {
	for i, cr := range g.Credentials {
		if cr.AdmissionID == admissionID {
			return i
		}
	}
	return -1
}

// admissionStateFor maps a refusal reason at tx2/tx3 to the admission state.
func admissionStateFor(r c.Reason) AdmissionState {
	switch r {
	case c.ReasonAdmissionExpired, c.ReasonDecisionExpired, c.ReasonTokenTooShort:
		return AdmissionExpired
	case c.ReasonTooManyDevices:
		return AdmissionRefused
	}
	if r.Class() == c.ClassPolicy {
		return AdmissionRevoked
	}
	return AdmissionFailed
}

func attemptStateFor(r c.Reason) AttemptState {
	switch r.Class() {
	case c.ClassPolicy:
		return AttemptRefusedPolicy
	case c.ClassRetry:
		return AttemptRefusedRetry
	}
	return AttemptRefusedService
}

// settle ends an unfinished admission: the admission gets its terminal state,
// a pending admission leaves the open list, and with notIssued the
// admission's credential is retired (only when no token can exist). The
// credential of a possibly-minted token is NEVER retired here: it stays
// counted until a readback retires it. It reports whether the gate changed.
func settle(adm *AdmissionRecord, gate *GateRecord, reason c.Reason, notIssued bool, now time.Time) bool {
	adm.State, adm.Reason, adm.UpdatedAt = admissionStateFor(reason), reason, now
	before := len(gate.OpenAdmissions)
	gate.removeOpen(adm.ID)
	changed := len(gate.OpenAdmissions) != before
	if i := gate.credentialOf(adm.ID); notIssued && i >= 0 && gate.Credentials[i].RetiredAt == nil {
		at := now
		gate.Credentials[i].RetiredAt, gate.Credentials[i].RetiredBy = &at, retiredNotIssued
		changed = true
	}
	return changed
}
