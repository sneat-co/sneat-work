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

// errReadbackThrottled: a readback of the room is in flight or was taken (and
// failed) less than ReadbackInterval ago.
var errReadbackThrottled = errors.New("room4meetingus: presence readback throttled")

// Bounds of the readback facts of one connections document.
const (
	// MaxSupersessionsPerAlias caps ConnectionsRecord.Supersessions; beyond it
	// the last entry widens (earliest instant, latest Through), which can only
	// flag more superseded_live, never fewer.
	MaxSupersessionsPerAlias = 64
	// maxOmissionsPerSlot caps the readback instants kept per slot while an
	// omission is not yet confirmed (about ConfirmInterval / ReadbackInterval).
	maxOmissionsPerSlot = 16
)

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

// presenceSnapshot is one provider presence readback of a room: At is the
// instant before the call. It is cached per room for ReadbackInterval and
// every member is evaluated against it (ruling R2-m1).
type presenceSnapshot struct {
	At      time.Time
	Present []p.PresentParticipant
}

// shownSlots lists, sorted, the slots of alias the snapshot shows connected.
func (sn presenceSnapshot) shownSlots(alias string) []int {
	shown := []int{}
	for _, pp := range sn.Present {
		if a, slot, ok := p.SplitUserID(pp.UserID); ok && a.String() == alias && !slices.Contains(shown, slot) {
			shown = append(shown, slot)
		}
	}
	slices.Sort(shown)
	return shown
}

func (sn presenceSnapshot) shows(alias string, slot int) bool {
	return slices.Contains(sn.shownSlots(alias), slot)
}

// snapshot returns the room's presence snapshot: the cached one while it is
// younger than ReadbackInterval, else a new readback (single-flight per room,
// at most one per interval). A throttled call is errReadbackThrottled; a
// failed readback is cached as nothing.
func (s *Service) snapshot(ctx context.Context, loc Location, epoch int, room string) (presenceSnapshot, error) {
	key := roomReadbackKey(loc, epoch)
	now := s.now()
	if sn, ok := s.readbacks.cached(key, now, s.cf.readback); ok {
		return sn, nil
	}
	release, ok := s.readbacks.acquire(now, s.cf.readback, key)
	if !ok {
		return presenceSnapshot{}, errReadbackThrottled
	}
	defer release()
	present, err := s.cf.transport.Presence(ctx, room)
	if err != nil {
		return presenceSnapshot{}, err
	}
	sn := presenceSnapshot{At: now, Present: present}
	s.readbacks.store(key, sn)
	return sn, nil
}

// slotCheck is a person's device slots evaluated against a snapshot.
type slotCheck struct {
	slot     int       // the lowest slot the snapshot frees for allocation; 0: none
	allShown bool      // the snapshot shows every slot connected
	until    time.Time // when the earliest undecided slot becomes decidable; zero: none
}

// decidableAt is the earliest instant a readback that leaves the slot out
// shows its devices gone: every unretired credential past its expiry plus
// the token skew plus F (no join it explains can be newer than F before), and
// every marker's join at least F old.
func (g *GateRecord) decidableAt(userID, alias string, slot int, freshness time.Duration) time.Time {
	var at time.Time
	for _, cr := range g.Credentials {
		if cr.UserID == userID && cr.Slot == slot && cr.RetiredAt == nil {
			if t := cr.expiry().Add(p.TokenSkew + freshness); t.After(at) {
				at = t
			}
		}
	}
	for _, cn := range g.Connections {
		if cn.Alias == alias && cn.Slot == slot {
			if t := cn.JoinedAt.Add(freshness); t.After(at) {
				at = t
			}
		}
	}
	return at
}

// checkSlots evaluates slots 1..maxDevices against sn (rulings R2-M1 (a) and
// R2-M2): a free slot, or one the snapshot leaves out whose blockers are all
// decidable at sn.At, may be allocated. ONE readback suffices to allocate;
// it never retires anything.
func (g *GateRecord) checkSlots(userID, alias string, maxDevices int, sn presenceSnapshot, freshness time.Duration) slotCheck {
	out := slotCheck{allShown: true}
	shown := sn.shownSlots(alias)
	for slot := 1; slot <= maxDevices; slot++ {
		if !g.slotBusy(userID, alias, slot) {
			return slotCheck{slot: slot}
		}
		if slices.Contains(shown, slot) {
			continue
		}
		out.allShown = false
		at := g.decidableAt(userID, alias, slot, freshness)
		if !at.After(sn.At) {
			return slotCheck{slot: slot}
		}
		if out.until.IsZero() || at.Before(out.until) {
			out.until = at
		}
	}
	return out
}

// supersede marks the user's unretired credentials of slot superseded on the
// readback taken at: they stop holding the slot, and stay in the safety set.
func (g *GateRecord) supersede(userID string, slot int, at time.Time) {
	for i := range g.Credentials {
		cr := &g.Credentials[i]
		if cr.UserID == userID && cr.Slot == slot && cr.RetiredAt == nil && cr.SupersededAt == nil {
			t := at
			cr.SupersededAt = &t
		}
	}
}

