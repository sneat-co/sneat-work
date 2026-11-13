package room4meetingus

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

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
		if !claimable(g.Provider, now) {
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
	room, perr := e.s.cf.transport.EnsureRoom(ectx, gate.RoomName, p.GroupProfile(gate.ClosesAt))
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

// claimID identifies the claimant: the admission (one owner per admission).
func (e *entry) claimID() string { return digest("claim", e.id)[:24] }

// RetireCredentials retires every credential of the epoch that plan R4.1
// ruling 1 allows: BOTH (a) a fresh provider presence readback, taken after
// the credential's expiry (the later of planned and issued) plus the
// freshness bound F, shows no connection with its slot id, AND (b) no open
// connection for that slot is recorded on the gate. "Used and the person
// left" is not enough while the token is unexpired. A failed readback retires
// nothing. The readback is never served from the State cache, and it is
// single-flight and at most one per ReadbackInterval per room: a throttled
// call returns 0 with no provider call. It returns the number retired; the
// retired entries move from the gate to credentialLog documents.
func (s *Service) RetireCredentials(ctx context.Context, loc Location, epoch int) (int, error) {
	if !loc.valid() || epoch < 1 {
		return 0, ErrInvalidRequest
	}
	return s.retire(ctx, loc, epoch, "")
}

// retire is RetireCredentials, also rate limited per person when userID is set.
func (s *Service) retire(ctx context.Context, loc Location, epoch int, userID string) (int, error) {
	at := s.now() // the readback below is taken after this instant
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
	if !gate.retirable(userID, at, s.cf.freshness) {
		return 0, nil
	}
	keys := []string{roomReadbackKey(loc, epoch)}
	if userID != "" {
		keys = append(keys, personReadbackKey(loc, epoch, userID))
	}
	release, ok := s.readbacks.acquire(at, s.cf.readback, keys...)
	if !ok {
		return 0, nil
	}
	defer release()
	present, err := s.cf.transport.Presence(ctx, gate.RoomName)
	if err != nil {
		return 0, err
	}
	connected := map[string]bool{}
	for _, pp := range present {
		connected[pp.UserID] = true
	}
	n := 0
	err = s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		n = 0
		g, rec, err := readGate(ctx, tx, loc, epoch)
		if err != nil {
			return err
		}
		for i := range g.Credentials {
			cr := &g.Credentials[i]
			if cr.RetiredAt == nil && !cr.expiry().Add(s.cf.freshness).After(at) &&
				!connected[cr.Alias+"-"+strconv.Itoa(cr.Slot)] && !g.connectionOpen(cr.Alias, cr.Slot) {
				t := at
				cr.RetiredAt, cr.RetiredBy = &t, retiredReadback
				n++
			}
		}
		if n == 0 {
			return nil
		}
		w := &gateWrite{gate: g, rec: rec}
		return tx.SetMulti(ctx, w.records(loc, s.now()))
	})
	return n, err
}
