package room4meetingus

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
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
	// RetryAfter is how long to wait before a new request, for a retry-class
	// refusal (rate_limited) answered by this call; zero otherwise.
	RetryAfter time.Duration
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
	// owner: this execution created the admission in tx1. Only the owner
	// advances or settles it; any other execution of the same request reports.
	owner bool
	// The accepted invitation observed by the committed first transaction.
	turnPromptID string
	// budget is the per-room budget decision of this request: charged at most
	// ONCE per request, on the first tx1 attempt that reaches it, and reused by
	// every retry of tx1 (a transaction retry never spends a second unit).
	budget *budgetDecision
	// snap is the room presence snapshot this entry's slot decision uses
	// (taken or reused after tx1 when every slot looked busy).
	snap *presenceSnapshot
	// plan is the agenda plan read after tx1 admitted the requester (nil:
	// none or unavailable), pinned in tx2 (PR 79 R3-m3).
	plan *PinnedPlan
	// reconnect: an entry during the informal extension whose snapshot
	// showed another participant still in the room (F11); tx2 and tx3 admit
	// an extension entry only with it.
	reconnect bool
}

type budgetDecision struct {
	ok   bool
	wait time.Duration
}

// roomBudget charges the room's enter budget once per request and returns
// the remembered decision on every later call (tx1 retries).
func (e *entry) roomBudget(ctx context.Context) budgetDecision {
	if e.budget == nil {
		ok, wait := e.s.cf.limiter.AllowRoom(ctx, OpEnter, e.loc)
		e.budget = &budgetDecision{ok: ok, wait: wait}
	}
	return *e.budget
}

// step is what one transaction decided. done means Enter returns res now.
type step struct {
	done         bool
	res          EnterResult
	epoch        int
	turnPromptID string
	adm          AdmissionRecord
	gate         GateRecord
	checkSlots   bool // every slot looks busy: decide them against a presence snapshot (ruling R2-M2)
	// checkPeers: an entry during the extension: a snapshot must show
	// another participant still in the room (alias is the requester's).
	checkPeers bool
	alias      string
}

// valid checks every client-supplied field before anything is stored.
func (r EnterRequest) valid() bool {
	return idPattern.MatchString(r.UserID) && r.Location.valid() && requestIDPattern.MatchString(r.RequestID) &&
		(r.Role == c.RoleParticipant || r.Role == c.RoleWatching)
}

// Enter admits the authenticated user to the room of loc, or refuses.
//
// Order (plan R3 (b), R4 b-1/b-5, R4.1 rulings 1-2): validation, per-user
// rate limit, product binding and role (nothing written for any of them) ->
// from here on a context detached from the request's cancellation and
// bounded by the work timeout: intent (own transaction) -> tx1 (authority,
// schedule; per-room rate limit for an allowed requester only; canonical
// meeting, room, gate; create-if-absent
// room/epoch/gate/locator; admission pending) -> provider room (outside any
// transaction, one claimant) -> tx2 (re-authorise; device slot + credential
// ledger entry; admission minting) -> mint -> tx3 (re-authorise; reveal only
// if nothing changed and at least MinTokenRemaining is left). Final settle
// transactions (a refusal, an abandon) run on a fresh short context.
//
// The error is non-nil only for ErrInvalidRequest, ErrRateLimited and
// ErrServiceUnavailable (the intent could not be written). Every other
// failure is a refused result with a service Class, recorded on the intent.
func (s *Service) Enter(ctx context.Context, req EnterRequest) (EnterResult, error) {
	if !req.valid() {
		return EnterResult{}, ErrInvalidRequest
	}
	if err := s.limit(ctx, OpEnter, req.UserID); err != nil {
		return EnterResult{}, err
	}
	b, ok := s.cf.products[req.Product]
	if !ok {
		return refused(c.ReasonNotFound, time.Time{}), nil
	}
	if req.Role != c.RoleParticipant {
		return refused(c.ReasonRoleRefused, time.Time{}), nil
	}
	e := &entry{s: s, b: b, req: req, loc: req.Location, id: AttemptID(req.UserID, req.RequestID)}
	pressed := s.now() // the press: what a failed intent's recovery is judged at
	wctx, cancel := s.detach(ctx)
	defer cancel()
	st, err := e.writeIntent(wctx)
	switch {
	case errors.Is(err, errRequestReused):
		return EnterResult{}, ErrInvalidRequest
	case err != nil:
		s.intentFailed(wctx, e.loc, e.id, req.UserID, req.Role, pressed)
		return EnterResult{}, ErrServiceUnavailable
	case st.done:
		return st.res, nil
	}
	return e.run(wctx), nil
}

// errRequestReused: the user sent a request id already used for another room.
var errRequestReused = errors.New("room4meetingus: request id reused for another room")

func (s *Service) intentFailed(ctx context.Context, loc Location, attemptID, userID string, role c.Role, pressed time.Time) {
	logus.Errorf(ctx, "meetingus room: entry intent not persisted: product=%s space=%s session=%s attempt=%s",
		loc.Product, loc.SpaceID, loc.MeetingID, attemptID)
	// the authority was not asked yet: the requester is unverified
	f := IntentFailure{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID, AttemptID: attemptID, At: pressed,
		RequesterVerified: false, UserID: userID, Role: role}
	if err := s.cf.recovery.RecoverIntent(ctx, f); err != nil {
		logus.Errorf(ctx, "meetingus room: intent recovery not enqueued (accepted residual risk): session=%s attempt=%s",
			loc.MeetingID, attemptID)
	}
}

