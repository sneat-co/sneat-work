package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/strongo/logus"

	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// errReadbackThrottled: a readback of the room is in flight or was taken (and
// failed) less than ReadbackInterval ago.
var errReadbackThrottled = errors.New("room4meetingus: presence readback throttled")

// Bounds of the readback facts of one connections document.
const (
	// MaxSupersessionsPerAlias caps ConnectionsRecord.Supersessions (those
	// with an unretired superseded credential); beyond it the last entry
	// widens (earliest instant, latest Through), which can only flag more
	// superseded_live, never fewer. A last resort: retired ones are dropped first.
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
	// Truncated: the provider listed more than one page (p.KindTruncated);
	// Present is partial and the room reads as "everyone shown": no slot
	// is freed or confirmed by it, it is never empty, nothing is retired
	// on it, and another participant remains (review 2 minor 3).
	Truncated bool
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

// othersRemain reports whether another participant remains in the room for
// an extension reconnect of alias (REQ:informal-extension). Presence lists
// a departed session for up to PresenceDepartureLag, so a listed session of
// another person whose leave event has arrived (its SessionFact has a
// LeaveAt) is not counted (review 2 minor 1). Without connection facts
// (no webhooks) the listing is trusted: a reconnect can then be admitted up
// to the lag after the last other person left (README ruling). An open
// connection marker of a listed session counts at once, without a read.
func (s *Service) othersRemain(ctx context.Context, loc Location, epoch int, g *GateRecord, sn presenceSnapshot, alias string) (bool, error) {
	if sn.Truncated {
		return true, nil
	}
	exclude := g.revokedAliases()
	var listed []p.PresentParticipant
	for _, pp := range sn.Present {
		a, _, ok := p.SplitUserID(pp.UserID)
		if !ok || a.String() == alias || slices.Contains(exclude, a.String()) {
			continue
		}
		if slices.ContainsFunc(g.Connections, func(cn ConnectionEntry) bool { return cn.SessionID == pp.SessionID && cn.LeftAt == nil }) {
			return true, nil
		}
		listed = append(listed, pp)
	}
	for _, pp := range listed {
		left := false
		err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			a, _, _ := p.SplitUserID(pp.UserID)
			doc, _, err := readConnections(ctx, tx, loc, epoch, a.String())
			if err != nil {
				return err
			}
			left = slices.ContainsFunc(doc.Sessions, func(f SessionFact) bool { return f.SessionID == pp.SessionID && f.LeaveAt != nil })
			return nil
		})
		if err != nil {
			return false, err
		}
		if !left {
			return true, nil
		}
	}
	return false, nil
}

// revokedAliases lists the aliases of everyone revoked from the epoch: they
// are never "another participant" (review minor 10).
func (g *GateRecord) revokedAliases() []string {
	out := make([]string, 0, len(g.Ejections))
	for _, ej := range g.Ejections {
		out = append(out, ej.Alias)
	}
	return out
}

// sessionOf is the provider session the snapshot shows on the alias's slot
// ("" for none; presence is de-duplicated by user id, so one at most).
func (sn presenceSnapshot) sessionOf(alias string, slot int) string {
	for _, pp := range sn.Present {
		if a, sl, ok := p.SplitUserID(pp.UserID); ok && a.String() == alias && sl == slot {
			return pp.SessionID
		}
	}
	return ""
}

// observeShown records what sn shows of the alias's slots in g.Shown (the
// session per slot, and whether d records a leave for it). An older
// snapshot changes nothing. It reports whether the gate changed.
func (g *GateRecord) observeShown(alias string, sn presenceSnapshot, d *ConnectionsRecord) bool {
	var kept, cur []ShownSlot
	for _, sh := range g.Shown {
		if sh.Alias != alias {
			kept = append(kept, sh)
			continue
		}
		if sn.At.Before(sh.At) {
			return false
		}
		cur = append(cur, sh)
	}
	var next []ShownSlot
	for _, slot := range sn.shownSlots(alias) {
		sid := sn.sessionOf(alias, slot)
		next = append(next, ShownSlot{Alias: alias, Slot: slot, SessionID: sid, At: sn.At, Left: d.leftSession(sid)})
	}
	if slices.Equal(cur, next) {
		return false
	}
	g.Shown = append(kept, next...)
	return true
}

