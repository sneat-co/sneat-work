package roomconsent4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// wireTime is the instant layout of the wire (as the agenda's).
const wireTime = "2006-01-02T15:04:05.000Z"

// Reasons of a view or a refusal (besides contract4meetingus.ReasonNotFound).
const (
	// ReasonConsentUnavailable: the product's disclosure source failed or
	// its disclosure is invalid; nothing can be asked for or agreed to (a
	// refusal or a withdrawal is still accepted).
	ReasonConsentUnavailable = "consent_unavailable"
	// ReasonWordingUnsupported: the requested locale is not one the
	// wording exists in; Locales lists those.
	ReasonWordingUnsupported = "wording_unsupported"
	// ReasonStaleDisclosure: a yes named a disclosure that is not the
	// current one in its locale; the response carries the current one.
	ReasonStaleDisclosure = "stale_disclosure"
	// ReasonStateChanged: a yes was based on a stream head that is no
	// longer the viewer's (another answer or a withdrawal came first).
	ReasonStateChanged = "state_changed"
	// ReasonNoRequest: a yes named no open request (or a lapsed one).
	ReasonNoRequest = "no_request"
	// ReasonScopeNotOffered: yes_series to a request for one call.
	ReasonScopeNotOffered = "scope_not_offered"
	// ReasonNotAllowed: the viewer may not ask for recording.
	ReasonNotAllowed = "not_allowed"
	// ReasonRequestOpen: someone else's request is open in that scope.
	ReasonRequestOpen = "request_open"
)

// Mine is the viewer's own consent state.
type Mine string

// Viewer states.
const (
	MineNone             Mine = "none"
	MineAnswerNeeded     Mine = "answer_needed"
	MineYesSeries        Mine = "yes_series"
	MineYesCall          Mine = "yes_call"
	MineNoSeries         Mine = "no_series"
	MineNoCall           Mine = "no_call"
	MineSeriesExceptCall Mine = "series_except_call"
	MineWithdrawn        Mine = "withdrawn"
)

// RecordingState is the room's one recording line. It never tells refused
// from unanswered, and never counts anyone.
type RecordingState string

// Recording states. This task produces off and waiting only; F25 adds the
// rest from the recording transport.
const (
	RecordingOff       RecordingState = "off"
	RecordingWaiting   RecordingState = "waiting"
	RecordingStarting  RecordingState = "starting"
	RecordingRecording RecordingState = "recording"
	RecordingStopping  RecordingState = "stopping"
	RecordingFailed    RecordingState = "failed"
)

// Request is a consent read.
type Request struct {
	UserID string
	room4meetingus.Location
	// Locale is the viewer's language (empty: the wording's first locale).
	Locale string
	// ETag of the view the client holds (notModified when unchanged).
	ETag string
}

// DisclosureDTO is the current disclosure in one locale: what identifies the
// wording consented to (echoed with every answer) and the facts it states.
type DisclosureDTO struct {
	WordingID string          `json:"wordingId"`
	Locale    string          `json:"locale"`
	Version   int             `json:"version"`
	Hash      string          `json:"hash"`
	Kind      string          `json:"kind"`
	Facts     json.RawMessage `json:"facts"`
}

// RequestDTO is the open request a viewer sees.
type RequestDTO struct {
	RequestID string `json:"requestId"`
	Scope     Scope  `json:"scope"`
	// AskedBy is the asker's contact id in the space (the client shows the
	// host's name for it).
	AskedBy         string         `json:"askedBy"`
	OccurrenceID    string         `json:"occurrenceId"`
	OccurrenceStart string         `json:"occurrenceStart"`
	Disclosure      *DisclosureDTO `json:"disclosure"`
}

// View is one viewer's consent. A view with Reason not_found or
// consent_unavailable carries nothing else.
type View struct {
	Reason     string         `json:"reason,omitempty"`
	Disclosure *DisclosureDTO `json:"disclosure"`
	Locales    []string       `json:"locales"`
	Request    *RequestDTO    `json:"request"`
	Mine       Mine           `json:"mine"`
	// BasedOnSeq is the viewer's stream head this view was computed from;
	// a yes must echo it (a withdrawal it did not see always wins).
	BasedOnSeq          int            `json:"basedOnSeq"`
	Recording           RecordingState `json:"recording"`
	CanRequest          bool           `json:"canRequest"`
	CanControlRecording bool           `json:"canControlRecording"`
	ETag                string         `json:"etag,omitempty"`
	NotModified         bool           `json:"notModified,omitempty"`
}

// MarshalJSON writes a reason-only view as the reason alone.
func (v View) MarshalJSON() ([]byte, error) {
	type plain View
	if v.Reason == string(c.ReasonNotFound) || v.Reason == ReasonConsentUnavailable {
		return json.Marshal(struct {
			Reason string `json:"reason"`
		}{v.Reason})
	}
	if v.NotModified {
		return json.Marshal(struct {
			NotModified bool `json:"notModified"`
		}{true})
	}
	return json.Marshal(plain(v))
}

func reasonView(r string) View { return View{Reason: r} }

func wire(t time.Time) string { return t.UTC().Format(wireTime) }