// readAttempt reads the stored attempt of this request inside tx.
func (e *entry) readAttempt(ctx context.Context, tx dal.ReadSession) (*AttemptRecord, record.Record, error) {
	att := &AttemptRecord{}
	rec := record.NewRecordWithData(AttemptKey(e.id), att)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return nil, nil, err
	}
	if !rec.Exists() {
		return att, rec, errStorage
	}
	return att, rec, nil
}

// settled reports what a stored attempt already decided, reading its
// admission when it is bound to one. It returns done=false only when this
// execution may still work on the attempt: it is received and either unbound
// (no admission yet, and this execution is not the owner) or bound to the
// admission this execution owns.
func (e *entry) settled(ctx context.Context, tx dal.ReadSession, att *AttemptRecord) (step, error) {
	switch {
	case att.State == AttemptAdmitted:
		return step{done: true, res: EnterResult{Outcome: OutcomeAlreadyIssued, Attempt: AttemptAdmitted, Admission: AdmissionMinted}}, nil
	case att.terminal():
		var opensAt time.Time
		if att.OpensAt != nil {
			opensAt = *att.OpensAt
		}
		return step{done: true, res: refused(att.Reason, opensAt)}, nil
	case att.Epoch > 0 && !e.owner:
		adm := &AdmissionRecord{}
		admRec := record.NewRecordWithData(AdmissionKey(e.loc, att.Epoch, e.id), adm)
		if err := tx.GetMulti(ctx, []record.Record{admRec}); err != nil {
			return step{}, err
		}
		if !admRec.Exists() {
			return step{done: true, res: EnterResult{Outcome: OutcomeInProgress, Attempt: AttemptReceived}}, nil
		}
		return step{done: true, res: progress(*adm), adm: *adm}, nil
	}
	return step{}, nil
}

// putAttempt moves the attempt (already read in tx and checked by settled)
// to st. A terminal attempt is never written again.
func putAttempt(ctx context.Context, tx dal.ReadwriteTransaction, att *AttemptRecord, rec record.Record, st AttemptState, r c.Reason, now time.Time) error {
	if att.terminal() {
		return errStorage // unreachable: settled() stops every execution first
	}
	att.State, att.Reason, att.Class, att.UpdatedAt = st, r, r.Class(), now
	att.ReviewExcluded = att.ReviewExcluded || r.Class() == c.ClassRetry // retry-class refusals never count toward review
	return tx.Set(ctx, rec)
}

// writeIntent persists the intent `received` before anything else (on the
// detached work context), or reports what the stored attempt of this request
// already decided. A request id reused for another room is invalid.
func (e *entry) writeIntent(ctx context.Context) (st step, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := e.s.now()
		att, rec, err := e.readAttempt(ctx, tx)
		if err != nil && !errors.Is(err, errStorage) {
			return err
		}
		if err == nil {
			if att.location() != e.loc {
				st = step{done: true}
				return errRequestReused
			}
			st, err = e.settled(ctx, tx, att)
			return err
		}
		st = step{}
		*att = AttemptRecord{UserID: e.req.UserID, Product: string(e.loc.Product), SpaceID: string(e.loc.SpaceID),
			MeetingID: e.loc.MeetingID, Role: e.req.Role, State: AttemptReceived, ReceivedAt: now, UpdatedAt: now}
		return tx.Set(ctx, rec)
	})
	return st, err
}