// noteLeaves marks the alias's shown sessions d records a leave for; it
// reports whether the gate changed.
func (g *GateRecord) noteLeaves(alias string, d *ConnectionsRecord) bool {
	changed := false
	for i := range g.Shown {
		if sh := &g.Shown[i]; sh.Alias == alias && !sh.Left && d.leftSession(sh.SessionID) {
			sh.Left, changed = true, true
		}
	}
	return changed
}

// leftSession reports a recorded leave of the provider session.
func (d *ConnectionsRecord) leftSession(sid string) bool {
	return slices.ContainsFunc(d.Sessions, func(f SessionFact) bool { return f.SessionID == sid && f.LeaveAt != nil })
}

// slotProof is what a snapshot proves about one shown slot.
type slotProof int

const (
	proofListed slotProof = iota // listed: connected at some time within the lag before the readback
	proofOpen                    // an open connection marker (a join event, no leave event): connected
	proofNone                    // never proof: a recorded leave, or a truncated listing naming no session
)

// proofOf classifies the snapshot's showing of the alias's slot.
func (g *GateRecord) proofOf(alias string, slot int, sn presenceSnapshot) slotProof {
	sid := sn.sessionOf(alias, slot)
	if sid == "" || slices.ContainsFunc(g.Shown, func(sh ShownSlot) bool { return sh.Alias == alias && sh.SessionID == sid && sh.Left }) {
		return proofNone
	}
	if slices.ContainsFunc(g.Connections, func(cn ConnectionEntry) bool {
		return cn.Alias == alias && cn.Slot == slot && cn.LeftAt == nil && !cn.Unresolved && cn.SessionID == sid
	}) {
		return proofOpen
	}
	return proofListed
}

// challenge returns the person's open device challenge at now, or nil.
func (g *GateRecord) challenge(userID string, now time.Time) *DeviceChallenge {
	for i := range g.Challenges {
		if ch := &g.Challenges[i]; ch.UserID == userID && now.Before(ch.At.Add(ChallengeTTL)) {
			return ch
		}
	}
	return nil
}

// challengeAt opens the person's device challenge at now (replacing an
// expired one) and returns it.
func (g *GateRecord) challengeAt(userID string, now time.Time) DeviceChallenge {
	g.clearChallenge(userID)
	ch := DeviceChallenge{UserID: userID, At: now}
	g.Challenges = append(g.Challenges, ch)
	return ch
}

