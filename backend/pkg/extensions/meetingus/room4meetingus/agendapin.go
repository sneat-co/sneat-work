package room4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// PinnedPlan is a snapshot of the product's agenda plan stored on the epoch's
// gate (PR 79 B1, 2026-11-13, pending founder confirmation). JSON is the
// plan's exact encoding (instants, durations and nil-versus-empty lists
// survive every store); Hash is its SHA-256, which readers compare with the
// live plan's to flag a plan changed after the pin.
type PinnedPlan struct {
	JSON     string    `json:"json" firestore:"json"`
	Hash     string    `json:"hash" firestore:"hash"`
	PinnedAt time.Time `json:"pinnedAt" firestore:"pinnedAt"`
}

// PinPlan snapshots p at the instant at.
func PinPlan(p c.AgendaPlan, at time.Time) *PinnedPlan {
	b := encodePlan(p)
	return &PinnedPlan{JSON: string(b), Hash: hashOf(b), PinnedAt: at}
}

// PlanHash is the hash a PinnedPlan of p carries (instants in UTC, so a
// zone change alone is not a plan change).
func PlanHash(p c.AgendaPlan) string { return hashOf(encodePlan(p)) }

func encodePlan(p c.AgendaPlan) []byte {
	p.StartsAt, p.EndsAt = p.StartsAt.UTC(), p.EndsAt.UTC()
	b, _ := json.Marshal(p) // plain fields only: always encodable
	return b
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Plan decodes the pinned plan (an undecodable pin is an error: fail closed).
func (p *PinnedPlan) Plan() (c.AgendaPlan, error) {
	var out c.AgendaPlan
	err := json.Unmarshal([]byte(p.JSON), &out)
	return out, err
}

// Frozen reports whether the pin can no longer change: from the scheduled
// start on, the pinned plan is the agenda's plan for the rest of the epoch.
func (p *PinnedPlan) Frozen(startsAt, now time.Time) bool {
	return p != nil && !now.Before(startsAt)
}

// readAgendaPlan reads the product's plan for this entry in its own
// read-only transaction, AFTER tx1 admitted the requester and before tx2
// (PR 79 R3-m3: a non-member causes no plan read; R2-M1: a failing plan
// source never blocks entry). On an error (logged) or without an agenda the
// entry carries no plan and tx2 keeps whatever pin the gate has.
func (e *entry) readAgendaPlan(ctx context.Context) {
	if e.b.Agenda == nil {
		return
	}
	at := e.s.now()
	var p c.AgendaPlan
	err := e.s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		p, err = e.b.Agenda.AgendaPlan(ctx, ReadOnly(tx), c.Subject{Product: e.loc.Product, SpaceID: e.loc.SpaceID, MeetingID: e.loc.MeetingID})
		return err
	})
	if err != nil {
		logus.Errorf(ctx, "meetingus room: agenda plan unavailable at entry, pin kept: session=%s attempt=%s: %v", e.loc.MeetingID, e.id, err)
		return
	}
	e.plan = PinPlan(p, at)
}

// pinAgenda puts the entry's plan read on gate, inside tx2 just before its
// writes (R3-m3): only while the transaction's own clock (re-read here, at commit
// time) is before StartsAt, and only when the read is newer than the gate's
// pin; with no pin at all the first entry pins whenever it commits. A
// transaction that commits at or after StartsAt never replaces a pin
// (R2-m1). No read: nothing here can fail.
func (e *entry) pinAgenda(gate *GateRecord) {
	switch {
	case e.plan == nil:
	case gate.AgendaPlan == nil:
		gate.AgendaPlan = e.plan
	case e.s.now().Before(gate.StartsAt) && e.plan.PinnedAt.After(gate.AgendaPlan.PinnedAt):
		gate.AgendaPlan = e.plan
	}
}