// conclude records a refusal on the attempt in its own transaction, on a
// fresh short context, unless the attempt was settled or bound meanwhile
// (then it reports that). If the write fails the intent stays `received`.
func (e *entry) conclude(ctx context.Context, r c.Reason) EnterResult {
	ctx, cancel := e.s.fresh(ctx)
	defer cancel()
	res := refused(r, time.Time{})
	if err := e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		res = refused(r, time.Time{})
		att, rec, err := e.readAttempt(ctx, tx)
		if err != nil {
			return err
		}
		if st, err := e.settled(ctx, tx, att); err != nil || st.done {
			if st.done {
				res = st.res
			}
			return err
		}
		return putAttempt(ctx, tx, att, rec, attemptStateFor(r), r, e.s.now())
	}); err != nil {
		logus.Errorf(ctx, "meetingus room: refusal not recorded, intent stays received: session=%s attempt=%s reason=%s",
			e.loc.MeetingID, e.id, r)
	}
	return res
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
	e.owner = true
	e.turnPromptID = s1.turnPromptID
	if _, err := e.ensureProvider(ctx, s1.epoch); err != nil {
		var ce *closedError
		if errors.As(err, &ce) {
			return e.abandon(ctx, s1.epoch, ce.reason, false)
		}
		return e.abandon(ctx, s1.epoch, serviceReason(err), false)
	}
	call(e.s.hooks.afterProvider)
	if s1.checkSlots || s1.checkPeers {
		// Every slot looks busy: decide them on a presence snapshot of the room
		// at once (ruling R2-M2). Still finding out is the retryable
		// checking_devices; a failed readback is the SERVICE refusal
		// presence_unavailable; too_many_devices only when the snapshot shows
		// every slot connected (tx2).
		sn, err := e.s.snapshot(ctx, e.loc, s1.epoch, s1.gate.RoomName)
		switch {
		case errors.Is(err, errReadbackThrottled):
			return e.abandonRetry(ctx, s1.epoch, e.s.readbacks.wait(roomReadbackKey(e.loc, s1.epoch), e.s.now(), e.s.cf.readback))
		case err != nil:
			logus.Warningf(ctx, "meetingus room: presence readback for entry failed: session=%s attempt=%s", e.loc.MeetingID, e.id)
			return e.abandon(ctx, s1.epoch, c.ReasonPresenceUnavailable, false)
		}
		if s1.checkSlots {
			if _, err := e.s.applyReadback(ctx, e.loc, s1.epoch, sn, e.req.UserID); err != nil {
				return e.abandon(ctx, s1.epoch, serviceReason(err), false)
			}
		}
		e.snap = &sn
		if s1.checkPeers {
			// the extension admits a reconnect only while another participant
			// remains (REQ:informal-extension)
			remain, err := e.s.othersRemain(ctx, e.loc, s1.epoch, &s1.gate, sn, s1.alias)
			if err != nil {
				return e.abandon(ctx, s1.epoch, serviceReason(err), false)
			}
			if e.reconnect = remain; !e.reconnect {
				return e.abandon(ctx, s1.epoch, c.ReasonEnded, false)
			}
		}
	}
	// The agenda plan is read only for a requester tx1 admitted (PR 79
	// R3-m3: a non-member causes no plan read) and pinned in tx2.
	e.readAgendaPlan(ctx)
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
		NotBefore: wholeSecond(e.s.now()), Expires: s2.adm.PlannedExpiry, ViewOnly: s2.adm.Kind.ViewOnly()})
	if err != nil {
		// Only a definite refusal proves no token exists; otherwise the
		// credential stays in the ledger until a readback retires it.
		return e.abandon(ctx, s1.epoch, c.ReasonProviderUnavailable, p.DefinitelyNotApplied(err))
	}
	call(e.s.hooks.afterMint)
	s3, err := e.tx3(ctx, s1.epoch, cred.ExpiresAt())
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

// tx1: reads (attempt, authority, schedule, room, canonical meeting, then
// gate + admission or locator) before any write.
func (e *entry) tx1(ctx context.Context) (st step, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		st = step{}
		now := e.s.now()
		att, attRec, err := e.readAttempt(ctx, tx)
		if err != nil {
			return err
		}
		if st, err = e.settled(ctx, tx, att); err != nil || st.done {
			return err
		}
		v, err := e.s.authorize(ctx, tx, e.b, e.req.UserID, e.loc, now, c.MinDecisionHorizon)
		if err != nil {
			return err
		}
		st.turnPromptID = v.turn.PromptID
		var wait time.Duration
		var excluded bool
		v.reason, excluded = pressVerdict(v, now)
		if v.reason == "" {
			// the room's provider budget, spent by allowed requesters only and
			// charged once per request (not once per transaction attempt)
			if b := e.roomBudget(ctx); !b.ok {
				v.reason, wait = c.ReasonRateLimited, b.wait
			}
		}
		if v.reason != "" {
			st.done, st.res = true, refused(v.reason, time.Time{})
			st.res.RetryAfter = wait
			att.OpensAt = nil
			if v.reason == c.ReasonOpensLater && !v.sched.OpensAt.IsZero() {
				at := v.sched.OpensAt
				st.res.OpensAt, att.OpensAt = at, &at
			}
			att.ReviewExcluded = excluded || v.reason.Class() == c.ClassRetry
			return putAttempt(ctx, tx, att, attRec, attemptStateFor(v.reason), v.reason, now)
		}
		room := &RoomRecord{}
		roomRec := record.NewRecordWithData(RoomKey(e.loc), room)
		meetingRec, err := e.canonicalRecord()
		if err != nil {
			return err
		}
		rev := &RevocationRecord{}
		revRec := record.NewRecordWithData(RevocationKey(e.loc, e.req.UserID), rev)
		if err := tx.GetMulti(ctx, []record.Record{roomRec, meetingRec, revRec}); err != nil {
			return err
		}
		if e.b.Room == RoomPrivateConversation && !meetingRec.Exists() {
			return errStorage
		}
		if revRec.Exists() { // revoked (C3): the revocation's reason on every path, nothing allocated
			r := revokedReason(rev.Reason)
			st.done, st.res = true, refused(r, time.Time{})
			att.ReviewExcluded = true
			return putAttempt(ctx, tx, att, attRec, attemptStateFor(r), r, now)
		}
		if !roomRec.Exists() {
			if r := newRoomVerdict(v); r != "" { // nobody ever entered: there is nobody to reconnect to
				st.done, st.res = true, refused(r, time.Time{})
				return putAttempt(ctx, tx, att, attRec, attemptStateFor(r), r, now)
			}
			return e.createEpoch(ctx, tx, &st, v, meetingRec, att, attRec, now, nil)
		}
		return e.joinEpoch(ctx, tx, &st, v, room, meetingRec, att, attRec, now)
	})
	return st, err
}

