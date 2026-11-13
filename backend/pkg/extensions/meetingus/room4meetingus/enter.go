package room4meetingus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// EnterRequest asks to enter a room. UserID is the authenticated user (never
// client-supplied); RequestID is the client's idempotency key for this press
// of Start/Join (16..64 URL-safe characters).
type EnterRequest struct {
	UserID string
	Location
	RequestID string
	Role      c.Role
}

// Outcome is the overall result of Enter.
type Outcome string

const (
	OutcomeAdmitted   Outcome = "admitted"    // the credential is in this result
	OutcomeRefused    Outcome = "refused"     // see Reason and Class
	OutcomeInProgress Outcome = "in_progress" // the same request is being processed: poll Status
	// OutcomeAlreadyIssued: this request was admitted before. The credential is
	// never stored, so it is not returned again; the client starts a new request.
	OutcomeAlreadyIssued Outcome = "already_issued"
)

// EnterResult is the result of Enter. Credential is set only for
// OutcomeAdmitted and redacts itself in every formatting and encoding path.
type EnterResult struct {
	Outcome             Outcome
	Attempt             AttemptState
	Admission           AdmissionState
	Reason              c.Reason
	Class               c.Class
	Credential          p.Credential
	RoomURL             string
	CredentialExpiresAt time.Time
	OpensAt             time.Time
	StartsAt            time.Time
	ClosesAt            time.Time
}

func refused(r c.Reason, opensAt time.Time) EnterResult {
	return EnterResult{Outcome: OutcomeRefused, Attempt: attemptStateFor(r), Reason: r, Class: r.Class(), OpensAt: opensAt}
}

// progress reports an admission that this call will not advance.
func progress(adm AdmissionRecord) EnterResult {
	switch adm.State {
	case AdmissionPending, AdmissionMinting, AdmissionHeld:
		return EnterResult{Outcome: OutcomeInProgress, Attempt: AttemptReceived, Admission: adm.State}
	case AdmissionMinted, AdmissionJoined:
		return EnterResult{Outcome: OutcomeAlreadyIssued, Attempt: AttemptAdmitted, Admission: adm.State}
	}
	r := refused(adm.Reason, time.Time{})
	r.Admission = adm.State
	return r
}

type entry struct {
	s   *Service
	b   ProductBinding
	req EnterRequest
	loc Location
	id  string
	att AttemptRecord
}

// step is what one transaction decided. done means Enter returns res now.
type step struct {
	done  bool
	res   EnterResult
	epoch int
	adm   AdmissionRecord
	gate  GateRecord
}

// Enter admits the authenticated user to the room of loc, or refuses.
//
// Order (plan R3 (b), R4 b-1/b-5, R4.1 rulings 1-2): intent (own transaction)
// -> tx1 (authority, schedule, canonical meeting, room, gate; create-if-absent
// room/epoch/gate/locator; admission pending) -> provider room (outside any
// transaction, one claimant) -> tx2 (re-authorise; device slot + credential
// ledger entry; admission minting) -> mint -> tx3 (re-authorise; reveal only
// if nothing changed and at least MinTokenRemaining is left).
//
// The error is non-nil only for ErrInvalidRequest and ErrServiceUnavailable
// (the intent could not be written). Every other failure is a refused result
// with a service Class and is recorded on the intent.
func (s *Service) Enter(ctx context.Context, req EnterRequest) (EnterResult, error) {
	if req.UserID == "" || len(req.UserID) > 128 || !req.valid() || !requestIDPattern.MatchString(req.RequestID) || req.Role == "" {
		return EnterResult{}, ErrInvalidRequest
	}
	b, ok := s.cf.products[req.Product]
	if !ok {
		return refused(c.ReasonNotFound, time.Time{}), nil
	}
	e := &entry{s: s, b: b, req: req, loc: req.Location, id: AttemptID(req.UserID, req.RequestID)}
	if err := e.writeIntent(ctx); err != nil {
		s.intentFailed(ctx, e.loc, e.id)
		return EnterResult{}, ErrServiceUnavailable
	}
	switch e.att.State {
	case AttemptReceived:
	case AttemptAdmitted:
		return EnterResult{Outcome: OutcomeAlreadyIssued, Attempt: AttemptAdmitted, Admission: AdmissionMinted}, nil
	default:
		var opensAt time.Time
		if e.att.OpensAt != nil {
			opensAt = *e.att.OpensAt
		}
		return refused(e.att.Reason, opensAt), nil
	}
	if req.Role != c.RoleParticipant {
		return e.conclude(ctx, c.ReasonRoleRefused), nil
	}
	return e.run(ctx), nil
}

