package roomconsent4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

// wireTime is the instant layout of the consent wire: an occurrence start
// as the hash covers it (microseconds; B1).
const wireTime = OccurrenceTime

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
	// ReasonStateChanged: a yes was based on a view that is no longer the
	// viewer's: another answer or a withdrawal came first (basedOnSeq), the
	// call was moved (occurrence), or the yes it repeats is no longer in
	// force.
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
	// TextDigest is the product's digest of the wording text in this
	// locale, when it supplies one (ConsentDisclosure.TextDigests): the hash
	// covers it, so a client recomputes the hash from this object alone (and,
	// for a call prompt, the view's occurrence). Omitted when none (A7).
	TextDigest string `json:"textDigest,omitempty"`
}

// OccurrenceDTO is the room's call: its id, its revision (it changes on
// every move) and its scheduled start (RFC 3339, UTC, microseconds,
// OccurrenceTime). A yes_call echoes it unchanged.
type OccurrenceDTO struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Start    string `json:"start"`
}

// RequestDTO is the open request a viewer sees. Disclosure is the prompt's
// own: a call request's hash also covers the call's id and start.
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
//
// The per-member "agreed / not agreed" list is a separate, policy-gated read
// (Members, follow-up A6); the fields here stay neutral per viewer.
type View struct {
	Reason     string         `json:"reason,omitempty"`
	Disclosure *DisclosureDTO `json:"disclosure"`
	Locales    []string       `json:"locales"`
	Occurrence *OccurrenceDTO `json:"occurrence"`
	Request    *RequestDTO    `json:"request"`
	Mine       Mine           `json:"mine"`
	// MineHeld: a refusal or withdrawal the viewer made in another meeting
	// could not be stored, and its series cannot be determined (the meeting
	// is gone or unreadable); it blocks this meeting (Mine shows it). The UI
	// asks the viewer to confirm their choice here: their next answer here
	// stores it as a series withdrawal first (follow-up A3). Omitted when
	// false, so earlier views keep their bytes.
	MineHeld bool `json:"mineHeld,omitempty"`
	// BasedOnSeq is the viewer's consent state this view was computed from
	// (their stream head plus the reductions the room holds for them); a
	// yes must echo it (a withdrawal it did not see always wins).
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

// dto is the current disclosure in locale (call: of a call prompt).
func (cur *current) dto(locale string, call bool) *DisclosureDTO {
	return &DisclosureDTO{WordingID: cur.wordingID, Locale: locale, Version: cur.version, Hash: cur.disclosure(locale, call).Hash,
		Kind: string(cur.kind), Facts: json.RawMessage(cur.facts), TextDigest: cur.digests[locale]}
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

// own is the viewer's stream as the room decides it: the summary for the
// room's call and for no call (the series alone), with every held
// reduction that blocks this meeting applied as the next answer would
// store it (one of a call of unknown series as a series withdrawal); ok is
// false for a closed or invalid stream.
func own(st *state, now time.Time) (forCall, seriesOnly []consent.Event, ok bool) {
	if st.own.Closed() {
		return nil, nil, false
	}
	series := st.own
	series.Call = nil
	w1, w2 := newWriter(st.own, st.key.User, false), newWriter(series, st.key.User, false)
	_, err1 := w1.held(st, true, now)
	_, err2 := w2.held(st, true, now)
	return w1.base, w2.base, err1 == nil && err2 == nil
}

// mine maps the viewer's effective consent to the view's state.
func mine(st *state, cur *current, open bool, now time.Time) Mine {
	forCall, seriesOnly, ok := own(st, now)
	if !ok {
		return MineNone // a closed or invalid stream: fail closed, never a yes
	}
	d := consent.EffectiveAny(forCall, st.key.User, st.occ, cur.all(), now)
	series := consent.EffectiveAny(seriesOnly, st.key.User, consent.Occurrence{ID: probeOccurrence, Start: st.occ.Start}, cur.all(), now)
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
	return MineNone // no answer and nothing asked
}

// genStride separates the generations' states in basedOnSeq.
const genStride = 1_000_000

// maxBasedOn bounds an answer's basedOnSeq (exact in a JSON number).
const maxBasedOn = 1 << 50

// basedOn is the viewer's consent state a yes must echo (opaque to the
// client): the stream's generation and head plus the held reductions that
// block this meeting (stored first by the next answer).
func basedOn(st *state) int {
	n := 0
	for _, e := range st.hold.Entries {
		if e.relevant(st.series, string(st.occ.ID)) {
			n++
		}
	}
	return st.own.Gen*genStride + st.own.Seq + n
}

// view computes the viewer's view from st (reads the safety set's
// summaries through tx when a request is open).
func (s *Service) view(ctx context.Context, tx dal.ReadTransaction, loc room4meetingus.Location, st *state, asked string, now time.Time) (View, error) {
	if st.cur == nil {
		return reasonView(ReasonConsentUnavailable), nil
	}
	cur := st.cur
	locale, supported := cur.locale(asked)
	occ := st.occurrence()
	ask := st.reqs.open(occ, now)
	if ask != nil && ask.Scope == ScopeCall && !cur.callable() {
		ask = nil // no call prompt without the call's revision (A5)
	}
	v := View{Locales: cur.locales, Occurrence: &OccurrenceDTO{ID: occ.ID, Revision: occ.Revision, Start: occ.startString()}, Mine: mine(st, cur, ask != nil, now),
		MineHeld: st.hold.held(st.series, loc.MeetingID), BasedOnSeq: basedOn(st), Recording: RecordingOff, CanRequest: st.rights.CanRequest, CanControlRecording: st.rights.CanControl}
	if supported {
		v.Disclosure = cur.dto(locale, false)
	} else {
		v.Reason = ReasonWordingUnsupported
	}
	if ask != nil {
		v.Request = &RequestDTO{RequestID: ask.ID, Scope: ask.Scope, AskedBy: ask.AskedByContact, OccurrenceID: loc.MeetingID,
			OccurrenceStart: wire(st.occ.Start)}
		if supported {
			v.Request.Disclosure = cur.dto(locale, ask.Scope == ScopeCall)
		}
		users, unsafe, holds, err := gateHolds(ctx, tx, loc, st.gate)
		if err != nil {
			return View{}, err
		}
		ok, _, err := mayRecord(ctx, st.rw, loc, st.series, users, holds, st.occ, cur, now)
		if err != nil {
			return View{}, err
		}
		if !ok || unsafe || st.sched.Cancelled { // MayRecordNow's answer: a cancelled meeting never records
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
	if !room4meetingus.ValidID(req.UserID) || !validLocation(req.Location) || len(req.Locale) > 35 || len(req.ETag) > 64 {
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
	var unresolved bool
	read := func() error {
		return ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			st, err := s.read(ctx, tx, consentstore4meetingus.OnRead(tx), b, loc, userID, now)
			if err != nil {
				return err
			}
			unresolved = st.hold.unresolved(loc.MeetingID)
			v, err = s.view(ctx, tx, loc, st, locale, now)
			return err
		})
	}
	err := read()
	if err == nil && unresolved && s.repair(ctx, b, loc, userID) {
		err = read() // the view of the repaired hold
	}
	switch {
	case errors.Is(err, errNotMember):
		return reasonView(string(c.ReasonNotFound)), nil
	case err != nil:
		return View{}, unavailable(err)
	}
	return v, nil
}

// repair resolves the viewer's entries of unknown scope of other meetings
// (resolveUnknown) in a read-write transaction of its own, the one write a
// read can make, only when the view found such an entry (follow-up A3: the
// person's next read in any meeting of the space repairs them). It reports
// whether the hold changed; a failure changes nothing (the entries keep
// blocking) and is logged without the person.
func (s *Service) repair(ctx context.Context, b room4meetingus.ProductBinding, loc room4meetingus.Location, userID string) bool {
	changed := false
	err := facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var h HoldRecord
		rec := record.NewRecordWithData(HoldKey(loc, userID), &h)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if !rec.Exists() || !h.of(loc, userID) {
			return nil
		}
		h, changed = s.resolveUnknown(ctx, tx, b, loc, h)
		if !changed {
			return nil
		}
		return tx.SetMulti(ctx, []record.Record{record.NewRecordWithData(rec.Key(), &h)})
	})
	if err != nil {
		logus.Errorf(ctx, "roomconsent4meetingus: hold repair failed: %s", redact(err, userID))
		return false
	}
	return changed
}