// dto is the current disclosure in locale.
func (cur *current) dto(locale string) *DisclosureDTO {
	return &DisclosureDTO{WordingID: cur.wordingID, Locale: locale, Version: cur.version, Hash: cur.byLocale[locale], Kind: string(cur.kind),
		Facts: json.RawMessage(cur.facts)}
}

// locale picks the viewer's locale: the requested one (normalised) when the
// wording has it, the first one when none was asked for.
func (cur *current) locale(asked string) (string, bool) {
	if asked == "" {
		return cur.locales[0], true
	}
	l, ok := NormalizeLocale(asked)
	_, has := cur.byLocale[l]
	return l, ok && has
}

// probeOccurrence is an occurrence id no call has (ids are [A-Za-z0-9_-]):
// the viewer's consent there is their series-level consent alone.
const probeOccurrence consent.OccurrenceID = "series.probe"

// mine maps the viewer's effective consent to the view's state.
func mine(st *state, cur *current, open bool, now time.Time) Mine {
	d := consent.EffectiveAny(st.events, st.key.User, st.occ, cur.all(), now)
	series := consent.EffectiveAny(st.events, st.key.User, consent.Occurrence{ID: probeOccurrence, Start: st.occ.Start}, cur.all(), now)
	switch d.Reason {
	case consent.ReasonConsentedSeries:
		return MineYesSeries
	case consent.ReasonConsentedCall:
		return MineYesCall
	case consent.ReasonRefusedSeries:
		return MineNoSeries
	case consent.ReasonRefusedCall, consent.ReasonWithdrawn:
		switch {
		case series.Consented:
			return MineSeriesExceptCall
		case d.Reason == consent.ReasonRefusedCall:
			return MineNoCall
		case series.Reason == consent.ReasonWithdrawn:
			return MineWithdrawn
		}
		return MineNoCall // a call withdrawal without a series yes
	case consent.ReasonNoAnswer, consent.ReasonStaleDisclosure:
		if open {
			return MineAnswerNeeded
		}
	}
	return MineNone // no answer and nothing asked; an invalid stream (fail closed: never a yes)
}

// view computes the viewer's view from st (reads the safety set's streams
// through tx when a request is open).
func (s *Service) view(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, st *state, asked string, now time.Time) (View, error) {
	if st.cur == nil {
		return reasonView(ReasonConsentUnavailable), nil
	}
	cur := st.cur
	locale, supported := cur.locale(asked)
	ask := st.reqs.open(loc.MeetingID, now)
	v := View{Locales: cur.locales, Mine: mine(st, cur, ask != nil, now), BasedOnSeq: len(st.events), Recording: RecordingOff,
		CanRequest: st.rights.CanRequest, CanControlRecording: st.rights.CanControl}
	if supported {
		v.Disclosure = cur.dto(locale)
	} else {
		v.Reason = ReasonWordingUnsupported
	}
	if ask != nil {
		v.Request = &RequestDTO{RequestID: ask.ID, Scope: ask.Scope, AskedBy: ask.AskedByContact, OccurrenceID: loc.MeetingID,
			OccurrenceStart: wire(st.occ.Start), Disclosure: v.Disclosure}
		ok, _, _, err := mayRecord(ctx, tx, loc, st.series, st.gate, st.occ, cur, now)
		if err != nil {
			return View{}, err
		}
		if !ok {
			v.Recording = RecordingWaiting
		}
	}
	v.ETag = etag(v)
	return v, nil
}

// etag is the view's hash (the view holds no clock reading).
func etag(v View) string {
	type plain View
	b, _ := json.Marshal(plain(v)) // only plain, always-encodable fields
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

// Consent is the viewer's consent view. It never writes. Authority is asked
// on every request; a non-member, an unknown product and a product without
// a disclosure source are one not_found.
func (s *Service) Consent(ctx context.Context, req Request) (View, error) {
	if !room4meetingus.ValidID(req.UserID) || !req.Valid() || len(req.Locale) > 35 || len(req.ETag) > 64 {
		return View{}, room4meetingus.ErrInvalidRequest
	}
	if err := s.room.LimitUser(ctx, room4meetingus.OpConsent, req.UserID); err != nil {
		return View{}, err
	}
	v, err := s.fresh(ctx, req.Location, req.UserID, req.Locale)
	if err != nil {
		return View{}, err
	}
	if req.ETag != "" && req.ETag == v.ETag {
		return View{NotModified: true}, nil
	}
	return v, nil
}

// fresh reads and computes the viewer's view in a read-only transaction.
func (s *Service) fresh(ctx context.Context, loc room4meetingus.Location, userID, locale string) (View, error) {
	b, ok := s.binding(loc)
	if !ok {
		return reasonView(string(c.ReasonNotFound)), nil
	}
	now := s.room.Now()
	var v View
	err := ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		st, err := s.read(ctx, tx, b, loc, userID, now)
		if err != nil {
			return err
		}
		v, err = s.view(ctx, tx, loc, st, locale, now)
		return err
	})
	switch {
	case errors.Is(err, errNotMember):
		return reasonView(string(c.ReasonNotFound)), nil
	case err != nil:
		return View{}, unavailable(err)
	}
	return v, nil
}
