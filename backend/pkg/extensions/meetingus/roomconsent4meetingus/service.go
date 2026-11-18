// Package roomconsent4meetingus is the room's recording-consent service
// (plan F24): the per-viewer consent view, recording requests, answers, the
// recording interlock's read side (MayRecordNow, for F25) and the
// membership-end withdrawal. The decisions are consent4meetingus's; the
// streams are stored by consentstore4meetingus; the product supplies the
// disclosure and the recording rights (contract4meetingus).
package roomconsent4meetingus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// Service is the consent service of a room service.
type Service struct {
	room *room4meetingus.Service
	dlog *logLimiter // the invalid-disclosure log, per room (PR 81 m3)
}

// New returns the consent service of room.
func New(room *room4meetingus.Service) (*Service, error) {
	if room == nil {
		return nil, room4meetingus.ErrInvalidConfig
	}
	return &Service{room: room, dlog: newLogLimiter()}, nil
}

var (
	errNotMember = errors.New("roomconsent4meetingus: not a member")
	// ErrInvalidSeries: the schedule's series id is not one the consent
	// store can key (consentstore4meetingus.ValidKey): consent is
	// unavailable for the series and nothing is recorded (PR 81 M3).
	ErrInvalidSeries = errors.New("roomconsent4meetingus: series id the consent store cannot key")
	// ErrEpochNotCurrent: MayRecordNow was asked about an epoch that is not
	// the room's current one (PR 81 m2).
	ErrEpochNotCurrent = errors.New("roomconsent4meetingus: not the room's current epoch")
)

func (s *Service) binding(loc room4meetingus.Location) (room4meetingus.ProductBinding, bool) {
	b, ok := s.room.Product(loc.Product)
	return b, ok && b.Disclosure != nil
}

func ro(ctx context.Context, f func(ctx context.Context, tx dal.ReadTransaction) error) error {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	return db.RunReadonlyTransaction(ctx, f)
}

func unavailable(err error) error {
	if errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", room4meetingus.ErrServiceUnavailable, err)
}

// current is the product's current disclosure, validated and hashed per
// locale, for a series prompt and for a call prompt of the room's
// occurrence (whose hash also covers the call's id and start, B1).
type current struct {
	wordingID string
	version   int
	kind      c.SessionKind
	facts     string            // canonical facts JSON
	locales   []string          // normalised, in the product's order (the first is the default)
	byLocale  map[string]string // locale -> series prompt hash
	digests   map[string]string // locale -> the product's text digest (none: no TextDigests)
	// call: locale -> call prompt hash (the room's occurrence); nil when the
	// schedule gives no OccurrenceRevision: a call prompt cannot name its
	// call, so call-scoped asks and yeses are unavailable while series
	// consent keeps working (follow-up A5)
	call map[string]string
}

// callable: call prompts exist (the schedule names the call's revision).
func (cur *current) callable() bool { return cur.call != nil }

// disclosure is the domain disclosure of a locale (call: of a call prompt).
func (cur *current) disclosure(locale string, call bool) consent.Disclosure {
	h := cur.byLocale[locale]
	if call {
		h = cur.call[locale]
	}
	return consent.Disclosure{Version: cur.version, Hash: h, Kind: consent.Kind(cur.kind)}
}

// all is every current domain disclosure: each locale's series and call
// prompt (a "yes" counts under the one it was given to).
func (cur *current) all() []consent.Disclosure {
	out := make([]consent.Disclosure, 0, 2*len(cur.locales))
	for _, l := range cur.locales {
		out = append(out, cur.disclosure(l, false))
		if cur.callable() {
			out = append(out, cur.disclosure(l, true))
		}
	}
	return out
}

