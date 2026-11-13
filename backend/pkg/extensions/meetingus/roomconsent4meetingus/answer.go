package roomconsent4meetingus

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
// basedOnSeq.
type AnswerRequest struct {
	UserID string
	room4meetingus.Location
	RequestID  string
	Choice     Choice
	WordingID  string
	Locale     string
	Version    int
	Hash       string
	Kind       string
	BasedOnSeq int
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
		r.Version >= 0 && r.Version <= maxVersion && r.BasedOnSeq >= 0 && r.BasedOnSeq <= consentstore4meetingus.HardMaxEvents
}

// clientRef is what the client sent.
func (r AnswerRequest) clientRef() *consentstore4meetingus.ClientRef {
	return &consentstore4meetingus.ClientRef{WordingID: r.WordingID, Locale: r.Locale, Version: r.Version, Hash: r.Hash, Kind: r.Kind}
}

// commandID is the idempotency key of an answer: the same body replays.
func (r AnswerRequest) commandID(prefix string, extra ...string) string {
	parts := append([]string{string(r.Product), string(r.SpaceID), r.MeetingID, r.UserID, r.RequestID, string(r.Choice), r.WordingID, r.Locale,
		strconv.Itoa(r.Version), r.Hash, r.Kind, strconv.Itoa(r.BasedOnSeq)}, extra...)
	return prefix + digest(parts...)[:40]
}

// decision is what an answer transaction decided.
type decision struct {
	reason     string
	replayed   bool
	recordedAs Choice
	mismatch   bool
	// limit: a refusal or withdrawal that reduces nothing in force; it
	// is rate-limited (asked again with limited set once the budget allows).
	limit bool
}

// Answer records a viewer's answer.
//
// A yes is strict: an open request (RequestID), all five disclosure fields
// equal to the current disclosure in that locale (else stale_disclosure
// with the current one), BasedOnSeq equal to the viewer's stream head (else
// state_changed: a withdrawal it did not see always wins), and yes_series
// only to a series request. A refusal or a withdrawal is always accepted
// (whatever disclosure the client sent, with mismatch; even when the
// disclosure source is down), retried on contention, and rate-limited only
// when it reduces nothing in force; if it cannot be stored the error wraps
// consent4meetingus.ErrBlockingNotPersisted: retry with the same body.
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
	d, err := s.answer(ctx, b, req, req.Choice.yes())
	if err == nil && d.limit {
		if err = s.room.LimitUser(ctx, room4meetingus.OpConsentAnswer, req.UserID); err != nil {
			return AnswerResult{}, err
		}
		d, err = s.answer(ctx, b, req, true)
	}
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
// MaxBlockingAttempts times).
func (s *Service) answer(ctx context.Context, b room4meetingus.ProductBinding, req AnswerRequest, limited bool) (decision, error) {
	blocking := !req.Choice.yes()
	attempts := 1
	if blocking {
		attempts = consent.MaxBlockingAttempts
	}
	var d decision
	var err error
	for range attempts {
		err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			now := s.room.Now()
			st, err := s.read(ctx, tx, b, req.Location, req.UserID, now)
			if err != nil {
				return err
			}
			var evs []consent.Event
			var annexes []consentstore4meetingus.Annex
			if blocking {
				d, evs, annexes, err = decideBlocking(st, req, limited, now)
			} else {
				d, evs, annexes, err = decideYes(st, req, now)
			}
			if err != nil || len(evs) == 0 {
				return err
			}
			return consentstore4meetingus.On(tx).AppendStored(ctx, st.key, len(st.events), evs, annexes, now)
		})
		if err == nil || errors.Is(err, errNotMember) {
			return d, err
		}
	}
	if blocking {
		logus.Errorf(ctx, "roomconsent4meetingus: a %s of %s could not be stored: %v", req.Choice, req.UserID, err)
		return decision{}, unavailable(fmt.Errorf("%w: %w", consent.ErrBlockingNotPersisted, err))
	}
	return decision{}, unavailable(err)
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

