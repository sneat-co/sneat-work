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
}

// New returns the consent service of room.
func New(room *room4meetingus.Service) (*Service, error) {
	if room == nil {
		return nil, room4meetingus.ErrInvalidConfig
	}
	return &Service{room: room}, nil
}

var errNotMember = errors.New("roomconsent4meetingus: not a member")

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
// locale.
type current struct {
	wordingID string
	version   int
	kind      c.SessionKind
	facts     string            // canonical facts JSON
	locales   []string          // normalised, in the product's order (the first is the default)
	byLocale  map[string]string // locale -> hash
}

// disclosure is the domain disclosure of a locale.
func (cur *current) disclosure(locale string) consent.Disclosure {
	return consent.Disclosure{Version: cur.version, Hash: cur.byLocale[locale], Kind: consent.Kind(cur.kind)}
}

// all is the domain disclosure of every locale.
func (cur *current) all() []consent.Disclosure {
	out := make([]consent.Disclosure, len(cur.locales))
	for i, l := range cur.locales {
		out[i] = cur.disclosure(l)
	}
	return out
}

// validate checks and hashes a product disclosure against the schedule's kind.
func validate(d c.ConsentDisclosure, kind c.SessionKind) (*current, error) {
	if d.Kind != kind {
		return nil, fmt.Errorf("%w: kind %q, the schedule's %q", ErrInvalidDisclosure, d.Kind, kind)
	}
	if len(d.Locales) == 0 || len(d.Locales) > MaxLocales {
		return nil, fmt.Errorf("%w: %d locales", ErrInvalidDisclosure, len(d.Locales))
	}
	cur := &current{wordingID: d.WordingID, version: d.Version, kind: d.Kind, byLocale: map[string]string{}}
	for _, raw := range d.Locales {
		l, ok := NormalizeLocale(raw)
		if !ok {
			return nil, fmt.Errorf("%w: locale %q", ErrInvalidDisclosure, raw)
		}
		if _, dup := cur.byLocale[l]; dup {
			continue
		}
		canon, facts, err := Canonical(d.WordingID, l, d.Version, d.Kind, d.Facts)
		if err != nil {
			return nil, err
		}
		cur.facts = facts
		cur.byLocale[l] = Hash(canon)
		cur.locales = append(cur.locales, l)
	}
	return cur, nil
}

// state is what one read of a room's consent sees for one viewer.
type state struct {
	member room4meetingus.Member
	sched  c.Schedule
	series string
	occ    consent.Occurrence
	cur    *current // nil: no valid current disclosure (discErr)
	disc   error
	gate   *room4meetingus.GateRecord
	reqs   RequestsRecord
	reqRec record.Record
	key    consent.StreamKey
	stream []consentstore4meetingus.Stored
	events []consent.Event
	rights c.RecordingRights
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
	d, err := b.Disclosure.CurrentDisclosure(ctx, room4meetingus.ReadOnly(tx), c.DisclosureSubject{Subject: subj, SeriesID: st.series})
	if err == nil {
		st.cur, err = validate(d, sched.Kind)
	}
	if err != nil {
		st.disc = err
		logus.Errorf(ctx, "roomconsent4meetingus: no valid disclosure for %s/%s/%s: %v", loc.Product, loc.SpaceID, loc.MeetingID, err)
	}
	return nil
}

// readRoom reads the room's gate (if any) and the series' requests.
func readRoom(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, st *state) error {
	room := &room4meetingus.RoomRecord{}
	roomRec := record.NewRecordWithData(room4meetingus.RoomKey(loc), room)
	st.reqRec = record.NewRecordWithData(RequestsKey(loc, st.series), &st.reqs)
	if err := tx.GetMulti(ctx, []record.Record{roomRec, st.reqRec}); err != nil {
		return err
	}
	if st.reqRec.Exists() && (st.reqs.Product != string(loc.Product) || st.reqs.Series != st.series) {
		return fmt.Errorf("requests record of %s names %s/%s", st.series, st.reqs.Product, st.reqs.Series)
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

// read reads everything a viewer's consent depends on through tx, reads
// only: membership (errNotMember), schedule, disclosure, gate, requests,
// the viewer's stream and the viewer's recording rights.
func (s *Service) read(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, loc room4meetingus.Location,
	userID string, now time.Time) (*state, error) {
	st := &state{}
	m, ok, err := s.room.AuthorizeMember(ctx, tx, b, userID, loc, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNotMember
	}
	st.member = m
	if err := s.readSchedule(ctx, tx, b, loc, st); err != nil {
		return nil, err
	}
	if err := readRoom(ctx, tx, loc, st); err != nil {
		return nil, err
	}
	st.key = streamKey(loc, st.series, userID)
	if st.stream, err = consentstore4meetingus.OnRead(tx).LoadStored(ctx, st.key); err != nil {
		return nil, err
	}
	st.events = make([]consent.Event, len(st.stream))
	for i, e := range st.stream {
		st.events[i] = e.Event
	}
	st.rights = s.rights(ctx, tx, b, loc, st, userID)
	return st, nil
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

// mayRecord evaluates the safety set of gate through tx: ok only when
// everyone in it consents to occ under a current disclosure and the gate is
// safe. The count is SERVER ONLY.
func mayRecord(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, series string, gate *room4meetingus.GateRecord,
	occ consent.Occurrence, cur *current, now time.Time) (ok bool, blocking int, unsafe bool, err error) {
	users, unsafe := population(gate)
	rw := consentstore4meetingus.OnRead(tx)
	streams, err := consent.LoadStreams(ctx, rw, streamKey(loc, series, ""), users)
	if err != nil {
		return false, 0, unsafe, err
	}
	ok, blocking = consent.MayRecordAny(users, streams, occ, cur.all(), now)
	return ok && !unsafe, blocking, unsafe, nil
}

// MayRecordNow is the recording interlock's read side (for F25): whether
// the room's epoch may be recorded at the room's now. It reads, through tx,
// the epoch's gate, the schedule, the current disclosure and the stream of
// every person in the safety set (live and superseded credentials, open
// admissions, known connections): call it inside the transaction that
// writes the recording command, so a concurrent withdrawal conflicts with
// it (consent4meetingus's interlock). ok needs every one of them to consent
// and the gate to be safe (unsafe: RecordingUnsafe or a connection the gate
// cannot map to a person). blocking is SERVER ONLY: never show it, or
// anything derived from it, to participants. Any failure is an error and
// grants nothing; a product without a disclosure source never records.
func (s *Service) MayRecordNow(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, epoch int) (ok bool, blocking int, unsafe bool, err error) {
	b, bound := s.binding(loc)
	if !bound || !loc.Valid() || epoch < 1 {
		return false, 0, false, fmt.Errorf("roomconsent4meetingus: no consent for %+v epoch %d", loc, epoch)
	}
	var st state
	if err = s.readSchedule(ctx, tx, b, loc, &st); err != nil {
		return false, 0, false, err
	}
	if st.cur == nil {
		return false, 0, false, st.disc
	}
	gate := &room4meetingus.GateRecord{}
	gateRec := record.NewRecordWithData(room4meetingus.EpochKey(loc, epoch), gate)
	if err = tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
		return false, 0, false, err
	}
	if !gateRec.Exists() {
		return false, 0, false, fmt.Errorf("roomconsent4meetingus: epoch %d has no gate", epoch)
	}
	return mayRecord(ctx, tx, loc, st.series, gate, st.occ, st.cur, s.room.Now())
}