// validate checks and hashes a product disclosure against the schedule's
// kind, for the room's occurrence.
func validate(d c.ConsentDisclosure, kind c.SessionKind, occ Occurrence) (*current, error) {
	if d.Kind != kind {
		return nil, fmt.Errorf("%w: kind %q, the schedule's %q", ErrInvalidDisclosure, d.Kind, kind)
	}
	if len(d.Locales) == 0 || len(d.Locales) > MaxLocales {
		return nil, fmt.Errorf("%w: %d locales", ErrInvalidDisclosure, len(d.Locales))
	}
	digests := map[string]string{}
	for raw, dg := range d.TextDigests {
		l, _ := NormalizeLocale(raw)
		digests[l] = dg
	}
	cur := &current{wordingID: d.WordingID, version: d.Version, kind: d.Kind, byLocale: map[string]string{}, digests: map[string]string{}}
	if occ.Revision != "" {
		cur.call = map[string]string{}
	}
	for _, raw := range d.Locales {
		l, ok := NormalizeLocale(raw)
		if !ok {
			return nil, fmt.Errorf("%w: locale %q", ErrInvalidDisclosure, raw)
		}
		if _, dup := cur.byLocale[l]; dup {
			continue
		}
		in := CanonicalInput{WordingID: d.WordingID, Locale: l, Version: d.Version, Kind: d.Kind, Facts: d.Facts, TextDigest: digests[l]}
		if len(d.TextDigests) > 0 && in.TextDigest == "" {
			return nil, fmt.Errorf("%w: no text digest for %q", ErrInvalidDisclosure, l)
		}
		canon, facts, err := CanonicalOf(in)
		if err != nil {
			return nil, err
		}
		cur.facts = facts
		cur.byLocale[l] = Hash(canon)
		if in.TextDigest != "" {
			cur.digests[l] = in.TextDigest
		}
		if cur.callable() {
			in.Occurrence = &occ
			callCanon, _, err := CanonicalOf(in)
			if err != nil {
				return nil, err
			}
			cur.call[l] = Hash(callCanon)
		}
		cur.locales = append(cur.locales, l)
	}
	if len(digests) > len(cur.locales) {
		return nil, fmt.Errorf("%w: text digests for locales it lacks", ErrInvalidDisclosure)
	}
	return cur, nil
}

// state is what one read of a room's consent sees for one viewer.
type state struct {
	member room4meetingus.Member
	sched  c.Schedule
	series string
	occ    consent.Occurrence
	cur    *current // nil: no valid current disclosure (disc)
	disc   error
	badKey bool // the series cannot be keyed: nothing is read or stored
	gate   *room4meetingus.GateRecord
	reqs   RequestsRecord
	reqRec record.Record
	hold   HoldRecord // the viewer's reductions the room holds in the space
	key    consent.StreamKey
	rw     *consentstore4meetingus.ReadWriter
	own    consentstore4meetingus.Summary // the viewer's stream, decisive for occ
	rights c.RecordingRights
}

// occurrence is the room's call as the wire names it.
func (st *state) occurrence() Occurrence {
	return Occurrence{ID: string(st.occ.ID), Revision: st.sched.OccurrenceRevision, Start: st.occ.Start}
}

// seriesOf is the schedule's series, or the meeting itself without one.
func seriesOf(sched c.Schedule, meetingID string) string {
	if sched.SeriesID != "" {
		return sched.SeriesID
	}
	return meetingID
}

func streamKey(loc room4meetingus.Location, series, userID string) consent.StreamKey {
	return consent.StreamKey{Space: string(loc.SpaceID), Product: string(loc.Product), Series: series, User: consent.UserID(userID)}
}