func decideYes(st *state, req AnswerRequest, now time.Time) (decision, []consent.Event, []consentstore4meetingus.Annex, error) {
	yesID := req.commandID("y:")
	for _, e := range st.events {
		if e.CommandID == yesID {
			return decision{replayed: true}, nil, nil, nil
		}
	}
	if st.cur == nil || highest(st.events) > st.cur.version {
		return decision{reason: ReasonConsentUnavailable}, nil, nil, nil
	}
	cur := st.cur
	locale, ok := NormalizeLocale(req.Locale)
	if _, has := cur.byLocale[locale]; !ok || !has {
		return decision{reason: ReasonWordingUnsupported}, nil, nil, nil
	}
	disc := cur.disclosure(locale)
	if req.WordingID != cur.wordingID || req.Locale != locale || req.Version != cur.version || req.Hash != disc.Hash || req.Kind != string(cur.kind) {
		return decision{reason: ReasonStaleDisclosure}, nil, nil, nil
	}
	ask := st.reqs.byID(req.RequestID, req.MeetingID, now)
	switch {
	case ask == nil:
		return decision{reason: ReasonNoRequest}, nil, nil, nil
	case req.Choice == YesSeries && ask.Scope == ScopeCall:
		return decision{reason: ReasonScopeNotOffered}, nil, nil, nil
	case req.BasedOnSeq != len(st.events):
		return decision{reason: ReasonStateChanged}, nil, nil, nil
	}
	user := consent.UserID(req.UserID)
	occ := consent.OccurrenceID(req.MeetingID)
	askScope := consent.Scope{Kind: consent.ScopeSeries, Occurrence: occ}
	if ask.Scope == ScopeCall {
		askScope.Kind = consent.ScopeCall
	}
	askCmd := consent.Command{ID: "a:" + digest(yesID)[:40], Type: consent.CmdAsk, User: user, Scope: askScope, Disclosure: disc,
		OccurrenceStart: st.occ.Start, At: now, Cause: consent.Cause{Kind: consent.CauseUser, By: consent.UserID(ask.AskedBy)}}
	yesCmd := consent.Command{ID: yesID, Type: consent.CmdAnswer, User: user, Answer: consent.AnswerYes, Scope: consent.Scope{Kind: consent.ScopeSeries},
		Disclosure: disc, At: now, Cause: consent.Cause{Kind: consent.CauseUser, By: user}}
	if req.Choice == YesCall {
		yesCmd.Scope, yesCmd.OccurrenceStart = consent.Scope{Kind: consent.ScopeCall, Occurrence: occ}, st.occ.Start
	}
	evs := st.events[:len(st.events):len(st.events)]
	var out []consent.Event
	for _, cmd := range []consent.Command{askCmd, yesCmd} {
		o, err := consent.Apply(evs, cmd)
		if err != nil {
			return decision{}, nil, nil, fmt.Errorf("%s: %w", cmd.Type, err)
		}
		evs, out = append(evs, o...), append(out, o...)
	}
	annex := consentstore4meetingus.Annex{WordingID: cur.wordingID, Locale: locale, Facts: cur.facts, RequestID: ask.ID}
	yesAnnex := annex
	yesAnnex.Choice = string(req.Choice)
	return decision{}, out, []consentstore4meetingus.Annex{annex, yesAnnex}, nil
}

// lastDecidingYes: the stream's last answer or withdrawal is a yes (a
// refusal or withdrawal now reduces it).
func lastDecidingYes(evs []consent.Event) bool {
	for i := len(evs) - 1; i >= 0; i-- {
		switch e := evs[i]; e.Type {
		case consent.EventAnswered:
			return e.Answer == consent.AnswerYes
		case consent.EventWithdrawn:
			return false
		}
	}
	return false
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

func decideBlocking(st *state, req AnswerRequest, limited bool, now time.Time) (decision, []consent.Event, []consentstore4meetingus.Annex, error) {
	user := consent.UserID(req.UserID)
	occ := consent.OccurrenceID(req.MeetingID)
	cmd := consent.Command{User: user, At: now, Cause: consent.Cause{Kind: consent.CauseUser, By: user},
		Disclosure: consent.Disclosure{Version: req.Version, Hash: req.Hash, Kind: consent.Kind(req.Kind)}}
	switch req.Choice {
	case NoSeries:
		cmd.Type, cmd.Answer, cmd.Scope = consent.CmdAnswer, consent.AnswerNo, consent.Scope{Kind: consent.ScopeNone}
	case NoCall:
		cmd.Type, cmd.Answer, cmd.Scope, cmd.OccurrenceStart = consent.CmdAnswer, consent.AnswerNo, consent.Scope{Kind: consent.ScopeCall, Occurrence: occ}, st.occ.Start
	case WithdrawSeries:
		cmd.Type, cmd.Scope = consent.CmdWithdraw, consent.Scope{Kind: consent.ScopeSeries}
	default: // WithdrawCall
		cmd.Type, cmd.Scope = consent.CmdWithdraw, consent.Scope{Kind: consent.ScopeCall, Occurrence: occ}
	}
	cmd.ID = req.commandID("n:")
	// The same body after a later yes is a new refusal, never a replay of
	// the old one (a replay would leave the yes in force).
	for i, e := range st.events {
		if e.CommandID == cmd.ID && !lastDecidingYes(st.events[i+1:]) {
			return decision{replayed: true, recordedAs: recordedAs(e)}, nil, nil, nil
		}
		if e.CommandID == cmd.ID {
			cmd.ID = req.commandID("n:", strconv.Itoa(len(st.events)))
		}
	}
	mismatch := st.cur == nil
	if !mismatch {
		locale, _ := NormalizeLocale(req.Locale)
		_, has := st.cur.byLocale[locale]
		mismatch = !has || req.WordingID != st.cur.wordingID || req.Locale != locale || req.Version != st.cur.version ||
			req.Hash != st.cur.byLocale[locale] || req.Kind != string(st.cur.kind)
	}
	if !limited && !lastDecidingYes(st.events) {
		return decision{limit: true}, nil, nil, nil
	}
	out, err := consent.Apply(st.events, cmd)
	if err != nil {
		return decision{}, nil, nil, fmt.Errorf("%s: %w", req.Choice, err)
	}
	d := decision{mismatch: mismatch}
	if rec := recordedAs(out[0]); rec != req.Choice {
		d.recordedAs = rec
	}
	annex := consentstore4meetingus.Annex{RequestID: req.RequestID, Choice: string(req.Choice), RecordedAs: string(d.recordedAs), Mismatch: mismatch}
	if st.cur != nil {
		annex.WordingID, annex.Facts = st.cur.wordingID, st.cur.facts
	}
	if mismatch {
		annex.Client = req.clientRef()
	}
	return d, out, []consentstore4meetingus.Annex{annex}, nil
}