func (s *Service) intentFailed(ctx context.Context, loc Location, attemptID string) {
	logus.Errorf(ctx, "meetingus room: entry intent not persisted: product=%s space=%s session=%s attempt=%s",
		loc.Product, loc.SpaceID, loc.MeetingID, attemptID)
	f := IntentFailure{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID, AttemptID: attemptID, At: s.now()}
	if err := s.cf.recovery.RecoverIntent(ctx, f); err != nil {
		logus.Errorf(ctx, "meetingus room: intent recovery not enqueued (accepted residual risk): session=%s attempt=%s",
			loc.MeetingID, attemptID)
	}
}

func (e *entry) attemptRecord() record.Record {
	return record.NewRecordWithData(AttemptKey(e.loc, e.id), &e.att)
}

// writeIntent persists the intent `received` before anything else, or loads
// the existing attempt of this request.
func (e *entry) writeIntent(ctx context.Context) error {
	return e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := e.s.now()
		e.att = AttemptRecord{}
		rec := e.attemptRecord()
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if rec.Exists() {
			return nil
		}
		e.att = AttemptRecord{UserID: e.req.UserID, Role: e.req.Role, State: AttemptReceived, ReceivedAt: now, UpdatedAt: now}
		return tx.Set(ctx, rec)
	})
}

// putAttempt writes the attempt inside tx (a blind write of the in-memory copy).
func (e *entry) putAttempt(ctx context.Context, tx dal.ReadwriteTransaction, st AttemptState, r c.Reason, now time.Time) error {
	e.att.State, e.att.Reason, e.att.Class, e.att.UpdatedAt = st, r, r.Class(), now
	return tx.Set(ctx, e.attemptRecord())
}

// conclude records a refusal on the attempt in its own transaction. If that
// write fails the intent stays `received`, which already forces review.
func (e *entry) conclude(ctx context.Context, r c.Reason) EnterResult {
	if err := e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return e.putAttempt(ctx, tx, attemptStateFor(r), r, e.s.now())
	}); err != nil {
		logus.Errorf(ctx, "meetingus room: refusal not recorded, intent stays received: session=%s attempt=%s reason=%s",
			e.loc.MeetingID, e.id, r)
	}
	return refused(r, time.Time{})
}

func (e *entry) run(ctx context.Context) EnterResult {
	s1, err := e.tx1(ctx)
	if err != nil {
		return e.conclude(ctx, serviceReason(err))
	}
	call(e.s.hooks.afterTx1)
	if s1.done {
		return s1.res
	}
	gate, err := e.ensureProvider(ctx, s1.epoch)
	if err != nil {
		return e.abandon(ctx, s1.epoch, serviceReason(err), false)
	}
	call(e.s.hooks.afterProvider)
	pe, _ := gate.participant(e.req.UserID)
	if gate.freeSlot(e.req.UserID, pe.Alias, s1.adm.MaxDevices) == 0 && gate.retirable(e.req.UserID, e.s.now(), e.s.cf.freshness) {
		// best effort: a failed readback leaves every slot busy (fail closed)
		_, _ = e.s.RetireCredentials(ctx, e.loc, s1.epoch)
	}
	s2, err := e.tx2(ctx, s1.epoch)
	if err != nil {
		return e.abandon(ctx, s1.epoch, serviceReason(err), false)
	}
	call(e.s.hooks.afterTx2)
	if s2.done {
		return s2.res
	}
	alias, _ := p.ParseAlias(s2.adm.Alias) // a malformed stored alias is refused by the transport as invalid
	cred, err := e.s.cf.transport.IssueEntryToken(ctx, p.TokenRequest{Room: s2.gate.RoomName, Alias: alias, Slot: s2.adm.Slot,
		NotBefore: wholeSecond(e.s.now()), Expires: s2.adm.PlannedExpiry})
	if err != nil {
		// Only a definite refusal proves no token exists; otherwise the
		// credential stays in the ledger until a readback retires it.
		return e.abandon(ctx, s1.epoch, c.ReasonProviderUnavailable, p.DefinitelyNotApplied(err))
	}
	call(e.s.hooks.afterMint)
	s3, err := e.tx3(ctx, s1.epoch)
	if err != nil {
		return e.abandon(ctx, s1.epoch, serviceReason(err), false)
	}
	if !s3.done {
		s3.res.Credential = cred
	}
	return s3.res
}

