package roomconsent4meetingus

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// Choice is a viewer's answer.
type Choice string

// Choices.
const (
	YesSeries      Choice = "yes_series"
	YesCall        Choice = "yes_call"
	NoSeries       Choice = "no_series"
	NoCall         Choice = "no_call"
	WithdrawSeries Choice = "withdraw_series"
	WithdrawCall   Choice = "withdraw_call"
)

func (ch Choice) yes() bool { return ch == YesSeries || ch == YesCall }

func (ch Choice) valid() bool {
	switch ch {
	case YesSeries, YesCall, NoSeries, NoCall, WithdrawSeries, WithdrawCall:
		return true
	}
	return false
}

// AnswerRequest is a viewer's answer. RequestID is the open request's id (a
// yes needs it; a refusal or a withdrawal does not). The five disclosure
// fields are the disclosure the viewer was shown; BasedOnSeq is the view's
// basedOnSeq; OccurrenceID, OccurrenceRevision and OccurrenceStart echo the
// view's occurrence (a yes_call needs them: it is bound to the call the
// viewer saw).
type AnswerRequest struct {
	UserID string
	room4meetingus.Location
	RequestID          string
	Choice             Choice
	WordingID          string
	Locale             string
	Version            int
	Hash               string
	Kind               string
	BasedOnSeq         int
	OccurrenceID       string
	OccurrenceRevision string
	OccurrenceStart    string
}

// AnswerResult is the outcome and the viewer's fresh view. RecordedAs is
// set when the room recorded a wider refusal or withdrawal than asked (a
// call "no" without a known call is a series "no"); Mismatch when a refusal
// or withdrawal was accepted against a disclosure that is not the current
// one (it is stored with what the client sent).
type AnswerResult struct {
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
	RecordedAs Choice `json:"recordedAs,omitempty"`
	Mismatch   bool   `json:"mismatch,omitempty"`
	View       View   `json:"view"`
}

func (r AnswerRequest) check() bool {
	return room4meetingus.ValidID(r.UserID) && validLocation(r.Location) && r.Choice.valid() &&
		(r.RequestID == "" && !r.Choice.yes() || room4meetingus.ValidRequestID(r.RequestID)) &&
		len(r.WordingID) <= 64 && len(r.Locale) <= 35 && len(r.Hash) <= 128 && len(r.Kind) <= 16 &&
		len(r.OccurrenceID) <= 128 && len(r.OccurrenceRevision) <= maxRevisionLen && len(r.OccurrenceStart) <= 40 &&
		r.Version >= 0 && r.Version <= maxVersion && r.BasedOnSeq >= 0 && r.BasedOnSeq <= maxBasedOn
}

// clientRef is what the client sent.
func (r AnswerRequest) clientRef() *consentstore4meetingus.ClientRef {
	return &consentstore4meetingus.ClientRef{WordingID: r.WordingID, Locale: r.Locale, Version: r.Version, Hash: r.Hash, Kind: r.Kind}
}

// commandID is the idempotency key of an answer: the same body replays.
func (r AnswerRequest) commandID(prefix string, extra ...string) string {
	parts := append([]string{string(r.Product), string(r.SpaceID), r.MeetingID, r.UserID, r.RequestID, string(r.Choice), r.WordingID, r.Locale,
		strconv.Itoa(r.Version), r.Hash, r.Kind, strconv.Itoa(r.BasedOnSeq), r.OccurrenceID, r.OccurrenceRevision, r.OccurrenceStart}, extra...)
	return prefix + digest(parts...)[:40]
}

// decision is what an answer transaction decided.
type decision struct {
	reason     string
	replayed   bool
	recordedAs Choice
	mismatch   bool
}