// addSupersession records a supersession, widening the last entry beyond
// MaxSupersessionsPerAlias.
func (d *ConnectionsRecord) addSupersession(sp Supersession) {
	if n := len(d.Supersessions); n >= MaxSupersessionsPerAlias {
		last := &d.Supersessions[n-1]
		last.Slot = 0 // widened: applies to every slot
		if sp.At.Before(last.At) {
			last.At = sp.At
		}
		if sp.Through.After(last.Through) {
			last.Through = sp.Through
		}
		return
	}
	d.Supersessions = append(d.Supersessions, sp)
}

// applies: the supersession covers slot (Slot 0, a widened entry, covers every slot).
func (sp Supersession) applies(slot int) bool { return sp.Slot == 0 || sp.Slot == slot }

// SupersededLive reports a superseded device shown to be still connected
// (anomaly superseded_live): a readback showed it, or a session of the slot
// that joined before the supersession left after it, or is open and its join
// reached us only after it. A session the room knew of at the supersession
// and never heard of again is the lost-leave case, not this. Derived from
// the document alone, so it never depends on the order events arrive in.
func (d ConnectionsRecord) SupersededLive() bool {
	if len(d.Reappeared) > 0 {
		return true
	}
	for _, sp := range d.Supersessions {
		for _, s := range d.Sessions {
			if !sp.applies(s.Slot) || s.JoinAt == nil || s.JoinAt.After(sp.Through) {
				continue
			}
			if (s.LeaveAt != nil && s.LeaveAt.After(sp.At.Add(p.TokenSkew))) || (s.LeaveAt == nil && s.JoinReceivedAt.After(sp.At)) {
				return true
			}
		}
	}
	return false
}

// observe applies a snapshot newer than the document's last readback to the
// alias's known slots: a slot shown ends its omission run; a slot left out
// adds the readback to its run, and once two readbacks of the run are at
// least `confirm` apart the slot is Absent through the earlier one less F
// (ruling R2-M1 (b)). A shown device that joined before a supersession of
// its slot is recorded as Reappeared. It reports whether the document changed.
func (d *ConnectionsRecord) observe(sn presenceSnapshot, alias string, slots []int, confirm, freshness time.Duration) bool {
	if d.Readback != nil && !sn.At.After(d.Readback.At) {
		return false
	}
	shown := sn.shownSlots(alias)
	for _, slot := range slots {
		if slices.Contains(shown, slot) {
			d.Omitted = slices.DeleteFunc(d.Omitted, func(o SlotTime) bool { return o.Slot == slot })
		} else {
			d.omit(slot, sn.At, confirm, freshness)
		}
	}
	for _, pp := range sn.Present {
		a, slot, ok := p.SplitUserID(pp.UserID)
		if !ok || a.String() != alias {
			continue
		}
		for _, sp := range d.Supersessions {
			if sp.applies(slot) && ((!pp.JoinedAt.IsZero() && !pp.JoinedAt.After(sp.Through)) || d.joinedBy(pp.SessionID, sp.Through)) {
				laterSlotTime(&d.Reappeared, slot, sn.At)
			}
		}
	}
	d.Readback = &ReadbackFact{At: sn.At, Shown: shown}
	return true
}

// joinedBy: the document knows session id as joined at or before t.
func (d ConnectionsRecord) joinedBy(sessionID string, t time.Time) bool {
	for _, s := range d.Sessions {
		if s.SessionID == sessionID && s.JoinAt != nil && !s.JoinAt.After(t) {
			return true
		}
	}
	return false
}

// omit adds the readback instant at to the slot's omission run and confirms
// absence through the latest earlier instant at least confirm before it.
func (d *ConnectionsRecord) omit(slot int, at time.Time, confirm, freshness time.Duration) {
	var best time.Time
	var run, rest []SlotTime
	for _, o := range d.Omitted {
		switch {
		case o.Slot != slot:
			rest = append(rest, o)
		case at.Sub(o.At) >= confirm:
			if o.At.After(best) {
				best = o.At
			}
		default:
			run = append(run, o)
		}
	}
	if !best.IsZero() {
		laterSlotTime(&d.Absent, slot, best.Add(-freshness))
	}
	run = append(run, SlotTime{Slot: slot, At: at})
	if len(run) > maxOmissionsPerSlot {
		run = run[len(run)-maxOmissionsPerSlot:]
	}
	d.Omitted = append(rest, run...)
	slices.SortStableFunc(d.Omitted, func(a, b SlotTime) int { return a.Slot - b.Slot })
}

// leftAll: every session the credential explains has a leave, and there is
// at least one (a leave event confirms the device gone; ruling R2-M1 (b)).
// Overflowed sessions of the slot are unknown, so they never confirm.
func (d ConnectionsRecord) leftAll(cr CredentialEntry) bool {
	if slices.ContainsFunc(d.OverflowJoins, func(o SlotTime) bool { return o.Slot == cr.Slot }) {
		return false
	}
	any := false
	for _, s := range d.Sessions {
		if s.Slot == cr.Slot && s.JoinAt != nil && covers(cr, *s.JoinAt) {
			if s.LeaveAt == nil {
				return false
			}
			any = true
		}
	}
	return any
}