// canonicalMeeting fills a new canonical Meeting with the session roster
// (Contactus contact ids from the schedule, C2), identity only.
func canonicalMeeting(rec record.Record, space string, roster []string) {
	inst, ok := rec.Data().(dbo4meetingus.MeetingInstance)
	if !ok || len(roster) == 0 {
		return
	}
	m := inst.BaseMeeting()
	if len(m.ContactIDs) == 0 {
		m.ContactIDs = []string{"*"}
	}
	for _, id := range roster {
		m.AddSpaceContactID(dbmodels.NewSpaceItemID(coretypes.SpaceID(space), id))
	}
}

// rollover is the room an entry rolls over to a new epoch: its record, and
// the writes that close the previous epoch.
type rollover struct {
	room   *RoomRecord
	closes []record.Record
}

// createEpoch creates epoch 1 of a new room, or (with prior) the next epoch
// of an existing one (a rollover: a new provider room under a new name).
func (e *entry) createEpoch(ctx context.Context, tx dal.ReadwriteTransaction, st *step, v verdict, meetingRec record.Record,
	att *AttemptRecord, attRec record.Record, now time.Time, prior *rollover) error {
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
	epoch, created := 1, now
	if prior != nil {
		epoch, created = prior.room.CurrentEpoch+1, prior.room.CreatedAt
	}
	adm := e.newAdmission(v, epoch, now)
	meetingKey := meetingRec.Key().String()
	gate := &GateRecord{Epoch: epoch, MeetingKey: meetingKey, Product: string(e.loc.Product), SpaceID: string(e.loc.SpaceID),
		MeetingID: e.loc.MeetingID, OccurrenceRevision: v.sched.OccurrenceRevision, Account: cf.account, Mode: string(cf.mode),
		RoomName: name, State: GateOpen, OpensAt: v.sched.OpensAt, StartsAt: v.sched.StartsAt, EndsAt: v.sched.EndsAt,
		ClosesAt: closesAt(v.sched), MaxConnections: v.sched.MaxConnections, Provider: ProviderRecord{State: ProviderNone, UpdatedAt: now},
		Participants: []ParticipantEntry{}, Credentials: []CredentialEntry{}, Connections: []ConnectionEntry{},
		OpenAdmissions: []OpenAdmissionEntry{{AdmissionID: adm.ID, UserID: adm.UserID, Deadline: adm.Deadline}}, Seq: 1, CreatedAt: now}
	gate.event(EventOpened, "", "", now)
	*loc = LocatorRecord{Account: cf.account, Mode: string(cf.mode), RoomName: name, Product: string(e.loc.Product),
		SpaceID: string(e.loc.SpaceID), MeetingID: e.loc.MeetingID, Epoch: epoch, CreatedAt: now}
	room := &RoomRecord{Product: string(e.loc.Product), SpaceID: string(e.loc.SpaceID), MeetingID: e.loc.MeetingID,
		MeetingKey: meetingKey, CurrentEpoch: epoch, CreatedAt: created}
	if prior != nil {
		room.Stage = prior.room.Stage // a new epoch never erases the stage (sheet C)
	}
	var writes []record.Record
	if prior != nil {
		writes = prior.closes
	}
	nextDue := gate.dueAt(now, cf)
	if cf.products[e.loc.Product].TurnExpiry != nil && room.Stage != nil && room.Stage.Turn != nil {
		nextDue = earlierDue(nextDue, room.Stage.Turn.EndsAt)
	}
	writes = append(writes,
		record.NewRecordWithData(RoomKey(e.loc), room),
		record.NewRecordWithData(EpochKey(e.loc, epoch), gate),
		locRec,
		record.NewRecordWithData(AdmissionKey(e.loc, epoch, adm.ID), &adm),
		sweepRecord(e.loc, epoch, nextDue), // the lifecycle work queue (Tick)
	)
	if !meetingRec.Exists() {
		canonicalMeeting(meetingRec, string(e.loc.SpaceID), v.sched.RosterContactIDs)
		writes = append(writes, meetingRec) // the canonical meeting: identity and roster only, never sensitive state
	}
	if err := tx.SetMulti(ctx, writes); err != nil {
		return err
	}
	att.Epoch, att.AdmissionID = epoch, adm.ID
	st.epoch, st.adm, st.gate = epoch, adm, *gate
	return putAttempt(ctx, tx, att, attRec, AttemptReceived, "", now)
}