// readSchedule reads the schedule and the current disclosure through tx.
// A disclosure source failure or an invalid disclosure is kept in disc (it
// fails closed for consent but never blocks a refusal or a withdrawal).
func (s *Service) readSchedule(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	st *state) error {
	subj := c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}
	sched, err := b.Schedule.Schedule(ctx, room4meetingus.ReadOnly(tx), subj)
	if err != nil {
		return fmt.Errorf("schedule: %w", err)
	}
	if sched.MeetingID != loc.MeetingID || sched.StartsAt.IsZero() {
		return fmt.Errorf("schedule of %q names %q", loc.MeetingID, sched.MeetingID)
	}
	st.sched, st.series = sched, seriesOf(sched, loc.MeetingID)
	st.occ = consent.Occurrence{ID: consent.OccurrenceID(loc.MeetingID), Start: consent.Normalize(sched.StartsAt)}
	if st.badKey = !consentstore4meetingus.ValidKey(streamKey(loc, st.series, "u")); st.badKey {
		st.disc = ErrInvalidSeries
		s.logDisclosure(ctx, loc, st.disc)
		return nil
	}
	d, err := b.Disclosure.CurrentDisclosure(ctx, room4meetingus.ReadOnly(tx), c.DisclosureSubject{Subject: subj, SeriesID: st.series})
	if err == nil {
		st.cur, err = validate(d, sched.Kind, st.occurrence())
	}
	if err != nil {
		st.disc = err
		s.logDisclosure(ctx, loc, err)
	}
	return nil
}

// logDisclosure logs a room's disclosure failure at most once per
// LogInterval (it repeats on every view and answer).
func (s *Service) logDisclosure(ctx context.Context, loc room4meetingus.Location, err error) {
	if ok, skipped := s.dlog.allow(loc, s.room.Now()); ok {
		logus.Errorf(ctx, "roomconsent4meetingus: no valid disclosure for %s/%s/%s (%d held back): %v", loc.Product, loc.SpaceID, loc.MeetingID,
			skipped, err)
	}
}

// readRoom reads the room's gate (if any), the series' requests and the
// viewer's held reductions.
func readRoom(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, userID string, st *state) error {
	room := &room4meetingus.RoomRecord{}
	roomRec := record.NewRecordWithData(room4meetingus.RoomKey(loc), room)
	st.reqRec = record.NewRecordWithData(RequestsKey(loc, st.series), &st.reqs)
	holdRec := record.NewRecordWithData(HoldKey(loc, userID), &st.hold)
	if err := tx.GetMulti(ctx, []record.Record{roomRec, st.reqRec, holdRec}); err != nil {
		return err
	}
	if st.reqRec.Exists() && (st.reqs.Product != string(loc.Product) || st.reqs.Series != st.series) {
		return fmt.Errorf("requests record of %s names %s/%s", st.series, st.reqs.Product, st.reqs.Series)
	}
	if !holdRec.Exists() {
		st.hold = HoldRecord{}
	} else if !st.hold.of(loc, userID) {
		return fmt.Errorf("hold record of %s names %s/%s", userID, st.hold.Product, st.hold.UserID)
	}
	if !roomRec.Exists() || room.CurrentEpoch < 1 {
		return nil
	}
	gate := &room4meetingus.GateRecord{}
	gateRec := record.NewRecordWithData(room4meetingus.EpochKey(loc, room.CurrentEpoch), gate)
	if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
		return err
	}
	if !gateRec.Exists() {
		return fmt.Errorf("epoch %d has no gate", room.CurrentEpoch)
	}
	st.gate = gate
	return nil
}

// read reads everything a viewer's consent depends on through rw's
// transaction tx, reads only: membership (errNotMember), schedule,
// disclosure, gate, requests, holds, the viewer's stream summary and the
// viewer's recording rights.
func (s *Service) read(ctx context.Context, tx dal.ReadTransaction, rw *consentstore4meetingus.ReadWriter, b room4meetingus.ProductBinding,
	loc room4meetingus.Location, userID string, now time.Time) (*state, error) {
	st := &state{rw: rw}
	if err := s.readInto(ctx, tx, b, loc, userID, now, st); err != nil {
		return nil, err
	}
	return st, nil
}