func (e *entry) newAdmission(v verdict, epoch int, now time.Time) AdmissionRecord {
	return AdmissionRecord{ID: e.id, UserID: e.req.UserID, Epoch: epoch, State: AdmissionPending, DecisionID: v.dec.DecisionID,
		DecisionValidUntil: v.dec.ValidUntil, ContactID: v.dec.ContactID, Kind: v.dec.Kind, MaxDevices: v.dec.MaxDevices,
		OccurrenceRevision: v.sched.OccurrenceRevision, Deadline: now.Add(e.s.cf.admissionTTL), CreatedAt: now, UpdatedAt: now}
}

// tx1: reads (authority, schedule, room, canonical meeting, then gate +
// admission or locator) before any write.
func (e *entry) tx1(ctx context.Context) (st step, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		st, e.att.OpensAt = step{}, nil
		now := e.s.now()
		v, err := e.s.authorize(ctx, tx, e.b, e.req.UserID, e.loc, now)
		if err != nil {
			return err
		}
		if v.reason != "" {
			st.done, st.res = true, refused(v.reason, time.Time{})
			if v.reason == c.ReasonOpensLater && !v.sched.OpensAt.IsZero() {
				at := v.sched.OpensAt
				st.res.OpensAt, e.att.OpensAt = at, &at
			}
			return e.putAttempt(ctx, tx, attemptStateFor(v.reason), v.reason, now)
		}
		room := &RoomRecord{}
		roomRec := record.NewRecordWithData(RoomKey(e.loc), room)
		meetingKey := dbo4meetingus.NewMeetingKey(e.loc.SpaceID, e.b.Meetings.ExtensionID(), e.loc.MeetingID)
		meetingRec := record.NewRecordWithData(meetingKey, e.b.Meetings.NewRecordData())
		if err := tx.GetMulti(ctx, []record.Record{roomRec, meetingRec}); err != nil {
			return err
		}
		if !roomRec.Exists() {
			return e.createEpoch(ctx, tx, &st, v, meetingRec, now)
		}
		return e.joinEpoch(ctx, tx, &st, v, room.CurrentEpoch, now)
	})
	return st, err
}