func (e *entry) joinEpoch(ctx context.Context, tx dal.ReadwriteTransaction, st *step, v verdict, room *RoomRecord,
	meetingRec record.Record, att *AttemptRecord, attRec record.Record, now time.Time) error {
	epoch := room.CurrentEpoch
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
	w := &gateWrite{gate: gate, rec: gateRec}
	w.tidy(now)
	var wait time.Duration
	pe, _ := gate.participant(e.req.UserID)
	var lazy []record.Record // a lifecycle transition this entry found due (F11)
	r, roll, due := e.s.joinVerdict(gate, epoch, v, e.req.UserID, now)
	var queued record.Record
	if roll != "" || due {
		var err error
		queued, err = e.s.prepareSweepTrigger(ctx, tx, e.loc, epoch, now)
		if err != nil {
			return err
		}
	}
	if roll != "" {
		// the occurrence moved or the provider room failed: the old epoch
		// closes and, outside the extension, this entry opens the next epoch
		// under a new room name
		if gate.beginClose(roll, now) {
			lazy = append(w.records(e.loc, now), queued)
		}
		if r == "" {
			return e.createEpoch(ctx, tx, st, v, meetingRec, att, attRec, now, &rollover{room: room, closes: lazy})
		}
		if r == c.ReasonProviderUnavailable {
			// review minor 5: the meeting cannot open again; an operator must look
			logus.Errorf(ctx, "meetingus room: MaxEpochs (%d) reached, the meeting refuses entry: session=%s epoch=%d", MaxEpochs, e.loc.MeetingID, epoch)
		}
	}
	if due {
		gate.beginClose(CloseEnded, now)
		lazy = append(w.records(e.loc, now), queued)
	}
	switch {
	case r != "":
	case gate.openOf(e.req.UserID) >= v.dec.MaxDevices+openAdmissionsSlack:
		r = c.ReasonTooManyDevices // one person cannot fill the gate with open admissions
	case gate.freeSlot(e.req.UserID, pe.Alias, v.dec.MaxDevices) == 0 && !gate.kindSwitch(e.req.UserID, v.dec.Kind):
		// every slot looks busy: a cached snapshot of the room decides at
		// once (refusals allocate nothing); otherwise run takes a readback
		if sn, ok := e.s.readbacks.cached(roomReadbackKey(e.loc, epoch), now, e.s.cf.readback); ok {
			if sc := gate.checkSlots(e.req.UserID, pe.Alias, v.dec.MaxDevices, sn, e.s.cf.freshness); sc.slot == 0 {
				var changed bool
				if r, wait, changed = e.noSlot(gate, pe.Alias, v.dec.MaxDevices, sc, sn, now); changed {
					lazy = append(lazy, w.records(e.loc, now)...) // the challenge is recorded with the refusal
				}
			}
		}
		st.checkSlots = r == ""
	}
	if r == "" && gate.entries()+1 > MaxGateEntries {
		r = c.ReasonRoomBusy
	}
	if r != "" {
		st.done, st.res, st.checkSlots = true, refused(r, time.Time{}), false
		st.res.RetryAfter = wait
		if err := tx.SetMulti(ctx, lazy); err != nil {
			return err
		}
		return putAttempt(ctx, tx, att, attRec, attemptStateFor(r), r, now)
	}
	st.checkPeers, st.alias = !now.Before(gate.EndsAt), pe.Alias
	*adm = e.newAdmission(v, epoch, now)
	gate.OpenAdmissions = append(gate.OpenAdmissions, OpenAdmissionEntry{AdmissionID: adm.ID, UserID: adm.UserID, Deadline: adm.Deadline})
	if err := tx.SetMulti(ctx, append(w.records(e.loc, now), admRec)); err != nil {
		return err
	}
	att.Epoch, att.AdmissionID = epoch, adm.ID
	st.adm, st.gate = *adm, *gate
	return putAttempt(ctx, tx, att, attRec, AttemptReceived, "", now)
}

// onSnapshot checks the slots against this entry's snapshot (none: nothing free).
func (e *entry) onSnapshot(g *GateRecord, alias string, maxDevices int) slotCheck {
	if e.snap == nil {
		return slotCheck{}
	}
	return g.checkSlots(e.req.UserID, alias, maxDevices, *e.snap, e.s.cf.freshness)
}

// noSlot is the refusal when the snapshot frees no slot (ruling R2-M2 and
// the interim ruling on review 2 Q1, anchored per review 3 D1): the policy
// too_many_devices only when it shows every slot connected AND each is
// confirmed: an open connection marker, or a listing in a readback taken at
// least PresenceDepartureLag after the person's device challenge (their
// first checking_devices of this attempt sequence, recorded on the gate:
// it reports whether it changed the gate; too_many_devices closes the
// challenge). A listing whose session has a recorded leave
// never confirms. Otherwise the retryable checking_devices, never longer
// than the lag. The newest device never displaces one.
func (e *entry) noSlot(g *GateRecord, alias string, maxDevices int, sc slotCheck, sn presenceSnapshot, now time.Time) (r c.Reason, wait time.Duration, challenged bool) {
	if !sc.allShown {
		return c.ReasonCheckingDevices, retryAfter(sc, sn, e.s.cf.readback, now), false
	}
	ch := g.challenge(e.req.UserID, now)
	start := now
	if ch != nil {
		start = ch.At
	}
	var until time.Time // when the last unconfirmed slot can be confirmed
	for slot := 1; slot <= maxDevices; slot++ {
		at := start.Add(PresenceDepartureLag)
		switch g.proofOf(alias, slot, sn) {
		case proofOpen:
			continue
		case proofNone:
			at = sn.At.Add(PresenceDepartureLag) // a departed listing ages out within the lag
		}
		if at.After(sn.At) && at.After(until) {
			until = at
		}
	}
	if until.IsZero() {
		// the policy answer ends the attempt sequence: the next attempt
		// opens a new challenge, so an old one never confirms a device
		// that left after it
		return c.ReasonTooManyDevices, 0, g.clearChallenge(e.req.UserID)
	}
	if ch == nil {
		g.challengeAt(e.req.UserID, now)
		challenged = true
	}
	at := sn.At.Add(e.s.cf.readback) // a readback newer than this one decides
	if until.After(at) {
		at = until
	}
	return c.ReasonCheckingDevices, min(ceilSecond(at.Sub(now)), PresenceDepartureLag), challenged
}