// readInto is read into st (what it read before a failure stays in st).
func (s *Service) readInto(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	userID string, now time.Time, st *state) error {
	m, ok, err := s.room.AuthorizeMember(ctx, tx, b, userID, loc, now)
	if err != nil {
		return err
	}
	if !ok {
		return errNotMember
	}
	st.member = m
	if err := s.readSchedule(ctx, tx, b, loc, st); err != nil {
		return err
	}
	if err := readRoom(ctx, tx, loc, userID, st); err != nil {
		return err
	}
	st.key = streamKey(loc, st.series, userID)
	if !st.badKey {
		sums, err := st.rw.Decisive(ctx, st.key, []consent.UserID{st.key.User}, st.occ.ID)
		if err != nil {
			return err
		}
		st.own = sums[st.key.User]
	}
	st.rights = s.rights(ctx, tx, b, loc, st, userID)
	return nil
}

// rights asks the product's recording policy (none, or a failure: nobody
// may request or control, fail closed).
func (s *Service) rights(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	st *state, userID string) c.RecordingRights {
	if b.Recording == nil {
		return c.RecordingRights{}
	}
	q := c.RecordingQuery{Subject: c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}, SeriesID: st.series,
		SessionKind: st.sched.Kind, UserID: userID, ContactID: st.member.ContactID, Kind: st.member.Kind, Connected: connected(st.gate, userID)}
	r, err := b.Recording.RecordingRights(ctx, room4meetingus.ReadOnly(tx), q)
	if err != nil {
		logus.Errorf(ctx, "roomconsent4meetingus: recording policy unavailable: %v", err)
		return c.RecordingRights{}
	}
	return r
}

// connected: userID has a connection the gate knows of that has not left.
func connected(gate *room4meetingus.GateRecord, userID string) bool {
	if gate == nil {
		return false
	}
	for _, p := range gate.Participants {
		if p.UserID != userID {
			continue
		}
		for _, cn := range gate.Connections {
			if cn.Alias == p.Alias && cn.LeftAt == nil {
				return true
			}
		}
	}
	return false
}

// population is the recording safety set of a gate: everyone who holds an
// unretired credential (superseded ones included), an open admission or a
// connection the gate knows of. unsafe: a connection of an alias the gate
// cannot map to a person, or RecordingUnsafe.
func population(gate *room4meetingus.GateRecord) (users []consent.UserID, unsafe bool) {
	if gate == nil {
		return nil, false
	}
	alias := map[string]string{}
	for _, p := range gate.Participants {
		alias[p.Alias] = p.UserID
	}
	for _, cr := range gate.Credentials {
		if cr.RetiredAt == nil {
			users = append(users, consent.UserID(cr.UserID))
		}
	}
	for _, a := range gate.OpenAdmissions {
		users = append(users, consent.UserID(a.UserID))
	}
	for _, cn := range gate.Connections {
		if cn.LeftAt != nil {
			continue
		}
		if u, ok := alias[cn.Alias]; ok {
			users = append(users, consent.UserID(u))
		} else {
			unsafe = true // nobody to ask: blocks on its own
		}
	}
	slices.Sort(users)
	return slices.Compact(users), unsafe || gate.RecordingUnsafe()
}

// mayRecord evaluates the safety set of gate through rw: ok only when
// everyone in it consents to occ under a current disclosure, none of them
// has a held reduction that blocks this meeting (holds: the safety set's,
// read by the caller) or a closed stream, and the gate is safe. It reads
// two summary documents per person, whatever their streams' lengths. The
// count is SERVER ONLY.
func mayRecord(ctx context.Context, rw *consentstore4meetingus.ReadWriter, loc room4meetingus.Location, series string, users []consent.UserID,
	holds map[consent.UserID]HoldRecord, occ consent.Occurrence, cur *current, now time.Time) (ok bool, blocking int, err error) {
	sums, err := rw.Decisive(ctx, streamKey(loc, series, ""), users, occ.ID)
	if err != nil {
		return false, 0, err
	}
	for _, u := range users {
		sum, h := sums[u], holds[u]
		if sum.Closed() || h.blocks(series, string(occ.ID)) || !consent.EffectiveAny(sum.Events(), u, occ, cur.all(), now).Consented {
			blocking++
		}
	}
	return len(users) > 0 && blocking == 0, blocking, nil
}