func (e *entry) createEpoch(ctx context.Context, tx dal.ReadwriteTransaction, st *step, v verdict, meetingRec record.Record, now time.Time) error {
	cf := &e.s.cf
	name, err := p.GroupRoomName(cf.mode, e.s.entropy)
	if err != nil {
		return errProvider
	}
	loc := &LocatorRecord{}
	locRec := record.NewRecordWithData(LocatorKey(cf.account, string(cf.mode), name), loc)
	if err := tx.GetMulti(ctx, []record.Record{locRec}); err != nil {
		return err
	}
	if locRec.Exists() {
		return errStorage // a locator collision is an operational error, never a priority rule
	}
	const epoch = 1
	adm := e.newAdmission(v, epoch, now)
	meetingKey := meetingRec.Key().String()
	gate := &GateRecord{Epoch: epoch, MeetingKey: meetingKey, Product: string(e.loc.Product), SpaceID: string(e.loc.SpaceID),
		MeetingID: e.loc.MeetingID, OccurrenceRevision: v.sched.OccurrenceRevision, Account: cf.account, Mode: string(cf.mode),
		RoomName: name, State: GateOpen, OpensAt: v.sched.OpensAt, StartsAt: v.sched.StartsAt, EndsAt: v.sched.EndsAt,
		ClosesAt: closesAt(v.sched), Provider: ProviderRecord{State: ProviderNone, UpdatedAt: now},
		Participants: []ParticipantEntry{}, Credentials: []CredentialEntry{}, Connections: []ConnectionEntry{},
		OpenAdmissions: []OpenAdmissionEntry{{AdmissionID: adm.ID, UserID: adm.UserID, Deadline: adm.Deadline}}, Seq: 1, CreatedAt: now}
	*loc = LocatorRecord{Account: cf.account, Mode: string(cf.mode), RoomName: name, Product: string(e.loc.Product),
		SpaceID: string(e.loc.SpaceID), MeetingID: e.loc.MeetingID, Epoch: epoch, CreatedAt: now}
	room := &RoomRecord{Product: string(e.loc.Product), SpaceID: string(e.loc.SpaceID), MeetingID: e.loc.MeetingID,
		MeetingKey: meetingKey, CurrentEpoch: epoch, CreatedAt: now}
	writes := []record.Record{
		record.NewRecordWithData(RoomKey(e.loc), room),
		record.NewRecordWithData(EpochKey(e.loc, epoch), gate),
		locRec,
		record.NewRecordWithData(AdmissionKey(e.loc, epoch, adm.ID), &adm),
	}
	if !meetingRec.Exists() {
		writes = append(writes, meetingRec) // the canonical meeting: identity only, never sensitive state
	}
	if err := tx.SetMulti(ctx, writes); err != nil {
		return err
	}
	e.att.Epoch, e.att.AdmissionID = epoch, adm.ID
	st.epoch, st.adm, st.gate = epoch, adm, *gate
	return e.putAttempt(ctx, tx, AttemptReceived, "", now)
}

func (e *entry) joinEpoch(ctx context.Context, tx dal.ReadwriteTransaction, st *step, v verdict, epoch int, now time.Time) error {
	gate, adm := &GateRecord{}, &AdmissionRecord{}
	gateRec := record.NewRecordWithData(EpochKey(e.loc, epoch), gate)
	admRec := record.NewRecordWithData(AdmissionKey(e.loc, epoch, e.id), adm)
	if err := tx.GetMulti(ctx, []record.Record{gateRec, admRec}); err != nil {
		return err
	}
	if !gateRec.Exists() {
		return errStorage
	}
	st.epoch, st.gate = epoch, *gate
	if admRec.Exists() { // the same request again: report, never a second admission
		st.done, st.res, st.adm = true, progress(*adm), *adm
		return nil
	}
	var r c.Reason
	switch {
	case gate.OccurrenceRevision != v.sched.OccurrenceRevision:
		r = c.ReasonMoved // a moved occurrence never enters the old epoch; epoch rollover is the lifecycle task's
	case gate.State != GateOpen:
		r = c.ReasonEnded
	case gate.Provider.State == ProviderFailed:
		r = c.ReasonProviderUnavailable
	}
	if r != "" {
		st.done, st.res = true, refused(r, time.Time{})
		return e.putAttempt(ctx, tx, attemptStateFor(r), r, now)
	}
	*adm = e.newAdmission(v, epoch, now)
	gate.OpenAdmissions = append(gate.OpenAdmissions, OpenAdmissionEntry{AdmissionID: adm.ID, UserID: adm.UserID, Deadline: adm.Deadline})
	gate.Seq++
	if err := tx.SetMulti(ctx, []record.Record{gateRec, admRec}); err != nil {
		return err
	}
	e.att.Epoch, e.att.AdmissionID = epoch, adm.ID
	st.adm, st.gate = *adm, *gate
	return e.putAttempt(ctx, tx, AttemptReceived, "", now)
}

