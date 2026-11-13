package roomconsent4meetingus

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

const (
	// SeriesAskLifetime: a series request lapses this long after it was made.
	SeriesAskLifetime = 14 * 24 * time.Hour
	// RequestCooldown: the asker may replace their own open request at most
	// this often.
	RequestCooldown = 30 * time.Second
	// MaxCallAsks bounds the call requests of a series held at once
	// (lapsed ones are dropped on every write).
	MaxCallAsks = 16
)

// Outcomes of a request or an answer.
const (
	OutcomeRequested = "requested"
	OutcomeRecorded  = "recorded"
	OutcomeReplayed  = "replayed"
	OutcomeRefused   = "refused"
)

// AskRequest asks the others in the series to agree to recording.
// RequestID is the client's idempotency key ([A-Za-z0-9_-], 16..64).
type AskRequest struct {
	UserID string
	room4meetingus.Location
	RequestID string
	Scope     Scope
	// Locale of the view returned.
	Locale string
}

// AskResult is the outcome and the asker's fresh view.
type AskResult struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	View    View   `json:"view"`
}

// Ask opens (or replaces) a recording request. Only a viewer the product
// allows (canRequest) may ask; the same body again replays; an open request
// in the same scope by someone else is request_open; the asker may replace
// their own at most once per RequestCooldown (rate_limited).
func (s *Service) Ask(ctx context.Context, req AskRequest) (AskResult, error) {
	if !room4meetingus.ValidID(req.UserID) || !req.Valid() || !room4meetingus.ValidRequestID(req.RequestID) ||
		req.Scope != ScopeSeries && req.Scope != ScopeCall || len(req.Locale) > 35 {
		return AskResult{}, room4meetingus.ErrInvalidRequest
	}
	if err := s.room.LimitUser(ctx, room4meetingus.OpConsentRequest, req.UserID); err != nil {
		return AskResult{}, err
	}
	b, ok := s.binding(req.Location)
	if !ok {
		return AskResult{Outcome: OutcomeRefused, Reason: string(c.ReasonNotFound), View: reasonView(string(c.ReasonNotFound))}, nil
	}
	var reason string
	err := facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := s.room.Now()
		st, err := s.read(ctx, tx, b, req.Location, req.UserID, now)
		if err != nil {
			return err
		}
		var write *RequestsRecord
		reason, write, err = decideAsk(st, req, now)
		if err != nil || write == nil {
			return err
		}
		return tx.SetMulti(ctx, []record.Record{record.NewRecordWithData(st.reqRec.Key(), write)})
	})
	switch {
	case errors.Is(err, errNotMember):
		return AskResult{Outcome: OutcomeRefused, Reason: string(c.ReasonNotFound), View: reasonView(string(c.ReasonNotFound))}, nil
	case err != nil:
		var rl *room4meetingus.RateLimitedError
		if errors.As(err, &rl) {
			return AskResult{}, err
		}
		return AskResult{}, unavailable(err)
	}
	v, err := s.fresh(ctx, req.Location, req.UserID, req.Locale)
	if err != nil {
		return AskResult{}, err
	}
	out := AskResult{Outcome: OutcomeRequested, View: v}
	if reason != "" {
		out.Outcome, out.Reason = OutcomeRefused, reason
	}
	return out, nil
}

// decideAsk returns a refusal reason, or the requests record to write (nil
// with no reason: a replay).
func decideAsk(st *state, req AskRequest, now time.Time) (string, *RequestsRecord, error) {
	switch {
	case st.cur == nil:
		return ReasonConsentUnavailable, nil, nil
	case !st.rights.CanRequest || st.sched.Cancelled:
		return ReasonNotAllowed, nil, nil
	}
	reqs := st.reqs
	slot := reqs.SeriesAsk
	if req.Scope == ScopeCall {
		slot = reqs.callAsk(req.MeetingID)
	}
	if slot.open(now) {
		switch {
		case slot.AskedBy != req.UserID:
			return ReasonRequestOpen, nil, nil
		case slot.ClientRequestID == req.RequestID:
			return "", nil, nil // the same request again
		case now.Sub(slot.AskedAt) < RequestCooldown:
			return "", nil, &room4meetingus.RateLimitedError{RetryAfter: RequestCooldown - now.Sub(slot.AskedAt)}
		}
	}
	lapses := now.Add(SeriesAskLifetime)
	if req.Scope == ScopeCall {
		lapses = st.sched.EndsAt.Add(time.Duration(st.sched.ExtensionMinutes) * time.Minute)
		if !now.Before(lapses) {
			return ReasonNotAllowed, nil, nil // the call is over
		}
	}
	ask := Ask{ID: digest("ask", string(req.Product), st.series, req.UserID, req.RequestID, now.UTC().Format(time.RFC3339Nano))[:32],
		Scope: req.Scope, MeetingID: req.MeetingID, OccurrenceStart: st.occ.Start, AskedBy: req.UserID, AskedByContact: st.member.ContactID,
		ClientRequestID: req.RequestID, AskedAt: now, LapsesAt: lapses}
	out := RequestsRecord{Product: string(req.Product), Series: st.series, SeriesAsk: reqs.SeriesAsk, CallAsks: []Ask{}}
	if !out.SeriesAsk.open(now) {
		out.SeriesAsk = nil
	}
	for _, a := range reqs.CallAsks {
		replaced := req.Scope == ScopeCall && a.MeetingID == req.MeetingID
		if a.open(now) && !replaced {
			out.CallAsks = append(out.CallAsks, a)
		}
	}
	if req.Scope == ScopeSeries {
		out.SeriesAsk = &ask
	} else {
		if len(out.CallAsks) >= MaxCallAsks {
			return string(c.ReasonRoomBusy), nil, nil
		}
		out.CallAsks = append(out.CallAsks, ask)
	}
	return "", &out, nil
}
