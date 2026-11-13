package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// errReadbackThrottled: the rate limit allowed no presence readback now.
var errReadbackThrottled = errors.New("room4meetingus: presence readback throttled")

// readConnections reads the alias's connections document; a missing one is
// returned empty (Exists false).
func readConnections(ctx context.Context, tx dal.ReadSession, loc Location, epoch int, alias string) (*ConnectionsRecord, record.Record, error) {
	doc := &ConnectionsRecord{}
	rec := record.NewRecordWithData(ConnectionsKey(loc, epoch, alias), doc)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return nil, nil, err
	}
	if !rec.Exists() {
		*doc = ConnectionsRecord{Epoch: epoch, Alias: alias, Sessions: []SessionFact{}}
	}
	return doc, rec, nil
}

// uncertainSlots lists the slots in 1..maxDevices that are busy only through
// the system's own uncertainty (plan ruling M1, 2026-11-13): every unretired
// credential of the slot has expired, and the slot was not shown connected by
// a readback taken less than `fresh` before now. Such a slot is busy because
// of an open or unresolved marker (a leave not yet received) or a credential
// not yet retired. A slot with an unexpired credential, or that the provider
// still shows, is genuinely busy.
//
// clearable lists the uncertain slots a readback taken now can free: every
// blocker is at least F old (each unretired credential past expiry+F, each
// marker's join at least F before now), so a readback that does not show the
// slot proves it free.
func (g *GateRecord) uncertainSlots(userID, alias string, maxDevices int, now time.Time, rb *ReadbackFact, fresh,
	freshness time.Duration) (uncertain, clearable []int) {
	for slot := 1; slot <= maxDevices; slot++ {
		live, settled := false, true
		for _, cr := range g.Credentials {
			if cr.UserID == userID && cr.Slot == slot && cr.RetiredAt == nil {
				live = live || cr.expiry().After(now)
				settled = settled && !cr.expiry().Add(freshness).After(now)
			}
		}
		for _, cn := range g.Connections {
			if cn.Alias == alias && cn.Slot == slot {
				settled = settled && !cn.JoinedAt.Add(freshness).After(now)
			}
		}
		if live || (rb != nil && now.Sub(rb.At) < fresh && slices.Contains(rb.Shown, slot)) {
			continue
		}
		uncertain = append(uncertain, slot)
		if settled {
			clearable = append(clearable, slot)
		}
	}
	return uncertain, clearable
}

// reconcile takes a fresh provider presence readback for the user (rate
// limited and single-flight per room and per person, like retirement) and
// records what it shows in the alias's connections document:
//   - every slot of the alias it does not show gets Absent = the instant
//     before the call less F, so each session that joined by then counts as
//     ended (markers re-derived: open and unresolved markers of such slots
//     disappear; the facts keep a lost_leave gap);
//   - the readback itself (instant and shown slots), so entries within the
//     readback interval reuse it instead of calling again;
//   - the user's credentials past expiry+F whose slot is neither shown nor
//     marked are retired (ruling 1).
//
// A throttled or failed readback changes nothing and returns an error.
func (s *Service) reconcile(ctx context.Context, loc Location, epoch int, userID string) error {
	at := s.now() // the readback below is taken after this instant
	var gate GateRecord
	if err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		g, _, err := readGate(ctx, tx, loc, epoch)
		if err == nil {
			gate = *g
		}
		return err
	}); err != nil {
		return err
	}
	pe, known := gate.participant(userID)
	if !known {
		return nil
	}
	release, ok := s.readbacks.acquire(at, s.cf.readback, roomReadbackKey(loc, epoch), personReadbackKey(loc, epoch, userID))
	if !ok {
		return errReadbackThrottled
	}
	defer release()
	present, err := s.cf.transport.Presence(ctx, gate.RoomName)
	if err != nil {
		return err
	}
	shown := []int{}
	for _, pp := range present {
		if a, slot, ok := p.SplitUserID(pp.UserID); ok && a.String() == pe.Alias && !slices.Contains(shown, slot) {
			shown = append(shown, slot)
		}
	}
	slices.Sort(shown)
	return s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		g, gateRec, err := readGate(ctx, tx, loc, epoch)
		if err != nil {
			return err
		}
		doc, docRec, err := readConnections(ctx, tx, loc, epoch, pe.Alias)
		if err != nil {
			return err
		}
		through := at.Add(-s.cf.freshness)
		for _, slot := range knownSlots(g, doc, userID, pe.Alias) {
			if !slices.Contains(shown, slot) {
				laterSlotTime(&doc.Absent, slot, through)
			}
		}
		if doc.Readback == nil || at.After(doc.Readback.At) {
			doc.Readback = &ReadbackFact{At: at, Shown: shown}
		}
		changed := g.setMarkers(pe.Alias, doc.Markers())
		for i := range g.Credentials {
			cr := &g.Credentials[i]
			if cr.UserID == userID && cr.RetiredAt == nil && !cr.expiry().Add(s.cf.freshness).After(at) &&
				!slices.Contains(shown, cr.Slot) && !g.connectionOpen(pe.Alias, cr.Slot) {
				t := at
				cr.RetiredAt, cr.RetiredBy = &t, retiredReadback
				changed = true
			}
		}
		writes := []record.Record{docRec}
		if changed {
			w := &gateWrite{gate: g, rec: gateRec}
			writes = append(writes, w.records(loc, s.now())...)
		}
		return tx.SetMulti(ctx, writes)
	})
}

// knownSlots lists every slot the gate or the document knows for the alias.
func knownSlots(g *GateRecord, doc *ConnectionsRecord, userID, alias string) []int {
	var slots []int
	add := func(slot int) {
		if !slices.Contains(slots, slot) {
			slots = append(slots, slot)
		}
	}
	for _, cr := range g.Credentials {
		if cr.UserID == userID {
			add(cr.Slot)
		}
	}
	for _, cn := range g.Connections {
		if cn.Alias == alias {
			add(cn.Slot)
		}
	}
	for _, s := range doc.Sessions {
		add(s.Slot)
	}
	for _, oj := range doc.OverflowJoins {
		add(oj.Slot)
	}
	return slots
}
