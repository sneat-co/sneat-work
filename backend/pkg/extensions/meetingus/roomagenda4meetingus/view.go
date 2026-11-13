package roomagenda4meetingus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// Allowed are the adjustments the viewer could make at the view's instant.
// The JSON keys are the request kinds (M2: one vocabulary). Each flag is
// the agenda core's Check of that adjustment by the viewer on the
// snapshot's one Compute (m5), and the room's own refusals: the
// adjustment budget, the master_set cooldown, and no adjustments at all
// after the start while the plan is not pinned.
type Allowed struct {
	Extend60        bool `json:"extend_60"`
	Done            bool `json:"done"`
	Skip            bool `json:"skip"`
	Pause           bool `json:"pause"`
	Resume          bool `json:"resume"`
	MasterSet       bool `json:"master_set"`
	MasterRelease   bool `json:"master_release"`
	Reorder         bool `json:"reorder"`
	EarlyEndPropose bool `json:"early_end_propose"`
	EarlyEndVote    bool `json:"early_end_vote"`
}

// Viewer is who the view is for.
type Viewer struct {
	// ParticipantID is the viewer's contact id: the ids in the timeline are
	// contact ids.
	ParticipantID string `json:"participantId"`
}

// View is the agenda as one viewer sees it.
type View struct {
	// NotModified: the request's etag equals the current view's; only
	// ServerNow is sent (the client keeps its view and re-anchors its clock
	// readings at serverNow).
	NotModified bool   `json:"notModified,omitempty"`
	ServerNow   string `json:"serverNow,omitempty"`
	// Reason is "" for a timeline, else why there is none: not_found
	// (uniform for a non-member, an unknown room or a product without an
	// agenda) or schedule_unavailable (the product's plan is invalid).
	Reason c.Reason `json:"reason,omitempty"`
	Class  c.Class  `json:"class,omitempty"`
	Viewer *Viewer  `json:"viewer,omitempty"`
	// PlanPinned: the timeline is computed from the plan pinned on the epoch
	// (always so after the start once anyone entered). false before the
	// start (the live plan, still editable) and, after the start, while no
	// pin exists: then nothing is allowed (README B1).
	PlanPinned *bool `json:"planPinned,omitempty"`
	// PlanUnavailable: the product's plan source failed before a frozen pin;
	// the timeline is the last pin's and nothing is allowed (R2-M1).
	PlanUnavailable bool             `json:"planUnavailable,omitempty"`
	Timeline        *agenda.Timeline `json:"timeline,omitempty"`
	Allowed         *Allowed         `json:"allowed,omitempty"`
	// ETag changes exactly when anything in the view other than the clock
	// readings changes (see README "Version and ETag").
	ETag string `json:"etag,omitempty"`
}

func reasonView(r c.Reason) View {
	cl := r.Class()
	if r == ReasonPlanUnavailable {
		cl = c.ClassService
	}
	return View{Reason: r, Class: cl}
}

// notModified is the answer to a request whose etag is current.
func notModified(v View) View { return View{NotModified: true, ServerNow: v.Timeline.ServerNow} }

// computed is one Compute of the agenda and what the room adds to it.
type computed struct {
	in  agenda.Input
	res agenda.Result
	// pinned: the plan is the epoch's pin; changed: the live plan differs;
	// unavailable: the plan source failed, the plan is the last pin (R2-M1).
	pinned, changed, unavailable bool
	// logBytes is the stored adjustment log's size (the byte budget, R3-m1).
	logBytes int
}

// allowed derives the viewer's flags from the one result (no Compute).
func (cp computed) allowed(viewer string) Allowed {
	if cp.unavailable || !cp.pinned && !cp.in.Now.Before(cp.in.Start) {
		return Allowed{} // after the start an unpinned plan, or an unavailable one, offers nothing (B1, R2-M1)
	}
	res, adjs, now := cp.res, cp.in.Adjustments, cp.in.Now
	ok := func(k agenda.AdjustmentKind, order []string) bool {
		if reason, _ := budget(adjs, res, viewer, k, now, cp.logBytes); reason != "" {
			return false
		}
		return res.Check(k, viewer, order) == ""
	}
	q := res.QueuedTurns()
	return Allowed{Extend60: ok(agenda.AdjExtend, nil), Done: ok(agenda.AdjDone, nil), Skip: ok(agenda.AdjSkip, nil),
		Pause: ok(agenda.AdjPause, nil), Resume: ok(agenda.AdjResume, nil), MasterSet: ok(agenda.AdjMasterSet, nil),
		MasterRelease: ok(agenda.AdjMasterRelease, nil), Reorder: len(q) > 1 && ok(agenda.AdjReorder, q),
		EarlyEndPropose: ok(agenda.AdjEndEarlyRequest, nil), EarlyEndVote: ok(agenda.AdjEndEarlyApprove, nil)}
}

// timeline is the result's wire timeline with the room's review reason.
// After the start, a timeline computed without a pin is provisional as a
// whole and no slot of it is final (PR 79 R3-m2): the first pin may still
// differ from the live plan it was computed from, so nothing shown before
// the pin may be presented as decided.
func (cp computed) timeline() agenda.Timeline {
	tl := cp.res.Timeline()
	if !cp.pinned && !cp.in.Now.Before(cp.in.Start) {
		tl.Provisional = true
		for i := range tl.Slots {
			if sl := &tl.Slots[i]; sl.Final {
				sl.Final, sl.Provisional, sl.ProvisionalUntil = false, true, nil
			}
		}
	}
	if cp.changed {
		tl.NeedsReview, tl.ReviewReasons = true, append(slices.Clone(tl.ReviewReasons), ReviewPlanChanged)
	}
	return tl
}

// view builds the viewer's view.
func (cp computed) view(viewer string) View {
	tl := cp.timeline()
	al := cp.allowed(viewer)
	pinned := cp.pinned
	return View{Viewer: &Viewer{ParticipantID: viewer}, PlanPinned: &pinned, PlanUnavailable: cp.unavailable, Timeline: &tl, Allowed: &al,
		ETag: etag(viewer, pinned, cp.unavailable, tl, al)}
}

// etag hashes the view without the fields that only tick with the clock
// (serverNow, effectiveNow and the elapsed/remaining counters), so equal
// etags mean equal views apart from those readings.
func etag(viewer string, pinned, unavailable bool, tl agenda.Timeline, al Allowed) string {
	tl.ServerNow, tl.EffectiveNow = "", ""
	tl.SlotElapsedMs, tl.SlotRemainingMs, tl.MeetingElapsedMs, tl.MeetingRemainingMs = 0, 0, 0, 0
	b, _ := json.Marshal(struct { // only plain, always-encodable fields
		V string          `json:"v"`
		P bool            `json:"p"`
		U bool            `json:"u"`
		T agenda.Timeline `json:"t"`
		A Allowed         `json:"a"`
	}{viewer, pinned, unavailable, tl, al})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}