// Answer records a viewer's answer.
//
// A yes is strict and rate-limited: an open request (RequestID), all five
// disclosure fields equal to that request's disclosure in that locale (else
// stale_disclosure with the current one), BasedOnSeq equal to the viewer's
// consent state (else state_changed: a withdrawal it did not see always
// wins), for yes_call the call as the viewer saw it (else state_changed),
// and yes_series only to a series request. A refusal or a withdrawal is
// never rate-limited and is always accepted (whatever disclosure the client
// sent, with mismatch; even when the disclosure source is down), retried on
// contention; one that changes nothing in force for its scope appends
// nothing (replayed; PR 81 round 2 M3). Every answer reads the person's
// stream summary only, never the whole stream. If a reduction cannot be
// stored the error is a *NotPersistedError (it wraps
// consent4meetingus.ErrBlockingNotPersisted): retry with the same body;
// Held says the room holds it meanwhile (see "Obligations of the recording
// interlock" in the README: a not_persisted answer of a connected person
// stops their recording).
func (s *Service) Answer(ctx context.Context, req AnswerRequest) (AnswerResult, error) {
	if !req.check() {
		return AnswerResult{}, room4meetingus.ErrInvalidRequest
	}
	if req.Choice.yes() {
		if err := s.room.LimitUser(ctx, room4meetingus.OpConsentAnswer, req.UserID); err != nil {
			return AnswerResult{}, err
		}
	}
	b, ok := s.binding(req.Location)
	if !ok {
		return AnswerResult{Outcome: OutcomeRefused, Reason: string(c.ReasonNotFound), View: reasonView(string(c.ReasonNotFound))}, nil
	}
	d, err := s.answer(ctx, b, req)
	switch {
	case errors.Is(err, errNotMember):
		return AnswerResult{Outcome: OutcomeRefused, Reason: string(c.ReasonNotFound), View: reasonView(string(c.ReasonNotFound))}, nil
	case err != nil:
		return AnswerResult{}, err
	}
	v, err := s.fresh(ctx, req.Location, req.UserID, req.Locale)
	if err != nil {
		return AnswerResult{}, err
	}
	out := AnswerResult{Outcome: OutcomeRecorded, RecordedAs: d.recordedAs, Mismatch: d.mismatch, View: v}
	switch {
	case d.reason != "":
		out = AnswerResult{Outcome: OutcomeRefused, Reason: d.reason, View: v}
	case d.replayed:
		out.Outcome = OutcomeReplayed
	}
	return out, nil
}

// answer runs the answer transaction (a blocking answer up to
// MaxBlockingAttempts times, then held).
func (s *Service) answer(ctx context.Context, b room4meetingus.ProductBinding, req AnswerRequest) (decision, error) {
	blocking := !req.Choice.yes()
	attempts := 1
	if blocking {
		attempts = consent.MaxBlockingAttempts
	}
	var d decision
	var err error
	var seen attempt
	for range attempts {
		err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			d, err = s.answerInTx(ctx, tx, b, req, &seen)
			return err
		})
		if err == nil || errors.Is(err, errNotMember) {
			return d, err
		}
	}
	if !blocking {
		return decision{}, unavailable(err)
	}
	id := holdID(req)
	herr := s.hold(ctx, req, id, seen)
	// the log names the command, never the person (PR 81 m3)
	logus.Errorf(ctx, "roomconsent4meetingus: reduction %s could not be stored (held: %v): %s; hold: %s", digest(id)[:16], herr == nil,
		redact(err, req.UserID), redact(herr, req.UserID))
	return decision{}, &NotPersistedError{Held: herr == nil, Err: err}
}

// redact is err's text without the person's id (a store error names its
// stream key, the user included).
func redact(err error, userID string) string {
	if err == nil {
		return "none"
	}
	return strings.ReplaceAll(err.Error(), userID, "<user>")
}

// holdID is the command id a held reduction is stored under (never the
// direct path's: a held event carries no client disclosure).
func holdID(req AnswerRequest) string { return req.commandID("h:") }

