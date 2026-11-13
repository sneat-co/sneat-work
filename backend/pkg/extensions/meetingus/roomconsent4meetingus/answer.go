package roomconsent4meetingus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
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
// basedOnSeq; OccurrenceID and OccurrenceStart echo the view's occurrence
// (a yes_call needs them: it is bound to the call the viewer saw).
type AnswerRequest struct {
	UserID string
	room4meetingus.Location
	RequestID       string
	Choice          Choice
	WordingID       string
	Locale          string
	Version         int
	Hash            string
	Kind            string
	BasedOnSeq      int
	OccurrenceID    string
	OccurrenceStart string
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
	return room4meetingus.ValidID(r.UserID) && r.Valid() && r.Choice.valid() &&
		(r.RequestID == "" && !r.Choice.yes() || room4meetingus.ValidRequestID(r.RequestID)) &&
		len(r.WordingID) <= 64 && len(r.Locale) <= 35 && len(r.Hash) <= 128 && len(r.Kind) <= 16 &&
		len(r.OccurrenceID) <= 128 && len(r.OccurrenceStart) <= 40 &&
		r.Version >= 0 && r.Version <= maxVersion && r.BasedOnSeq >= 0 && r.BasedOnSeq <= consentstore4meetingus.HardMaxEvents
}

// clientRef is what the client sent.
func (r AnswerRequest) clientRef() *consentstore4meetingus.ClientRef {
	return &consentstore4meetingus.ClientRef{WordingID: r.WordingID, Locale: r.Locale, Version: r.Version, Hash: r.Hash, Kind: r.Kind}
}