// recheck is the common fence of tx2 and tx3 against what tx1 bound. During
// the extension only a reconnect (a snapshot showed another participant)
// passes.
func (e *entry) recheck(v verdict, adm *AdmissionRecord, gate *GateRecord, now time.Time) c.Reason {
	if r := recheck(v, adm, gate, now, e.reconnect); r != "" {
		return r
	}
	if v.turn.PromptID != e.turnPromptID {
		return c.ReasonTurnRequired
	}
	if gate.Account != e.s.cf.account || gate.Mode != string(e.s.cf.mode) {
		// a token from this account cannot open a room of another (review 2
		// minor 4); the sweep logs and counts the mismatch
		return c.ReasonProviderUnavailable
	}
	return ""
}

func recheck(v verdict, adm *AdmissionRecord, gate *GateRecord, now time.Time, reconnect bool) c.Reason {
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
		return gate.closedRefusal()
	case !now.Before(gate.ClosesAt), !now.Before(gate.EndsAt) && !reconnect:
		return c.ReasonEnded
	case gate.Provider.State != ProviderReady:
		return c.ReasonProviderUnavailable
	}
	return ""
}

// tokenCap is the latest instant a token may expire at: the earliest decision
// validity (already capped at a verified speaker turn) and the room's close.
// The original admission ceiling never grows for a replacement turn.
// The reason names what binds: ended when the
// cap reaches the edge (the scheduled end, during the extension the close;
// see shortHorizon), else decision_expired.
func tokenCap(adm *AdmissionRecord, v verdict, gate *GateRecord, now time.Time) (time.Time, c.Reason) {
	at, _ := earliest(adm.DecisionValidUntil, v.dec.ValidUntil, gate.ClosesAt)
	if at.Equal(v.turn.EndsAt) {
		return at, c.ReasonTurnRequired
	}
	edge := gate.EndsAt
	if !now.Before(edge) {
		edge = gate.ClosesAt
	}
	if !at.Before(edge) {
		return at, c.ReasonEnded
	}
	return at, c.ReasonDecisionExpired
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

// aliasFor is the user's alias in this epoch: stored on first admission, else
// HMAC(alias key, room name, epoch:user) (see README decision 20).
func (e *entry) aliasFor(gate *GateRecord) (string, error) {
	if pe, ok := gate.participant(e.req.UserID); ok {
		return pe.Alias, nil
	}
	a, err := p.NewAlias(e.s.cf.aliasKey, gate.RoomName, strconv.Itoa(gate.Epoch)+":"+e.req.UserID)
	if err != nil || gate.aliasTaken(a.String(), e.req.UserID) {
		return "", errStorage
	}
	return a.String(), nil
}

// ownedTx reads the attempt, re-authorises and reads the admission and gate:
// the common start of tx2, tx3 and abandon. done means report and stop.
func (e *entry) ownedTx(ctx context.Context, tx dal.ReadwriteTransaction, epoch int, authorize bool, now time.Time) (
	o owned, st step, err error) {
	if o.att, o.attRec, err = e.readAttempt(ctx, tx); err != nil {
		return o, st, err
	}
	if st, err = e.settled(ctx, tx, o.att); err != nil || st.done {
		return o, st, err
	}
	if authorize {
		if o.v, err = e.s.authorize(ctx, tx, e.b, e.req.UserID, e.loc, now, 0); err != nil {
			return o, st, err
		}
	}
	var recs []record.Record
	if o.adm, o.gate, recs, err = e.readAdmission(ctx, tx, epoch); err != nil {
		return o, st, err
	}
	if authorize {
		// revoked (C3) since tx1: refused with the revocation's reason; a
		// minted token is never revealed, and the sweep bans the person
		var r c.Reason
		if r, err = revocation(ctx, tx, e.loc, e.req.UserID); err != nil {
			return o, st, err
		}
		if r != "" && o.v.reason == "" {
			o.v.reason = r
		}
	}
	o.admRec, o.w = recs[0], &gateWrite{gate: o.gate, rec: recs[1]}
	return o, st, nil
}

type owned struct {
	att    *AttemptRecord
	attRec record.Record
	v      verdict
	adm    *AdmissionRecord
	admRec record.Record
	gate   *GateRecord
	w      *gateWrite
}

// tx2: re-authorise in the same transaction, then allocate the device slot
// and the credential ledger entry on the gate.
func (e *entry) tx2(ctx context.Context, epoch int) (st step, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := e.s.now()
		o, s, err := e.ownedTx(ctx, tx, epoch, true, now)
		st = s
		st.epoch = epoch
		if err != nil || st.done {
			return err
		}
		adm, gate, v := o.adm, o.gate, o.v
		if adm.State != AdmissionPending {
			st.done, st.res = true, progress(*adm)
			return nil
		}
		o.w.tidy(now)
		r := v.reason
		if r == "" {
			r = e.recheck(v, adm, gate, now)
		}
		var alias string
		var slot int
		var wait time.Duration
		supersede, replaces := false, false
		if r == "" {
			if alias, err = e.aliasFor(gate); err != nil {
				return err
			}
			maxDevices := min(adm.MaxDevices, v.dec.MaxDevices)
			if replaces = gate.kindSwitch(e.req.UserID, adm.Kind); replaces {
				// a kind switch takes the person's one slot at once; its
				// reveal supersedes the person's other credentials (Replaces)
				slot = 1
			} else if slot = gate.freeSlot(e.req.UserID, alias, maxDevices); slot == 0 {
				switch sc := e.onSnapshot(gate, alias, maxDevices); {
				case e.snap == nil:
					r, wait = c.ReasonCheckingDevices, time.Second // a slot was taken since tx1: retry decides it
				case sc.slot > 0:
					// one readback left the slot out: allocate, never retire (R2-M1 (a))
					slot, supersede = sc.slot, true
				default:
					r, wait, _ = e.noSlot(gate, alias, maxDevices, sc, *e.snap, now) // tx2 writes the gate either way
				}
			}
		}
		nb := wholeSecond(now)
		planned := nb.Add(e.s.cf.lifetime)
		if r == "" {
			if limit, why := tokenCap(adm, v, gate, now); limit.Before(planned) {
				planned = wholeSecond(limit) // never after the cap (truncated down)
				if planned.Sub(now) < MinTokenRemaining {
					r = why
				}
			}
		}
		if _, known := gate.participant(e.req.UserID); r == "" && gate.entries()+1+btoi(!known)-btoi(gate.hasOpen(adm.ID)) > MaxGateEntries {
			r = c.ReasonRoomBusy
		}
		e.pinAgenda(gate) // the requester was admitted by tx1 (R3-m3); the gate is written either way
		if r != "" {
			settle(adm, gate, r, false, now)
			st.done, st.res = true, refused(r, time.Time{})
			st.res.RetryAfter = wait
			if err := tx.SetMulti(ctx, append(o.w.records(e.loc, now), o.admRec)); err != nil {
				return err
			}
			return putAttempt(ctx, tx, o.att, o.attRec, attemptStateFor(r), r, now)
		}
		var docRec record.Record
		if supersede {
			// the superseded credentials stay unretired (the recording safety
			// set); the document remembers which devices they were
			doc, rec, err := readConnections(ctx, tx, e.loc, epoch, alias)
			if err != nil {
				return err
			}
			doc.keepHistory(func() {
				doc.prune(gate, e.req.UserID) // retired ones go before the cap is applied (R3-m2)
				doc.addSupersession(Supersession{Slot: slot, At: e.snap.At, Through: e.snap.At.Add(-e.s.cf.freshness)})
			})
			gate.supersede(e.req.UserID, slot, e.snap.At)
			docRec = rec
		}
		gate.clearChallenge(e.req.UserID) // admitted: the device check is over
		adm.State, adm.Alias, adm.Slot, adm.NotBefore, adm.PlannedExpiry = AdmissionMinting, alias, slot, nb, planned
		adm.DecisionID, adm.DecisionValidUntil, adm.UpdatedAt = v.dec.DecisionID, earlier(adm.DecisionValidUntil, v.dec.ValidUntil), now
		adm.MaxDevices = min(adm.MaxDevices, v.dec.MaxDevices)
		gate.removeOpen(adm.ID)
		if _, ok := gate.participant(e.req.UserID); !ok {
			gate.Participants = append(gate.Participants, ParticipantEntry{UserID: e.req.UserID, Alias: alias, ContactID: adm.ContactID,
				Kind: string(adm.Kind), FirstAdmissionID: adm.ID, Pending: true})
		}
		gate.Credentials = append(gate.Credentials, CredentialEntry{AdmissionID: adm.ID, UserID: e.req.UserID, Alias: alias, Slot: slot,
			PlannedAt: now, PlannedExpiry: adm.PlannedExpiry, ViewOnly: adm.Kind.ViewOnly(), Replaces: replaces})
		recs := append(o.w.records(e.loc, now), o.admRec)
		if docRec != nil {
			recs = append(recs, docRec)
		}
		st.adm, st.gate = *adm, *gate
		return tx.SetMulti(ctx, recs)
	})
	return st, err
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// tx3: re-authorise in the same transaction and reveal only if nothing that
// tx1/tx2 bound has changed. It records the provider-issued expiry on the
// credential ledger entry whatever it decides: a credential that is not
// revealed stays counted until it is retired.
func (e *entry) tx3(ctx context.Context, epoch int, issued time.Time) (st step, err error) {
	err = e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := e.s.now()
		o, s, err := e.ownedTx(ctx, tx, epoch, true, now)
		st = s
		st.epoch = epoch
		if err != nil || st.done {
			return err
		}
		adm, gate, v := o.adm, o.gate, o.v
		if adm.State != AdmissionMinting {
			st.done, st.res = true, progress(*adm)
			return nil
		}
		r := v.reason
		if r == "" {
			r = e.recheck(v, adm, gate, now)
		}
		i := gate.credentialOf(adm.ID)
		if r == "" && (i < 0 || gate.Credentials[i].RetiredAt != nil) {
			r = c.ReasonStorageUnavailable
		}
		if r == "" && gate.Credentials[i].SupersededAt != nil {
			r = c.ReasonCheckingDevices // a newer admission of the person took the slot since tx2: never revealed
		}
		if i >= 0 && !issued.IsZero() {
			at := issued
			gate.Credentials[i].ActualExpiry = &at
		}
		limit, why := tokenCap(adm, v, gate, now)
		if r == "" && issued.After(limit) {
			r = why // the provider issued past the decision validity or the room close
		}
		switch {
		case r != "":
		case issued.IsZero():
			r = c.ReasonProviderUnavailable // the issued expiry is unknown: never revealed
		case issued.Sub(now) < MinTokenRemaining && why == c.ReasonEnded && !issued.Before(wholeSecond(limit)):
			r = c.ReasonEnded // as long as the edge allowed: the final seconds (short horizon), not the provider's fault
		case issued.Sub(now) < MinTokenRemaining:
			r = c.ReasonTokenTooShort
		case !gate.Credentials[i].Replaces && gate.activeOfPolarity(e.req.UserID, adm.Kind.ViewOnly()) > min(adm.MaxDevices, v.dec.MaxDevices):
			// the device limit was lowered after tx2 (the other polarity's
			// credentials, and every other one for a kind switch, are
			// replaced on reveal: see GateRecord.reveal)
			r = c.ReasonTooManyDevices
		}
		writes := o.w.records(e.loc, now)
		if r != "" {
			adm.State, adm.Reason, adm.UpdatedAt = admissionStateFor(r), r, now
			st.done, st.res = true, refused(r, time.Time{})
			if err := tx.SetMulti(ctx, append(writes, o.admRec)); err != nil {
				return err
			}
			return putAttempt(ctx, tx, o.att, o.attRec, attemptStateFor(r), r, now)
		}
		adm.State, adm.ActualExpiry, adm.UpdatedAt = AdmissionMinted, &issued, now
		gate.reveal(gate.Credentials[i], adm.Kind, now) // only a revealed credential changes the person's kind or devices
		st.res = EnterResult{Outcome: OutcomeAdmitted, Attempt: AttemptAdmitted, Admission: AdmissionMinted, RoomURL: gate.Provider.URL,
			CredentialExpiresAt: issued, OpensAt: gate.OpensAt, StartsAt: gate.StartsAt, ClosesAt: gate.ClosesAt}
		if err := tx.SetMulti(ctx, append(writes, o.admRec)); err != nil {
			return err
		}
		return putAttempt(ctx, tx, o.att, o.attRec, AttemptAdmitted, "", now)
	})
	return st, err
}