func (s *Service) answerInTx(ctx context.Context, tx dal.ReadwriteTransaction, b room4meetingus.ProductBinding, req AnswerRequest,
	seen *attempt) (decision, error) {
	now := s.room.Now()
	rw := consentstore4meetingus.On(tx)
	st := &state{rw: rw}
	err := s.readInto(ctx, tx, b, req.Location, req.UserID, now, st)
	if st.series != "" && !st.badKey {
		seen.series = st.series
	}
	if err != nil {
		return decision{}, err
	}
	if st.badKey {
		if req.Choice.yes() {
			return decision{reason: ReasonConsentUnavailable}, nil
		}
		return decision{}, ErrInvalidSeries // held: consent is unavailable for the series anyway
	}
	resolved := false
	if st.hold.unresolved(req.MeetingID) {
		st.hold, resolved = s.resolveUnknown(ctx, tx, b, req.Location, st.hold)
	}
	user := consent.UserID(req.UserID)
	run := func(w *writer) (decision, heldOutcome, error) {
		h, err := w.held(st, false, now)
		if err != nil {
			return decision{}, h, err
		}
		var d decision
		if req.Choice.yes() {
			d, err = decideYes(st, w, req, now)
		} else {
			d, err = decideBlocking(st, w, req, now)
		}
		return d, h, err
	}
	w := newWriter(st.own, user, st.own.Closed())
	d, h, err := run(w)
	if err == nil && w.full() {
		// a new generation: nothing earlier is in force (PR 81 round 2 M3)
		w = newWriter(st.own, user, true)
		d, h, err = run(w)
	}
	if err != nil {
		return decision{}, err
	}
	if len(w.out) > 0 {
		if err = w.store(ctx, rw, st.key, now); err != nil {
			return decision{}, err
		}
	}
	var writes []record.Record
	for i := range h.audits {
		a := &h.audits[i]
		writes = append(writes, record.NewRecordWithData(HoldAuditKey(req.Location, req.UserID, a.Entry.CommandID), a))
	}
	rewrite := h.stored > 0 || resolved
	if rewrite && len(h.remaining) > 0 {
		writes = append(writes, record.NewRecordWithData(HoldKey(req.Location, req.UserID),
			&HoldRecord{Product: st.hold.Product, UserID: st.hold.UserID, Entries: h.remaining}))
	}
	if len(writes) > 0 {
		if err := tx.SetMulti(ctx, writes); err != nil {
			return decision{}, err
		}
	}
	if rewrite && len(h.remaining) == 0 {
		return d, tx.Delete(ctx, HoldKey(req.Location, req.UserID))
	}
	return d, nil
}

// blockingCommand is the domain command of a refusal or withdrawal answer.
func blockingCommand(st *state, req AnswerRequest, now time.Time) consent.Command {
	return reductionCommand(req.commandID("n:"), req.Choice, consent.UserID(req.UserID), st.occ, now,
		consent.Disclosure{Version: req.Version, Hash: req.Hash, Kind: consent.Kind(req.Kind)})
}

// widened is what e records when it differs from the choice asked for.
func widened(e consent.Event, ch Choice) Choice {
	if rec := recordedAs(e); rec != ch {
		return rec
	}
	return ""
}

// highest is the highest disclosure version the room issued to a stream
// (asks, supersedes and yeses, as consent4meetingus counts it; a refusal
// stores what a client sent and never counts).
func highest(evs []consent.Event) int {
	h := 0
	for _, e := range evs {
		if e.Type == consent.EventAsked || e.Type == consent.EventSuperseded || e.Type == consent.EventAnswered && e.Answer == consent.AnswerYes {
			h = max(h, e.Disclosure.Version)
		}
	}
	return h
}

