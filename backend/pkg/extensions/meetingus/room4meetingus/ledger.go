package room4meetingus

import (
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

const (
	retiredNotIssued = "not_issued" // the mint was definitely not applied: no token can exist
	retiredReadback  = "readback"   // ruling 1: readback after expiry+F showed no connection, none recorded
)

// participant returns the user's alias entry in this epoch.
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

// slotBusy: a slot is busy while ANY of its credentials is unretired or a
// connection with its slot id is recorded open (plan R4 b-1, R4.1 ruling 1).
func (g *GateRecord) slotBusy(userID, alias string, slot int) bool {
	for _, cr := range g.Credentials {
		if cr.UserID == userID && cr.Slot == slot && cr.RetiredAt == nil {
			return true
		}
	}
	return g.connectionOpen(alias, slot)
}

// connectionOpen reports a recorded, not-yet-left connection of the slot id.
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

// retirable reports whether the user (any user for "") has an unretired
// credential whose expiry plus the freshness bound has passed at `at`, so a
// readback could retire it.
func (g *GateRecord) retirable(userID string, at time.Time, freshness time.Duration) bool {
	for _, cr := range g.Credentials {
		if (userID == "" || cr.UserID == userID) && cr.RetiredAt == nil && !cr.PlannedExpiry.Add(freshness).After(at) {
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
	if r.Class() == c.ClassPolicy {
		return AttemptRefusedPolicy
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
	if changed {
		gate.Seq++
	}
	return changed
}
