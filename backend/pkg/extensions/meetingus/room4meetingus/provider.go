package room4meetingus

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// readGate reads the gate of epoch inside tx.
func readGate(ctx context.Context, tx dal.ReadSession, loc Location, epoch int) (*GateRecord, record.Record, error) {
	gate := &GateRecord{}
	rec := record.NewRecordWithData(EpochKey(loc, epoch), gate)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return nil, nil, err
	}
	if !rec.Exists() {
		return nil, nil, errStorage
	}
	return gate, rec, nil
}

// ensureProvider makes the epoch's provider room ready. Exactly one entrant
// at a time holds the creation claim and calls EnsureRoom, always under the
// epoch's stored name; the others poll the gate with read-only reads and open
// a read-write claim transaction only when the gate looks claimable. A claim
// whose holder vanished expires after ClaimTTL and is taken over (same name).
func (e *entry) ensureProvider(ctx context.Context, epoch int) (GateRecord, error) {
	maxPolls := int(e.s.cf.claimTTL/e.s.cf.poll) + 2
	for polls := 0; ; polls++ {
		var gate GateRecord
		err := e.s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			g, _, err := readGate(ctx, tx, e.loc, epoch)
			if err == nil {
				gate = *g
			}
			return err
		})
		if err != nil {
			return gate, err
		}
		switch {
		case gate.State != GateOpen:
			return gate, &closedError{reason: gate.closedRefusal()} // never create a room for a closing epoch
		case !e.s.now().Before(gate.ClosesAt):
			return gate, &closedError{reason: c.ReasonEnded} // nor for one past its deadline (the sweep closes it)
		}
		claimed := false
		if gate.Provider.State != ProviderReady && gate.Provider.State != ProviderFailed && claimable(gate.Provider, e.s.now()) {
			if gate, claimed, err = e.claim(ctx, epoch); err != nil {
				return gate, err
			}
		}
		switch {
		case gate.Provider.State == ProviderReady:
			return gate, nil
		case gate.Provider.State == ProviderFailed:
			return gate, errProvider
		case claimed:
			return e.ensure(ctx, epoch, gate)
		case polls >= maxPolls:
			return gate, errProvider
		}
		if err := e.s.cf.sleep(ctx, e.s.cf.poll); err != nil {
			return gate, errProvider
		}
	}
}

func claimable(pr ProviderRecord, now time.Time) bool {
	return pr.State == ProviderNone || pr.State == ProviderUnknown || (pr.State == ProviderCreating && !now.Before(pr.ClaimUntil))
}

func (e *entry) claim(ctx context.Context, epoch int) (gate GateRecord, claimed bool, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		claimed = false
		now := e.s.now()
		g, rec, err := readGate(ctx, tx, e.loc, epoch)
		if err != nil {
			return err
		}
		gate = *g
		if g.State != GateOpen || !claimable(g.Provider, now) {
			return nil
		}
		g.Provider = ProviderRecord{State: ProviderCreating, ClaimID: e.claimID(), ClaimUntil: now.Add(e.s.cf.claimTTL), URL: g.Provider.URL,
			Attempts: g.Provider.Attempts + 1, UpdatedAt: now}
		w := &gateWrite{gate: g, rec: rec}
		recs := w.records(e.loc, now)
		gate, claimed = *g, true
		return tx.SetMulti(ctx, recs)
	})
	return gate, claimed, err
}

// providerOutcome maps an EnsureRoom result to the next provider state.
func providerOutcome(err error) ProviderState {
	switch {
	case err == nil:
		return ProviderReady
	case errors.Is(err, p.ErrMismatch):
		return ProviderFailed
	case p.DefinitelyNotApplied(err):
		return ProviderNone
	}
	return ProviderUnknown // unknown outcome or an unfinished readback: re-ensure under the same name
}

func (e *entry) ensure(ctx context.Context, epoch int, gate GateRecord) (GateRecord, error) {
	ectx, cancel := context.WithTimeout(ctx, e.s.cf.claimTTL*4/5)
	room, perr := e.s.cf.transport.EnsureRoom(ectx, gate.RoomName, gate.roomProfile(e.b.Room, gate.ClosesAt))
	cancel()
	next := providerOutcome(perr)
	err := e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := e.s.now()
		g, rec, err := readGate(ctx, tx, e.loc, epoch)
		if err != nil {
			return err
		}
		gate = *g
		pr := g.Provider
		// Leave a terminal state alone, and never let a non-ready result
		// overwrite a claim another entrant took over.
		if pr.State == ProviderReady || pr.State == ProviderFailed ||
			(next != ProviderReady && (pr.State != ProviderCreating || pr.ClaimID != e.claimID())) {
			return nil
		}
		g.Provider = ProviderRecord{State: next, URL: pr.URL, Attempts: pr.Attempts, UpdatedAt: now}
		if next == ProviderUnknown {
			g.Provider.ClaimUntil = pr.ClaimUntil // a create with an unknown outcome may still apply until then
		}
		if next == ProviderReady {
			g.Provider.URL = room.URL
		}
		w := &gateWrite{gate: g, rec: rec}
		recs := w.records(e.loc, now)
		gate = *g
		return tx.SetMulti(ctx, recs)
	})
	if err != nil {
		return gate, err
	}
	if gate.Provider.State != ProviderReady {
		return gate, errProvider
	}
	return gate, nil
}

// closedError: the epoch closed while the entry was under way.
type closedError struct{ reason c.Reason }

func (e *closedError) Error() string {
	return "room4meetingus: epoch closed (" + string(e.reason) + ")"
}

// claimID identifies the claimant: the admission (one owner per admission).
func (e *entry) claimID() string { return digest("claim", e.id)[:24] }

// RetireCredentials retires every credential of the epoch whose retirement
// is CONFIRMED (plan R4.1 ruling 1 as tightened by ruling R2-M1): past its
// expiry (the later of planned and issued) plus the freshness bound F, not
// shown by a presence readback, no open connection recorded for its slot,
// AND either a leave event for every session it explains or two readbacks at
// least ConfirmInterval apart that both left the slot out. One readback
// alone never retires. It applies the room's presence snapshot (cached for
// ReadbackInterval, single-flight per room) to every participant with an
// unretired credential or a marker, recording the omissions that a later
// readback confirms. A throttled call returns 0 with no provider call; a
// failed readback retires nothing. It returns the number retired; the
// retired entries move from the gate to credentialLog documents.
func (s *Service) RetireCredentials(ctx context.Context, loc Location, epoch int) (int, error) {
	if !loc.valid() || epoch < 1 {
		return 0, ErrInvalidRequest
	}
	return s.retire(ctx, loc, epoch)
}

// retire is RetireCredentials after input validation.
func (s *Service) retire(ctx context.Context, loc Location, epoch int) (int, error) {
	var gate GateRecord
	if err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		g, _, err := readGate(ctx, tx, loc, epoch)
		if err == nil {
			gate = *g
		}
		return err
	}); err != nil {
		return 0, err
	}
	if !gate.retirable(s.now(), s.cf.freshness) {
		return 0, nil
	}
	sn, err := s.snapshot(ctx, loc, epoch, gate.RoomName)
	switch {
	case errors.Is(err, errReadbackThrottled):
		return 0, nil
	case err != nil:
		return 0, err
	}
	return s.applyReadback(ctx, loc, epoch, sn, "")
}