// decideYes decides a yes through w (the viewer's stream summary with
// their held reductions applied).
func decideYes(st *state, w *writer, req AnswerRequest, now time.Time) (decision, error) {
	yesID := req.commandID("y:")
	cur := st.cur
	// the same yes is known by its id, or (stored under a suffixed id) as
	// the stream's last yes
	last := w.lastYes != nil && (w.lastYes.CommandID == yesID || strings.HasPrefix(w.lastYes.CommandID, yesID+":"))
	if _, ok := w.seen(yesID); ok || last {
		// the same yes again is a replay only while it is in force; else it
		// is decided afresh (after a withdrawal or a new wording its view is
		// stale: it is refused, never stored again; PR 81 m1)
		if cur != nil && consent.EffectiveAny(w.base, w.user, st.occ, cur.all(), now).Consented {
			return decision{replayed: true}, nil
		}
	}
	yesID = w.unique(yesID)
	if cur == nil || highest(w.base) > cur.version || req.Choice == YesCall && !cur.callable() {
		return decision{reason: ReasonConsentUnavailable}, nil // no call prompt without the call's revision (A5)
	}
	occ := st.occurrence()
	if req.Choice == YesCall && (req.OccurrenceID != occ.ID || req.OccurrenceRevision != occ.Revision || req.OccurrenceStart != occ.startString()) {
		return decision{reason: ReasonStateChanged}, nil // the call moved since the view (B1)
	}
	locale, ok := NormalizeLocale(req.Locale)
	if _, has := cur.byLocale[locale]; !ok || !has {
		return decision{reason: ReasonWordingUnsupported}, nil
	}
	ask := st.reqs.byID(req.RequestID, req.MeetingID, occ, now)
	disc := cur.disclosure(locale, ask != nil && ask.Scope == ScopeCall)
	hashOK := req.Hash == disc.Hash || ask == nil && cur.callable() && req.Hash == cur.disclosure(locale, true).Hash
	if req.WordingID != cur.wordingID || req.Locale != locale || req.Version != cur.version || !hashOK || req.Kind != string(cur.kind) {
		return decision{reason: ReasonStaleDisclosure}, nil
	}
	switch {
	case ask == nil:
		return decision{reason: ReasonNoRequest}, nil
	case req.Choice == YesSeries && ask.Scope == ScopeCall:
		return decision{reason: ReasonScopeNotOffered}, nil
	case req.BasedOnSeq != basedOn(st):
		return decision{reason: ReasonStateChanged}, nil
	}
	user := consent.UserID(req.UserID)
	askScope := consent.Scope{Kind: consent.ScopeSeries, Occurrence: st.occ.ID}
	if ask.Scope == ScopeCall {
		askScope.Kind = consent.ScopeCall
	}
	askCmd := consent.Command{ID: "a:" + digest(yesID)[:40], Type: consent.CmdAsk, User: user, Scope: askScope, Disclosure: disc,
		OccurrenceStart: st.occ.Start, At: now, Cause: consent.Cause{Kind: consent.CauseUser, By: consent.UserID(ask.AskedBy)}}
	yesCmd := consent.Command{ID: yesID, Type: consent.CmdAnswer, User: user, Answer: consent.AnswerYes, Scope: consent.Scope{Kind: consent.ScopeSeries},
		Disclosure: disc, At: now, Cause: consent.Cause{Kind: consent.CauseUser, By: user}}
	if req.Choice == YesCall {
		yesCmd.Scope, yesCmd.OccurrenceStart = consent.Scope{Kind: consent.ScopeCall, Occurrence: st.occ.ID}, st.occ.Start
	}
	askedAt := ask.AskedAt
	annex := consentstore4meetingus.Annex{WordingID: cur.wordingID, Locale: locale, Facts: cur.facts, RequestID: ask.ID, AskedAt: &askedAt}
	yesAnnex := annex
	yesAnnex.Choice, yesAnnex.AskedAt = string(req.Choice), nil
	for i, cmd := range []consent.Command{askCmd, yesCmd} {
		if _, _, err := w.apply(cmd, []consentstore4meetingus.Annex{annex, yesAnnex}[i]); err != nil {
			return decision{}, fmt.Errorf("%s: %w", cmd.Type, err)
		}
	}
	return decision{}, nil
}

// recordedAs is the choice an event records.
func recordedAs(e consent.Event) Choice {
	switch {
	case e.Type == consent.EventWithdrawn && e.Scope.Kind == consent.ScopeCall:
		return WithdrawCall
	case e.Type == consent.EventWithdrawn:
		return WithdrawSeries
	case e.Scope.Kind == consent.ScopeCall:
		return NoCall
	}
	return NoSeries
}

// decideBlocking decides a refusal or withdrawal through w (the viewer's
// stream summary with their held reductions applied). One that changes
// nothing in force for its scope appends nothing (PR 81 round 2 M3).
func decideBlocking(st *state, w *writer, req AnswerRequest, now time.Time) (decision, error) {
	cmd := blockingCommand(st, req, now)
	seriesLevel := req.Choice == NoSeries || req.Choice == WithdrawSeries
	if w.inForce(seriesLevel, st.occ.ID) {
		return decision{replayed: true}, nil
	}
	cmd.ID = w.unique(cmd.ID)
	mismatch := st.cur == nil
	if !mismatch {
		locale, _ := NormalizeLocale(req.Locale)
		_, has := st.cur.byLocale[locale]
		mismatch = !has || req.WordingID != st.cur.wordingID || req.Locale != locale || req.Version != st.cur.version ||
			req.Hash != st.cur.byLocale[locale] && (!st.cur.callable() || req.Hash != st.cur.call[locale]) || req.Kind != string(st.cur.kind)
	}
	annex := consentstore4meetingus.Annex{RequestID: req.RequestID, Choice: string(req.Choice), Mismatch: mismatch}
	if st.cur != nil {
		annex.WordingID, annex.Facts = st.cur.wordingID, st.cur.facts
	}
	if mismatch {
		annex.Client = req.clientRef()
	}
	e, _, err := w.apply(cmd, annex)
	if err != nil {
		return decision{}, fmt.Errorf("%s: %w", req.Choice, err)
	}
	d := decision{mismatch: mismatch, recordedAs: widened(e, req.Choice)}
	w.annexes[len(w.annexes)-1].RecordedAs = string(d.recordedAs)
	return d, nil
}