// abandonRetry abandons with checking_devices and the wait it asks for.
func (e *entry) abandonRetry(ctx context.Context, epoch int, wait time.Duration) EnterResult {
	res := e.abandon(ctx, epoch, c.ReasonCheckingDevices, false)
	if res.Reason == c.ReasonCheckingDevices {
		res.RetryAfter = wait
	}
	return res
}

// abandon settles an unfinished admission after a failed step, in its own
// transaction, and records the refusal on the attempt (unless it is settled).
func (e *entry) abandon(ctx context.Context, epoch int, r c.Reason, notIssued bool) EnterResult {
	ctx, cancel := e.s.fresh(ctx)
	defer cancel()
	res := refused(r, time.Time{})
	if err := e.s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := e.s.now()
		res = refused(r, time.Time{})
		o, st, err := e.ownedTx(ctx, tx, epoch, false, now)
		if err != nil || st.done {
			if st.done {
				res = st.res
			}
			return err
		}
		writes := []record.Record{}
		if o.adm.State == AdmissionPending || o.adm.State == AdmissionMinting {
			settle(o.adm, o.gate, r, notIssued, now)
			writes = append(o.w.records(e.loc, now), o.admRec)
		}
		if err := tx.SetMulti(ctx, writes); err != nil {
			return err
		}
		return putAttempt(ctx, tx, o.att, o.attRec, attemptStateFor(r), r, now)
	}); err != nil {
		logus.Errorf(ctx, "meetingus room: abandoned admission not recorded: session=%s attempt=%s reason=%s", e.loc.MeetingID, e.id, r)
	}
	return res
}

func (e *entry) canonicalRecord() (record.Record, error) {
	if e.b.ExistingSubject != nil {
		key, err := e.b.ExistingSubject(e.loc)
		if err != nil || key == nil {
			return nil, ErrInvalidRequest
		}
		return record.NewRecordWithData(key, &struct{}{}), nil
	}
	key := dbo4meetingus.NewMeetingKey(e.loc.SpaceID, e.b.Meetings.ExtensionID(), e.loc.MeetingID)
	return record.NewRecordWithData(key, e.b.Meetings.NewRecordData()), nil
}
