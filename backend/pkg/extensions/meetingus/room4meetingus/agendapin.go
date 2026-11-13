package room4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/dal-go/dalgo/dal"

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

// pinAgenda pins the product's plan on gate when the binding has an agenda:
// before the start every entry re-pins (latest wins); from the start an
// existing pin is frozen and only a missing one is written. It only reads
// (through tx) and must run before the entry's writes. A plan read error
// fails the entry (a failed transactional read is never swallowed).
func (e *entry) pinAgenda(ctx context.Context, tx dal.ReadTransaction, gate *GateRecord, now time.Time) error {
	if e.b.Agenda == nil || gate.AgendaPlan.Frozen(gate.StartsAt, now) {
		return nil
	}
	p, err := e.b.Agenda.AgendaPlan(ctx, ReadOnly(tx), c.Subject{Product: e.loc.Product, SpaceID: e.loc.SpaceID, MeetingID: e.loc.MeetingID})
	if err != nil {
		return err
	}
	gate.AgendaPlan = PinPlan(p, now)
	return nil
}