// gateHolds is the safety set of gate and their holds (read through tx).
func gateHolds(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, gate *room4meetingus.GateRecord) (
	[]consent.UserID, bool, map[consent.UserID]HoldRecord, error) {
	users, unsafe := population(gate)
	holds, err := readHolds(ctx, tx, loc, users)
	return users, unsafe, holds, err
}

// MayRecordNow is the recording interlock's read side (for F25): whether
// the room's epoch may be recorded at the room's now. It reads, through tx,
// the room (epoch must be its current one, else ErrEpochNotCurrent), the
// epoch's gate, the held reductions of every person in the safety set (live
// and superseded credentials until retired, open admissions, known
// connections) in every path past the gate, the schedule (a cancelled
// meeting is never recorded), the current disclosure and every person's
// stream summary: call it inside the transaction that writes the recording
// command, so a concurrent withdrawal (which always rewrites the stream's
// head) or hold conflicts with it (consent4meetingus's interlock). ok needs
// every one of them to consent, none of them to have a held reduction that
// blocks this meeting (a series one blocks every meeting of the series, one
// of unknown scope every meeting of the space), and the gate to be safe
// (unsafe: RecordingUnsafe or a connection the gate cannot map to a
// person). blocking is SERVER ONLY: never show it, or anything derived from
// it, to participants. Any failure is an error and grants nothing; a
// product without a disclosure source never records.
func (s *Service) MayRecordNow(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, epoch int) (ok bool, blocking int, unsafe bool, err error) {
	b, bound := s.binding(loc)
	if !bound || !validLocation(loc) || epoch < 1 {
		return false, 0, false, fmt.Errorf("roomconsent4meetingus: no consent for %+v epoch %d", loc, epoch)
	}
	room := &room4meetingus.RoomRecord{}
	gate := &room4meetingus.GateRecord{}
	roomRec := record.NewRecordWithData(room4meetingus.RoomKey(loc), room)
	gateRec := record.NewRecordWithData(room4meetingus.EpochKey(loc, epoch), gate)
	if err = tx.GetMulti(ctx, []record.Record{roomRec, gateRec}); err != nil {
		return false, 0, false, err
	}
	switch {
	case !roomRec.Exists() || room.CurrentEpoch != epoch:
		return false, 0, false, fmt.Errorf("%w: epoch %d", ErrEpochNotCurrent, epoch)
	case !gateRec.Exists():
		return false, 0, false, fmt.Errorf("roomconsent4meetingus: epoch %d has no gate", epoch)
	}
	users, unsafe, holds, err := gateHolds(ctx, tx, loc, gate)
	if err != nil {
		return false, 0, unsafe, err
	}
	var st state
	if err = s.readSchedule(ctx, tx, b, loc, &st); err != nil {
		return false, 0, unsafe, err
	}
	switch {
	case st.sched.Cancelled:
		return false, 0, unsafe, nil
	case st.cur == nil:
		return false, 0, unsafe, st.disc
	}
	ok, blocking, err = mayRecord(ctx, consentstore4meetingus.OnRead(tx), loc, st.series, users, holds, st.occ, st.cur, s.room.Now())
	return ok && !unsafe, blocking, unsafe, err
}

// validLocation: loc is one the room and the consent store can key
// (room4meetingus.Location.Valid checks the space id as a space key needs
// it: building one from anything else panics; PR 81 round 2 m2).
func validLocation(loc room4meetingus.Location) bool { return loc.Valid() }

// ServesHTTP delegates to the room (room4meetingus.ProductBinding.InProcessOnly).
func (s *Service) ServesHTTP(product coretypes.ExtID) bool { return s.room.ServesHTTP(product) }