// recheck is the common fence of tx2 and tx3 against what tx1 bound.
func recheck(v verdict, adm *AdmissionRecord, gate *GateRecord, now time.Time) c.Reason {
	switch {
	case !now.Before(adm.Deadline):
		return c.ReasonAdmissionExpired
	case !now.Before(earlier(adm.DecisionValidUntil, v.dec.ValidUntil)):
		return c.ReasonDecisionExpired
	case v.dec.ContactID != adm.ContactID || v.dec.Kind != adm.Kind:
		return c.ReasonNotFound
	case v.sched.OccurrenceRevision != adm.OccurrenceRevision || adm.OccurrenceRevision != gate.OccurrenceRevision:
		return c.ReasonMoved
	case gate.State != GateOpen:
		return c.ReasonEnded
	case gate.Provider.State != ProviderReady:
		return c.ReasonProviderUnavailable
	}
	return ""
}

// readAdmission reads the admission and the gate of epoch inside tx.
func (e *entry) readAdmission(ctx context.Context, tx dal.ReadwriteTransaction, epoch int) (*AdmissionRecord, *GateRecord, []record.Record, error) {
	adm, gate := &AdmissionRecord{}, &GateRecord{}
	recs := []record.Record{record.NewRecordWithData(AdmissionKey(e.loc, epoch, e.id), adm), record.NewRecordWithData(EpochKey(e.loc, epoch), gate)}
	if err := tx.GetMulti(ctx, recs); err != nil {
		return nil, nil, nil, err
	}
	if !recs[0].Exists() || !recs[1].Exists() {
		return nil, nil, nil, errStorage
	}
	return adm, gate, recs, nil
}

func (e *entry) aliasFor(gate *GateRecord) (string, error) {
	if pe, ok := gate.participant(e.req.UserID); ok {
		return pe.Alias, nil
	}
	a, err := p.NewAlias(e.s.cf.aliasKey, gate.RoomName, e.req.UserID)
	if err != nil || gate.aliasTaken(a.String(), e.req.UserID) {
		return "", errStorage
	}
	return a.String(), nil
}

// tx2: re-authorise in the same transaction, then allocate the device slot
// and the credential ledger entry on the gate.
func (e *entry) tx2(ctx context.Context, epoch int) (st step, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		st = step{epoch: epoch}
		now := e.s.now()
		v, err := e.s.authorize(ctx, tx, e.b, e.req.UserID, e.loc, now)
		if err != nil {
			return err
		}
		adm, gate, recs, err := e.readAdmission(ctx, tx, epoch)
		if err != nil {
			return err
		}
		if adm.State != AdmissionPending {
			st.done, st.res = true, progress(*adm)
			return nil
		}
		r := v.reason
		if r == "" {
			r = recheck(v, adm, gate, now)
		}
		var alias string
		var slot int
		if r == "" {
			if alias, err = e.aliasFor(gate); err != nil {
				return err
			}
			if slot = gate.freeSlot(e.req.UserID, alias, min(adm.MaxDevices, v.dec.MaxDevices)); slot == 0 {
				r = c.ReasonTooManyDevices
			}
		}
		if r != "" {
			settle(adm, gate, r, false, now)
			st.done, st.res = true, refused(r, time.Time{})
			if err := tx.SetMulti(ctx, recs); err != nil {
				return err
			}
			return e.putAttempt(ctx, tx, attemptStateFor(r), r, now)
		}
		nb := wholeSecond(now)
		adm.State, adm.Alias, adm.Slot, adm.NotBefore, adm.PlannedExpiry = AdmissionMinting, alias, slot, nb, nb.Add(e.s.cf.lifetime)
		adm.DecisionID, adm.DecisionValidUntil, adm.UpdatedAt = v.dec.DecisionID, earlier(adm.DecisionValidUntil, v.dec.ValidUntil), now
		gate.removeOpen(adm.ID)
		if _, ok := gate.participant(e.req.UserID); !ok {
			gate.Participants = append(gate.Participants, ParticipantEntry{UserID: e.req.UserID, Alias: alias, ContactID: adm.ContactID,
				Kind: string(adm.Kind), FirstAdmissionID: adm.ID})
		}
		gate.Credentials = append(gate.Credentials, CredentialEntry{AdmissionID: adm.ID, UserID: e.req.UserID, Alias: alias, Slot: slot,
			PlannedAt: now, PlannedExpiry: adm.PlannedExpiry})
		gate.Seq++
		st.adm, st.gate = *adm, *gate
		return tx.SetMulti(ctx, recs)
	})
	return st, err
}