// clearChallenge drops the person's device challenge; it reports whether there was one.
func (g *GateRecord) clearChallenge(userID string) bool {
	n := len(g.Challenges)
	g.Challenges = slices.DeleteFunc(g.Challenges, func(ch DeviceChallenge) bool { return ch.UserID == userID })
	return len(g.Challenges) != n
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
	truncated := errors.Is(err, p.ErrTruncated)
	if err != nil && !truncated {
		return presenceSnapshot{}, err
	}
	if truncated {
		logus.Warningf(ctx, "meetingus room: presence listed more than one page; reading the room as everyone shown: epoch=%d listed=%d", epoch, len(present))
	}
	sn := presenceSnapshot{At: now, Present: present, Truncated: truncated}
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
		if slices.Contains(shown, slot) || sn.Truncated {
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

// supersede marks the user's unretired credentials of slot (0: every slot)
// superseded at at: they stop holding the slot, and stay in the safety set.
func (g *GateRecord) supersede(userID string, slot int, at time.Time) {
	for i := range g.Credentials {
		cr := &g.Credentials[i]
		if cr.UserID == userID && (slot == 0 || cr.Slot == slot) && cr.RetiredAt == nil && cr.SupersededAt == nil {
			t := at
			cr.SupersededAt = &t
		}
	}
}

// addSupersession records a supersession; only beyond
// MaxSupersessionsPerAlias entries (after prune dropped the retired ones)
// does the last entry widen.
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

// holds: cr is a credential this supersession superseded (a widened entry
// holds every credential superseded at or after its earliest instant).
func (sp Supersession) holds(cr CredentialEntry) bool {
	return cr.SupersededAt != nil && sp.applies(cr.Slot) && (cr.SupersededAt.Equal(sp.At) || (sp.Slot == 0 && cr.SupersededAt.After(sp.At)))
}

// prune drops the supersessions none of whose credentials (of userID) is
// still unretired on the gate: retirement is a confirmation that those
// devices are gone (ruling R3-m2). Nothing is dropped while a
// superseded_live is unresolved: only Cleared resolves it. It reports
// whether the document changed.
func (d *ConnectionsRecord) prune(g *GateRecord, userID string) bool {
	if _, live := d.contradictions(); slices.Contains(live, AnomalySupersededLive) {
		return false
	}
	n := len(d.Supersessions)
	d.Supersessions = slices.DeleteFunc(d.Supersessions, func(sp Supersession) bool {
		return !slices.ContainsFunc(g.Credentials, func(cr CredentialEntry) bool {
			return cr.UserID == userID && cr.RetiredAt == nil && sp.holds(cr)
		})
	})
	return len(d.Supersessions) != n
}

// keepHistory runs change and stores as anomalies the contradiction codes
// that change made underivable (a dropped supersession, a newer confirmed
// absence), so the facts never forget one. It reports whether it stored any.
//
// It also keeps every contradiction that was live (unresolved) before the
// change and that the change made underivable, as a Contradicted entry, so it
// stays live until Cleared passes its instant (carry-over m2: a live
// contradiction clears ONLY through the explicit Cleared path, never because
// a newer confirmed absence or a dropped supersession hides its source).
func (d *ConnectionsRecord) keepHistory(change func()) bool {
	before := d.derive()
	change()
	after := d.derive()
	stored := false
	for _, b := range before {
		if !slices.ContainsFunc(after, func(a SlotCode) bool { return a.Code == b.Code }) {
			stored = d.addAnomaly(b.Code) || stored
		}
		covered := slices.ContainsFunc(after, func(a SlotCode) bool { return a.Code == b.Code && a.Slot == b.Slot && !a.At.Before(b.At) })
		if !covered && !d.clearedAfter(b.At) {
			stored = d.keepContradicted(b) || stored
		}
	}
	return stored
}

// keepContradicted stores c (the latest instant per code and slot, sorted);
// it reports whether the document changed.
func (d *ConnectionsRecord) keepContradicted(c SlotCode) bool {
	for i, x := range d.Contradicted {
		if x.Code == c.Code && x.Slot == c.Slot {
			if !c.At.After(x.At) {
				return false
			}
			d.Contradicted[i].At = c.At
			return true
		}
	}
	d.Contradicted = append(d.Contradicted, c)
	slices.SortFunc(d.Contradicted, func(a, b SlotCode) int {
		if a.Slot != b.Slot {
			return a.Slot - b.Slot
		}
		return strings.Compare(a.Code, b.Code)
	})
	return true
}

// contradictedAt is the latest instant of any contradiction of slot (derived
// or kept), zero when none: an omission readback at or before it is never
// paired with a later one (carry-over m2).
func (d ConnectionsRecord) contradictedAt(slot int) time.Time {
	var at time.Time
	for _, c := range append(d.derive(), d.Contradicted...) {
		if c.Slot == slot && c.At.After(at) {
			at = c.At
		}
	}
	return at
}

// clearedAfter: two clean readbacks at least ConfirmInterval apart came
// after t, so whatever showed a device live at t is resolved.
func (d ConnectionsRecord) clearedAfter(t time.Time) bool {
	return d.Cleared != nil && d.Cleared.After(t)
}

// contradictions derives, from the document alone (so in any order events
// arrive in), the sorted codes of devices the room took for gone that were
// shown connected: ever (each makes the facts incomplete) and live, those
// not yet resolved (each makes the room unsafe to record; ruling R3-m2).
//   - superseded_live (R2-M1): a session of a superseded slot that joined
//     at or before the supersession's Through and left after it, or is open
//     and was heard of only after it, or a readback showed it (Reappeared).
//   - retired_live (R3-m1): the same against a confirmed absence: a session
//     that joined at or before Absent and left after Confirmed, or is open
//     and was heard of only after it, or a readback showed it (RetiredShown).
//
// A session the room knew of when it decided and never heard of again is
// the lost-leave case, not a contradiction. Each contradiction is resolved
// once two clean readbacks at least ConfirmInterval apart follow it (its
// leave, its join's receipt, or the readback that showed it): Cleared.
//
// Kept contradictions (Contradicted, carry-over m2) count as well: ever, and
// live until Cleared passes their instant.
func (d ConnectionsRecord) contradictions() (ever, live []string) {
	for _, c := range append(d.derive(), d.Contradicted...) {
		if !slices.Contains(ever, c.Code) {
			ever = append(ever, c.Code)
		}
		if !d.clearedAfter(c.At) && !slices.Contains(live, c.Code) {
			live = append(live, c.Code)
		}
	}
	slices.Sort(ever)
	slices.Sort(live)
	return ever, live
}

// derive lists the contradictions derivable from the document's sources
// (supersessions, confirmed absences, sessions and readbacks), each with its
// slot (0 for a widened supersession) and instant.
func (d ConnectionsRecord) derive() []SlotCode {
	var out []SlotCode
	flag := func(code string, slot int, at time.Time) { out = append(out, SlotCode{Slot: slot, Code: code, At: at}) }
	for _, sp := range d.Supersessions {
		for _, s := range d.Sessions {
			if !sp.applies(s.Slot) || s.JoinAt == nil || s.JoinAt.After(sp.Through) {
				continue
			}
			if s.LeaveAt != nil && s.LeaveAt.After(sp.At.Add(p.TokenSkew)) {
				flag(AnomalySupersededLive, s.Slot, *s.LeaveAt)
			} else if s.LeaveAt == nil && s.JoinReceivedAt != nil && s.JoinReceivedAt.After(sp.At) {
				flag(AnomalySupersededLive, s.Slot, *s.JoinReceivedAt)
			}
		}
	}
	for _, r := range d.Reappeared {
		flag(AnomalySupersededLive, r.Slot, r.At)
	}
	for _, ab := range d.Absent {
		c, _ := slotTime(d.Confirmed, ab.Slot)
		for _, s := range d.Sessions {
			if s.Slot != ab.Slot || s.JoinAt == nil || s.JoinAt.After(ab.At) {
				continue
			}
			if s.LeaveAt != nil && s.LeaveAt.After(c.Add(p.TokenSkew)) {
				flag(AnomalyRetiredLive, s.Slot, *s.LeaveAt)
			} else if s.LeaveAt == nil && s.JoinReceivedAt != nil && s.JoinReceivedAt.After(c) {
				flag(AnomalyRetiredLive, s.Slot, *s.JoinReceivedAt)
			}
		}
	}
	for _, r := range d.RetiredShown {
		flag(AnomalyRetiredLive, r.Slot, r.At)
	}
	return out
}

// UnresolvedLive reports an unresolved superseded_live or retired_live: a
// device the room took for gone may still be connected (the gate's
// LiveSuperseded, and so RecordingUnsafe).
func (d ConnectionsRecord) UnresolvedLive() bool {
	_, live := d.contradictions()
	return len(live) > 0
}

// observe applies a snapshot newer than the document's last readback to the
// alias's known slots: a slot shown ends its omission run; a slot left out
// adds the readback to its run, and once two readbacks of the run are at
// least `confirm` apart the slot is Absent through the earlier one less F
// (ruling R2-M1 (b)). A shown device that joined before a supersession of
// its slot is recorded as Reappeared; one that joined at or before the
// slot's confirmed absence as RetiredShown (R3-m1). A readback that shows
// neither is clean: two clean ones at least `confirm` apart set Cleared
// (R3-m2). It reports whether the document changed.
func (d *ConnectionsRecord) observe(sn presenceSnapshot, alias string, slots []int, confirm, freshness time.Duration) bool {
	if d.Readback != nil && !sn.At.After(d.Readback.At) {
		return false
	}
	shown := sn.shownSlots(alias)
	clean := true
	for _, pp := range sn.Present {
		a, slot, ok := p.SplitUserID(pp.UserID)
		if !ok || a.String() != alias {
			continue
		}
		joinedBy := func(t time.Time) bool {
			return (!pp.JoinedAt.IsZero() && !pp.JoinedAt.After(t)) || d.joinedBy(pp.SessionID, t)
		}
		for _, sp := range d.Supersessions {
			if sp.applies(slot) && joinedBy(sp.Through) {
				laterSlotTime(&d.Reappeared, slot, sn.At)
				clean = false
			}
		}
		if through, ok := slotTime(d.Absent, slot); ok && joinedBy(through) {
			laterSlotTime(&d.RetiredShown, slot, sn.At)
			clean = false
		}
	}
	d.clear(sn.At, clean, confirm)
	for _, slot := range slots {
		if slices.Contains(shown, slot) {
			d.Omitted = slices.DeleteFunc(d.Omitted, func(o SlotTime) bool { return o.Slot == slot })
		} else {
			d.omit(slot, sn.At, confirm, freshness)
		}
	}
	d.Readback = &ReadbackFact{At: sn.At, Shown: shown}
	return true
}

// clear adds a readback to the clean run (a readback that is not clean ends
// it) and sets Cleared to the latest run instant at least confirm before at.
func (d *ConnectionsRecord) clear(at time.Time, clean bool, confirm time.Duration) {
	if !clean {
		d.CleanRun = nil
		return
	}
	for _, r := range d.CleanRun {
		if at.Sub(r) >= confirm && (d.Cleared == nil || r.After(*d.Cleared)) {
			t := r
			d.Cleared = &t
		}
	}
	d.CleanRun = append(d.CleanRun, at)
	if len(d.CleanRun) > maxOmissionsPerSlot {
		d.CleanRun = d.CleanRun[len(d.CleanRun)-maxOmissionsPerSlot:]
	}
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
//
// Omissions at or before the slot's latest contradiction are dropped first
// (carry-over m2): a readback taken before a device of the slot was shown to
// be live is never paired with a later one to confirm a newer absence.
func (d *ConnectionsRecord) omit(slot int, at time.Time, confirm, freshness time.Duration) {
	var best time.Time
	var run, rest []SlotTime
	ct := d.contradictedAt(slot)
	for _, o := range d.Omitted {
		switch {
		case o.Slot != slot:
			rest = append(rest, o)
		case !o.At.After(ct):
			// before the contradiction: dropped
		case at.Sub(o.At) >= confirm:
			if o.At.After(best) {
				best = o.At
			}
		default:
			run = append(run, o)
		}
	}
	if !best.IsZero() && laterSlotTime(&d.Absent, slot, best.Add(-freshness)) {
		laterSlotTime(&d.Confirmed, slot, best)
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

// unsettled: the participant has an unretired credential, a marker, or an
// unresolved contradiction (only a later readback can resolve it).
func (g *GateRecord) unsettled(pe ParticipantEntry) bool {
	_, live := slices.BinarySearch(g.LiveSuperseded, pe.Alias)
	return live || slices.ContainsFunc(g.Credentials, func(cr CredentialEntry) bool { return cr.UserID == pe.UserID && cr.RetiredAt == nil }) ||
		slices.ContainsFunc(g.Connections, func(cn ConnectionEntry) bool { return cn.Alias == pe.Alias })
}

// applyReadback records a snapshot in the connections documents of the
// person userID, or (userID "") of every participant with something to
// settle, re-derives their markers and superseded_live flags, and retires
// what it confirms. One transaction: the gate, then the documents, then the
// writes. It returns how many credentials it retired.
func (s *Service) applyReadback(ctx context.Context, loc Location, epoch int, sn presenceSnapshot, userID string) (int, error) {
	if sn.Truncated {
		return 0, nil // a partial listing proves no absence and no session: nothing to record
	}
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
			docChanged := false
			changed = g.observeShown(pe.Alias, sn, d) || changed
			stored := d.keepHistory(func() {
				docChanged = d.observe(sn, pe.Alias, knownSlots(g, d, pe.UserID, pe.Alias), s.cf.confirm, s.cf.freshness)
				changed = g.setMarkers(pe.Alias, d.Markers()) || changed
				if k := g.retireConfirmed(pe, d, sn, s.cf.freshness); k > 0 {
					n, changed = n+k, true
				}
				docChanged = d.prune(g, pe.UserID) || docChanged
			})
			if docChanged || stored {
				writes = append(writes, recs[i])
			}
			changed = g.setLiveSuperseded(pe.Alias, d.UnresolvedLive()) || changed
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
	for _, list := range [][]SlotTime{doc.OverflowJoins, doc.Absent, doc.Reappeared, doc.RetiredShown} {
		for _, st := range list {
			add(st.Slot)
		}
	}
	for _, sp := range doc.Supersessions {
		if sp.Slot != 0 {
			add(sp.Slot)
		}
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
