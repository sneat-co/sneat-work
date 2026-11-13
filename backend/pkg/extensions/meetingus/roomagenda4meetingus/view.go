package roomagenda4meetingus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// Allowed are the adjustments the viewer could make at the view's instant:
// each is a trial of that adjustment by the viewer through the agenda core
// (so it reflects the master seat, the speaker, the voter set, an open
// early-end request and the phase exactly as a write would see them).
type Allowed struct {
	Extend        bool `json:"extend"`
	Done          bool `json:"done"`
	Skip          bool `json:"skip"`
	Pause         bool `json:"pause"`
	Resume        bool `json:"resume"`
	SetMaster     bool `json:"set_master"`
	ReleaseMaster bool `json:"release_master"`
	Reorder       bool `json:"reorder"`
	ProposeEnd    bool `json:"propose_end"`
	Vote          bool `json:"vote"`
}

// View is the agenda as one viewer sees it.
type View struct {
	// Reason is "" for a timeline, else why there is none: not_found
	// (uniform for a non-member, an unknown room or a product without an
	// agenda) or schedule_unavailable (the product's plan is invalid).
	Reason c.Reason `json:"reason,omitempty"`
	Class  c.Class  `json:"class,omitempty"`
	// Viewer is the viewer's contact id (the ids in the timeline are contact ids).
	Viewer   string           `json:"viewer,omitempty"`
	Timeline *agenda.Timeline `json:"timeline,omitempty"`
	Allowed  *Allowed         `json:"allowed,omitempty"`
	// ETag changes exactly when anything in the view other than the clock
	// readings changes (see README "Version and ETag").
	ETag string `json:"etag,omitempty"`
}

func reasonView(r c.Reason) View { return View{Reason: r, Class: r.Class()} }

// trial reports whether kind by viewer would be applied at in.Now.
func trial(in agenda.Input, kind agenda.AdjustmentKind, viewer string, order []string) bool {
	seq := 1
	for _, a := range in.Adjustments {
		seq = max(seq, a.Seq+1)
	}
	in.Adjustments = append(slices.Clone(in.Adjustments), agenda.Adjustment{Seq: seq, Kind: kind, At: in.Now, By: viewer, Order: order})
	res, err := compute(in)
	if err != nil {
		return false
	}
	for _, r := range res.Rejected {
		if r.Seq == seq {
			return false
		}
	}
	return true
}

func allowed(in agenda.Input, res agenda.Result, viewer string) Allowed {
	pending := make([]string, len(res.Pending))
	for i, pt := range res.Pending {
		pending[i] = pt.OwnerID
	}
	t := func(k agenda.AdjustmentKind) bool { return trial(in, k, viewer, nil) }
	return Allowed{Extend: t(agenda.AdjExtend), Done: t(agenda.AdjDone), Skip: t(agenda.AdjSkip), Pause: t(agenda.AdjPause),
		Resume: t(agenda.AdjResume), SetMaster: t(agenda.AdjMasterSet), ReleaseMaster: t(agenda.AdjMasterRelease),
		Reorder:    len(pending) > 1 && trial(in, agenda.AdjReorder, viewer, pending),
		ProposeEnd: t(agenda.AdjEndEarlyRequest), Vote: t(agenda.AdjEndEarlyApprove) || t(agenda.AdjEndEarlyDecline)}
}

// view builds the viewer's view of a computed result.
func view(in agenda.Input, res agenda.Result, viewer string) View {
	tl := res.Timeline()
	al := allowed(in, res, viewer)
	return View{Viewer: viewer, Timeline: &tl, Allowed: &al, ETag: etag(viewer, tl, al)}
}

// etag hashes the view without the fields that only tick with the clock
// (serverNow, effectiveNow and the elapsed/remaining counters), so equal
// etags mean equal views apart from those readings.
func etag(viewer string, tl agenda.Timeline, al Allowed) string {
	tl.ServerNow, tl.EffectiveNow = "", ""
	tl.SlotElapsedMs, tl.SlotRemainingMs, tl.MeetingElapsedMs, tl.MeetingRemainingMs = 0, 0, 0, 0
	b, _ := json.Marshal(struct { // only plain, always-encodable fields
		V string          `json:"v"`
		T agenda.Timeline `json:"t"`
		A Allowed         `json:"a"`
	}{viewer, tl, al})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}