// retireConfirmed retires the participant's credentials the snapshot and
// the document confirm gone (ruling R2-M1 (b)): past expiry plus F, not shown
// by the snapshot, no marker on the slot, AND either a leave event for every
// session the credential explains, or the slot Absent (two readbacks at least
// ConfirmInterval apart) through every join the credential can explain. One
// readback alone never retires. It returns how many it retired.
func (g *GateRecord) retireConfirmed(pe ParticipantEntry, d *ConnectionsRecord, sn presenceSnapshot, freshness time.Duration) int {
	n := 0
	for i := range g.Credentials {
		cr := &g.Credentials[i]
		if cr.UserID != pe.UserID || cr.RetiredAt != nil || cr.expiry().Add(freshness).After(sn.At) || sn.shows(pe.Alias, cr.Slot) ||
			g.connectionOpen(pe.Alias, cr.Slot) {
			continue
		}
		by := retiredLeave
		if through, ok := slotTime(d.Absent, cr.Slot); ok && !through.Before(cr.expiry().Add(p.TokenSkew)) {
			by = retiredReadback
		} else if !d.leftAll(*cr) {
			continue
		}
		t := sn.At
		cr.RetiredAt, cr.RetiredBy = &t, by
		n++
	}
	return n
}

// unsettled: the participant has an unretired credential or a marker.
func (g *GateRecord) unsettled(pe ParticipantEntry) bool {
	return slices.ContainsFunc(g.Credentials, func(cr CredentialEntry) bool { return cr.UserID == pe.UserID && cr.RetiredAt == nil }) ||
		slices.ContainsFunc(g.Connections, func(cn ConnectionEntry) bool { return cn.Alias == pe.Alias })
}

// applyReadback records a snapshot in the connections documents of the
// person userID, or (userID "") of every participant with something to
// settle, re-derives their markers and superseded_live flags, and retires
// what it confirms. One transaction: the gate, then the documents, then the
// writes. It returns how many credentials it retired.
func (s *Service) applyReadback(ctx context.Context, loc Location, epoch int, sn presenceSnapshot, userID string) (int, error) {
	n := 0
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		n = 0
		g, gateRec, err := readGate(ctx, tx, loc, epoch)
		if err != nil {
			return err
		}
		var pes []ParticipantEntry
		for _, pe := range g.Participants {
			if pe.UserID == userID || (userID == "" && g.unsettled(pe)) {
				pes = append(pes, pe)
			}
		}
		docs := make([]ConnectionsRecord, len(pes))
		recs := make([]record.Record, len(pes))
		for i, pe := range pes {
			recs[i] = record.NewRecordWithData(ConnectionsKey(loc, epoch, pe.Alias), &docs[i])
		}
		if err := tx.GetMulti(ctx, recs); err != nil {
			return err
		}
		changed := false
		var writes []record.Record
		for i, pe := range pes {
			d := &docs[i]
			if !recs[i].Exists() {
				*d = ConnectionsRecord{Epoch: epoch, Alias: pe.Alias, Sessions: []SessionFact{}}
			}
			if d.observe(sn, pe.Alias, knownSlots(g, d, pe.UserID, pe.Alias), s.cf.confirm, s.cf.freshness) {
				writes = append(writes, recs[i])
			}
			changed = g.setMarkers(pe.Alias, d.Markers()) || changed
			changed = g.setLiveSuperseded(pe.Alias, d.SupersededLive()) || changed
			if k := g.retireConfirmed(pe, d, sn, s.cf.freshness); k > 0 {
				n, changed = n+k, true
			}
		}
		if changed {
			w := &gateWrite{gate: g, rec: gateRec}
			writes = append(writes, w.records(loc, s.now())...)
		}
		return tx.SetMulti(ctx, writes)
	})
	return n, err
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

// setLiveSuperseded adds or removes alias in the gate's sorted
// LiveSuperseded set; it reports whether the gate changed.
func (g *GateRecord) setLiveSuperseded(alias string, live bool) bool {
	i, found := slices.BinarySearch(g.LiveSuperseded, alias)
	switch {
	case live && !found:
		g.LiveSuperseded = slices.Insert(g.LiveSuperseded, i, alias)
	case !live && found:
		g.LiveSuperseded = slices.Delete(g.LiveSuperseded, i, i+1)
	default:
		return false
	}
	return true
}

// retryAfter is how long a checking_devices refusal asks to wait: until the
// next readback is allowed and the earliest undecided slot becomes
// decidable, in whole seconds, at least one.
func retryAfter(sc slotCheck, sn presenceSnapshot, interval time.Duration, now time.Time) time.Duration {
	at := sn.At.Add(interval)
	if sc.until.After(at) {
		at = sc.until
	}
	return ceilSecond(at.Sub(now))
}

// ceilSecond rounds d up to whole seconds, at least one.
func ceilSecond(d time.Duration) time.Duration {
	if d < time.Second {
		return time.Second
	}
	return (d + time.Second - 1).Truncate(time.Second)
}