// commandID is the idempotency key of an answer: the same body replays.
func (r AnswerRequest) commandID(prefix string, extra ...string) string {
	parts := append([]string{string(r.Product), string(r.SpaceID), r.MeetingID, r.UserID, r.RequestID, string(r.Choice), r.WordingID, r.Locale,
		strconv.Itoa(r.Version), r.Hash, r.Kind, strconv.Itoa(r.BasedOnSeq), r.OccurrenceID, r.OccurrenceStart}, extra...)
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
// contention; the same reduction as the stream's latest event is a cheap
// replay. If it cannot be stored the error is a *NotPersistedError (it
// wraps consent4meetingus.ErrBlockingNotPersisted): retry with the same
// body; Held says the room holds it meanwhile.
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
	for range attempts {
		err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			d, err = s.answerInTx(ctx, tx, b, req)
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
	herr := s.hold(ctx, req, id)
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

func (s *Service) answerInTx(ctx context.Context, tx dal.ReadwriteTransaction, b room4meetingus.ProductBinding, req AnswerRequest) (decision, error) {
	now := s.room.Now()
	rw := consentstore4meetingus.On(tx)
	st, err := s.read(ctx, tx, rw, b, req.Location, req.UserID, now)
	if err != nil {
		return decision{}, err
	}
	if st.badKey {
		if req.Choice.yes() {
			return decision{reason: ReasonConsentUnavailable}, nil
		}
		return decision{}, ErrInvalidSeries // held: consent is unavailable for the series anyway
	}
	if !req.Choice.yes() && len(st.hold.Entries) == 0 && sameReduction(st.own.Last, blockingCommand(st, req, now)) {
		// the identical reduction is already the latest event: nothing to
		// store, and nothing more to read (PR 81 M1)
		return decision{replayed: true, recordedAs: widened(*st.own.Last, req.Choice)}, nil
	}
	if err = st.loadFull(ctx); err != nil {
		return decision{}, err
	}
	all, held, heldAnnexes, err := materialise(st)
	if err != nil {
		return decision{}, err
	}
	var d decision
	var evs []consent.Event
	var annexes []consentstore4meetingus.Annex
	if req.Choice.yes() {
		d, evs, annexes, err = decideYes(st, all, req, now)
	} else {
		d, evs, annexes, err = decideBlocking(st, all, req, now)
	}
	if err != nil {
		return decision{}, err
	}
	evs, annexes = append(held, evs...), append(heldAnnexes, annexes...)
	if len(evs) > 0 {
		err = rw.AppendStored(ctx, st.key, len(st.events), evs, annexes, now)
		if errors.Is(err, consentstore4meetingus.ErrStreamFull) && !req.Choice.yes() {
			// a stream past HardMaxEvents is closed: nobody on it counts as
			// consenting, so the reduction holds without an event
			err, d = nil, decision{recordedAs: d.recordedAs, mismatch: d.mismatch}
		}
		if err != nil {
			return decision{}, err
		}
	}
	if len(st.hold.Entries) > 0 {
		return d, tx.Delete(ctx, HoldKey(req.Location, req.UserID))
	}
	return d, nil
}

// materialise turns the viewer's held reductions into events after their
// whole stream (with their annexes).
func materialise(st *state) ([]consent.Event, []consent.Event, []consentstore4meetingus.Annex, error) {
	all := st.events[:len(st.events):len(st.events)]
	var added []consent.Event
	var annexes []consentstore4meetingus.Annex
	for _, h := range st.hold.Entries {
		if slices.ContainsFunc(all, func(e consent.Event) bool { return e.CommandID == h.CommandID }) {
			continue // stored already: never again after a later yes
		}
		out, err := consent.Apply(all, reductionCommand(h.CommandID, h.Choice, st.key.User, st.occ, h.At, consent.Disclosure{}))
		if err != nil {
			return nil, nil, nil, err
		}
		all, added = append(all, out...), append(added, out...)
		annexes = append(annexes, consentstore4meetingus.Annex{Choice: string(h.Choice), Held: true})
	}
	return all, added, annexes, nil
}

// reductionID is the id to store a reduction with command id base under:
// replay when base is in events with no "yes" after it; base again with a
// suffix when a "yes" came after (the same body is then a new refusal,
// never a replay of the old one: a replay would leave the yes in force).
func reductionID(events []consent.Event, base string) (string, bool) {
	for i, e := range events {
		if e.CommandID != base {
			continue
		}
		if !yesIn(events[i+1:]) {
			return base, true
		}
		return reductionID(events, base+":"+strconv.Itoa(len(events)))
	}
	return base, false
}

func yesIn(evs []consent.Event) bool {
	for _, e := range evs {
		if e.Type == consent.EventAnswered && e.Answer == consent.AnswerYes {
			return true
		}
	}
	return false
}

// blockingCommand is the domain command of a refusal or withdrawal answer.
func blockingCommand(st *state, req AnswerRequest, now time.Time) consent.Command {
	return reductionCommand(req.commandID("n:"), req.Choice, consent.UserID(req.UserID), st.occ, now,
		consent.Disclosure{Version: req.Version, Hash: req.Hash, Kind: consent.Kind(req.Kind)})
}

// sameReduction: last is the reduction cmd would record (the same type,
// scope, answer and call start, whatever the disclosure), so cmd changes
// nothing.
func sameReduction(last *consent.Event, cmd consent.Command) bool {
	if last == nil {
		return false
	}
	t, scope, start := consent.EventAnswered, cmd.Scope, consent.Normalize(cmd.OccurrenceStart)
	if cmd.Type == consent.CmdWithdraw {
		t, start = consent.EventWithdrawn, time.Time{}
	}
	return last.Type == t && last.Answer == cmd.Answer && last.Scope == scope && consent.Normalize(last.OccurrenceStart).Equal(start)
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

// decideYes decides a yes over all (the viewer's stream with their held
// reductions).
func decideYes(st *state, all []consent.Event, req AnswerRequest, now time.Time) (decision, []consent.Event, []consentstore4meetingus.Annex, error) {
	yesID := req.commandID("y:")
	cur := st.cur
	for _, e := range all {
		if e.CommandID != yesID {
			continue
		}
		// the same yes again is a replay only while it is in force; else it
		// is decided afresh (after a withdrawal or a new wording its view is
		// stale: it is refused, never stored again; PR 81 m1)
		if cur != nil && !st.own.Closed() && consent.EffectiveAny(all, st.key.User, st.occ, cur.all(), now).Consented {
			return decision{replayed: true}, nil, nil, nil
		}
		yesID += ":" + strconv.Itoa(len(all))
		break
	}
	if cur == nil || highest(all) > cur.version || st.own.Closed() || len(all)+2 > consentstore4meetingus.YesCap {
		return decision{reason: ReasonConsentUnavailable}, nil, nil, nil
	}
	occ := st.occurrence()
	if req.Choice == YesCall && (req.OccurrenceID != occ.ID || req.OccurrenceStart != occ.startString()) {
		return decision{reason: ReasonStateChanged}, nil, nil, nil // the call moved since the view (B1)
	}
	locale, ok := NormalizeLocale(req.Locale)
	if _, has := cur.byLocale[locale]; !ok || !has {
		return decision{reason: ReasonWordingUnsupported}, nil, nil, nil
	}
	ask := st.reqs.byID(req.RequestID, req.MeetingID, st.occ.Start, now)
	disc := cur.disclosure(locale, ask != nil && ask.Scope == ScopeCall)
	hashOK := req.Hash == disc.Hash || ask == nil && req.Hash == cur.disclosure(locale, true).Hash
	if req.WordingID != cur.wordingID || req.Locale != locale || req.Version != cur.version || !hashOK || req.Kind != string(cur.kind) {
		return decision{reason: ReasonStaleDisclosure}, nil, nil, nil
	}
	switch {
	case ask == nil:
		return decision{reason: ReasonNoRequest}, nil, nil, nil
	case req.Choice == YesSeries && ask.Scope == ScopeCall:
		return decision{reason: ReasonScopeNotOffered}, nil, nil, nil
	case req.BasedOnSeq != basedOn(st):
		return decision{reason: ReasonStateChanged}, nil, nil, nil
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
	evs := all
	var out []consent.Event
	for _, cmd := range []consent.Command{askCmd, yesCmd} {
		o, err := consent.Apply(evs, cmd)
		if err != nil {
			return decision{}, nil, nil, fmt.Errorf("%s: %w", cmd.Type, err)
		}
		evs, out = append(evs, o...), append(out, o...)
	}
	askedAt := ask.AskedAt
	annex := consentstore4meetingus.Annex{WordingID: cur.wordingID, Locale: locale, Facts: cur.facts, RequestID: ask.ID, AskedAt: &askedAt}
	yesAnnex := annex
	yesAnnex.Choice, yesAnnex.AskedAt = string(req.Choice), nil
	return decision{}, out, []consentstore4meetingus.Annex{annex, yesAnnex}, nil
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

// decideBlocking decides a refusal or withdrawal over all (the viewer's
// stream with their held reductions).
func decideBlocking(st *state, all []consent.Event, req AnswerRequest, now time.Time) (decision, []consent.Event, []consentstore4meetingus.Annex, error) {
	cmd := blockingCommand(st, req, now)
	id, replay := reductionID(all, cmd.ID)
	if replay {
		for _, e := range all {
			if e.CommandID == id {
				return decision{replayed: true, recordedAs: widened(e, req.Choice)}, nil, nil, nil
			}
		}
	}
	cmd.ID = id
	mismatch := st.cur == nil
	if !mismatch {
		locale, _ := NormalizeLocale(req.Locale)
		_, has := st.cur.byLocale[locale]
		mismatch = !has || req.WordingID != st.cur.wordingID || req.Locale != locale || req.Version != st.cur.version ||
			req.Hash != st.cur.byLocale[locale] && req.Hash != st.cur.call[locale] || req.Kind != string(st.cur.kind)
	}
	out, err := consent.Apply(all, cmd)
	if err != nil {
		return decision{}, nil, nil, fmt.Errorf("%s: %w", req.Choice, err)
	}
	d := decision{mismatch: mismatch, recordedAs: widened(out[0], req.Choice)}
	annex := consentstore4meetingus.Annex{RequestID: req.RequestID, Choice: string(req.Choice), RecordedAs: string(d.recordedAs), Mismatch: mismatch}
	if st.cur != nil {
		annex.WordingID, annex.Facts = st.cur.wordingID, st.cur.facts
	}
	if mismatch {
		annex.Client = req.clientRef()
	}
	return d, out, []consentstore4meetingus.Annex{annex}, nil
}