// tx3: re-authorise in the same transaction and reveal only if nothing that
// tx1/tx2 bound has changed. It reads the gate but never writes it: a
// credential that is not revealed stays counted until it is retired.
func (e *entry) tx3(ctx context.Context, epoch int) (st step, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		st = step{epoch: epoch}
		now := e.s.now()
		v, err := e.s.authorize(ctx, tx, e.b, e.req.UserID, e.loc, now)
		if err != nil {
			return err
		}
		adm, gate, recs, err := e.readAdmission(ctx, tx, epoch)
		if err != nil {
			return err
		}
		if adm.State != AdmissionMinting {
			st.done, st.res = true, progress(*adm)
			return nil
		}
		r := v.reason
		if r == "" {
			r = recheck(v, adm, gate, now)
		}
		if i := gate.credentialOf(adm.ID); r == "" && (i < 0 || gate.Credentials[i].RetiredAt != nil) {
			r = c.ReasonStorageUnavailable
		}
		if r == "" && adm.PlannedExpiry.Sub(now) < MinTokenRemaining {
			r = c.ReasonTokenTooShort
		}
		if r != "" {
			adm.State, adm.Reason, adm.UpdatedAt = admissionStateFor(r), r, now
			st.done, st.res = true, refused(r, time.Time{})
			if err := tx.Set(ctx, recs[0]); err != nil {
				return err
			}
			return e.putAttempt(ctx, tx, attemptStateFor(r), r, now)
		}
		// The token's expiry is exactly the Expires sent (the transport sends it verbatim).
		actual := adm.PlannedExpiry
		adm.State, adm.ActualExpiry, adm.UpdatedAt = AdmissionMinted, &actual, now
		st.res = EnterResult{Outcome: OutcomeAdmitted, Attempt: AttemptAdmitted, Admission: AdmissionMinted, RoomURL: gate.Provider.URL,
			CredentialExpiresAt: actual, OpensAt: gate.OpensAt, StartsAt: gate.StartsAt, ClosesAt: gate.ClosesAt}
		if err := tx.Set(ctx, recs[0]); err != nil {
			return err
		}
		return e.putAttempt(ctx, tx, AttemptAdmitted, "", now)
	})
	return st, err
}

// abandon settles an unfinished admission after a failed step, in its own
// transaction, and records the refusal on the attempt.
func (e *entry) abandon(ctx context.Context, epoch int, r c.Reason, notIssued bool) EnterResult {
	if err := e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := e.s.now()
		adm, gate, recs, err := e.readAdmission(ctx, tx, epoch)
		if err != nil {
			return err
		}
		writes := []record.Record{}
		if adm.State == AdmissionPending || adm.State == AdmissionMinting {
			writes = append(writes, recs[0])
			if settle(adm, gate, r, notIssued, now) {
				writes = append(writes, recs[1])
			}
		}
		if err := tx.SetMulti(ctx, writes); err != nil {
			return err
		}
		return e.putAttempt(ctx, tx, attemptStateFor(r), r, now)
	}); err != nil {
		logus.Errorf(ctx, "meetingus room: abandoned admission not recorded: session=%s attempt=%s reason=%s", e.loc.MeetingID, e.id, r)
	}
	return refused(r, time.Time{})
}
