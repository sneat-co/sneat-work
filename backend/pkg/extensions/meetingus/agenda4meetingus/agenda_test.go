package agenda4meetingus

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var epoch = time.Date(2026, 11, 12, 19, 0, 0, 0, time.UTC)

func at(sec float64) time.Time      { return epoch.Add(time.Duration(sec * float64(time.Second))) }
func dur(sec float64) time.Duration { return time.Duration(sec * float64(time.Second)) }

// ---- golden vectors -------------------------------------------------------

type vSlot struct {
	ID          string   `json:"id"`
	Kind        SlotKind `json:"kind"`
	DurationSec float64  `json:"durationSec"`
	Owner       string   `json:"owner"`
}
type vPlan struct {
	Slots               []vSlot `json:"slots"`
	LateTurnDurationSec float64 `json:"lateTurnDurationSec"`
}
type vInterval struct {
	StartSec float64  `json:"startSec"`
	EndSec   *float64 `json:"endSec"`
}
type vAdj struct {
	Kind  AdjustmentKind `json:"kind"`
	AtSec float64        `json:"atSec"`
	By    string         `json:"by"`
	Order []string       `json:"order"`
}
type vInput struct {
	StartSec     float64 `json:"startSec"`
	EndSec       float64 `json:"endSec"`
	ExtensionSec float64 `json:"extensionSec"`
	PlanRef      string  `json:"planRef"`
	Plan         *vPlan  `json:"plan"`
	Population   struct {
		AtStart []string `json:"atStart"`
		Late    []struct {
			ID    string  `json:"id"`
			AtSec float64 `json:"atSec"`
		} `json:"late"`
	} `json:"population"`
	Presence    map[string][]vInterval `json:"presence"`
	Adjustments []vAdj                 `json:"adjustments"`
}

func (v vInput) toInput(plans map[string]vPlan, now float64) Input {
	p := v.Plan
	if v.PlanRef != "" {
		pp := plans[v.PlanRef]
		p = &pp
	}
	in := Input{Start: at(v.StartSec), End: at(v.EndSec), Extension: dur(v.ExtensionSec), Now: at(now)}
	in.Plan.LateTurnDuration = dur(p.LateTurnDurationSec)
	for _, s := range p.Slots {
		in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: s.ID, Kind: s.Kind, Duration: dur(s.DurationSec), OwnerID: s.Owner})
	}
	in.Population.AtStart = v.Population.AtStart
	for _, l := range v.Population.Late {
		in.Population.Late = append(in.Population.Late, Arrival{ID: l.ID, At: at(l.AtSec)})
	}
	if v.Presence != nil {
		in.Presence = map[string][]Interval{}
		for id, ivs := range v.Presence {
			for _, x := range ivs {
				i := Interval{Start: at(x.StartSec)}
				if x.EndSec != nil {
					i.End = at(*x.EndSec)
				}
				in.Presence[id] = append(in.Presence[id], i)
			}
		}
	}
	for _, a := range v.Adjustments {
		in.Adjustments = append(in.Adjustments, Adjustment{Kind: a.Kind, At: at(a.AtSec), By: a.By, Order: a.Order})
	}
	return in
}

func secOrNil(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Sub(epoch).Seconds()
}

// dto renders a Result in the golden-vector key format.
func dto(r Result) map[string]any {
	slots := []any{}
	for _, s := range r.Slots {
		slots = append(slots, map[string]any{"id": s.ID, "attempt": float64(s.Attempt), "status": string(s.Status), "late": s.Late,
			"extended": s.Extended, "truncated": s.Truncated, "skipReason": s.SkipReason, "startSec": secOrNil(s.Start), "endSec": secOrNil(s.End)})
	}
	pending := []any{}
	for _, p := range r.Pending {
		pending = append(pending, p.SlotID)
	}
	rejected := []any{}
	for _, x := range r.Rejected {
		rejected = append(rejected, map[string]any{"index": float64(x.Index), "err": string(x.Err)})
	}
	nye := []any{}
	for _, i := range r.NotYetEffective {
		nye = append(nye, float64(i))
	}
	ees := []any{}
	for _, e := range r.EarlyEnds {
		ees = append(ees, map[string]any{"outcome": string(e.Outcome), "electorate": strs(e.Electorate), "approvals": strs(e.Approvals),
			"lapsesAtSec": secOrNil(e.LapsesAt), "approvedAtSec": secOrNil(e.ApprovedAt)})
	}
	cur := ""
	if r.CurrentIndex >= 0 {
		s := r.Slots[r.CurrentIndex]
		cur = fmt.Sprintf("%s#%d", s.ID, s.Attempt)
	}
	return map[string]any{"phase": string(r.Phase), "currentSlot": cur, "speaker": r.Speaker,
		"slotElapsedSec": r.SlotElapsed.Seconds(), "slotRemainingSec": r.SlotRemaining.Seconds(),
		"meetingElapsedSec": r.MeetingElapsed.Seconds(), "meetingRemainingSec": r.MeetingRemaining.Seconds(),
		"paused": r.Paused, "master": r.Master, "informal": r.Informal, "pending": pending, "slots": slots,
		"rejected": rejected, "notYetEffective": nye, "structuredEndSec": secOrNil(r.StructuredEnd), "structuredEndedBy": r.StructuredEndedBy,
		"earlyEnds": ees, "unscheduled": strs(r.Unscheduled)}
}

func strs(in []string) []any {
	out := []any{}
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// partialSlots handles the "slotsPartial" key and removes it from want.
func partialSlots(want, got map[string]any) error {
	ps, ok := want["slotsPartial"].([]any)
	if !ok {
		return nil
	}
	delete(want, "slotsPartial")
	for _, p := range ps {
		w := p.(map[string]any)
		attempt := 1.0
		if a, ok := w["attempt"].(float64); ok {
			attempt = a
		}
		found := false
		for _, g := range got["slots"].([]any) {
			gm := g.(map[string]any)
			if gm["id"] == w["id"] && gm["attempt"] == attempt {
				found = true
				if err := subset("slot "+w["id"].(string), w, gm); err != nil {
					return err
				}
			}
		}
		if !found {
			return fmt.Errorf("slot %v#%v not found", w["id"], attempt)
		}
	}
	return nil
}

// subset reports whether want is a subset of got per the schema in vectors.json.
func subset(path string, want, got any) error {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: want object, got %T", path, got)
		}
		for k, wv := range w {
			gv, ok := g[k]
			if !ok {
				return fmt.Errorf("%s.%s: unknown key", path, k)
			}
			if err := subset(path+"."+k, wv, gv); err != nil {
				return err
			}
		}
		return nil
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return fmt.Errorf("%s: want %v got %v", path, want, got)
		}
		for i := range w {
			if err := subset(fmt.Sprintf("%s[%d]", path, i), w[i], g[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if !reflect.DeepEqual(want, got) {
		return fmt.Errorf("%s: want %v got %v", path, want, got)
	}
	return nil
}

func TestGoldenVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Epoch   string           `json:"epoch"`
		Plans   map[string]vPlan `json:"plans"`
		Vectors []struct {
			Name        string `json:"name"`
			Input       vInput `json:"input"`
			Checkpoints []struct {
				NowSec float64        `json:"nowSec"`
				Expect map[string]any `json:"expect"`
			} `json:"checkpoints"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file.Epoch != epoch.Format(time.RFC3339) {
		t.Fatalf("epoch %q", file.Epoch)
	}
	for _, v := range file.Vectors {
		for _, c := range v.Checkpoints {
			t.Run(fmt.Sprintf("%s@%v", v.Name, c.NowSec), func(t *testing.T) {
				res, err := Compute(v.Input.toInput(file.Plans, c.NowSec))
				if err != nil {
					t.Fatal(err)
				}
				got := dto(res)
				// normalise through JSON so numbers are float64 like the expectation
				b, _ := json.Marshal(got)
				var norm map[string]any
				_ = json.Unmarshal(b, &norm)
				if err := partialSlots(c.Expect, norm); err != nil {
					t.Error(err)
				}
				if err := subset("$", c.Expect, norm); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// ---- validation -----------------------------------------------------------

func baseInput() Input {
	return Input{Start: at(0), End: at(100), Now: at(0),
		Plan:       Plan{LateTurnDuration: dur(5), Slots: []PlanSlot{{ID: "o", Kind: KindOpening, Duration: dur(10)}, {ID: "tA", Kind: KindTurn, Duration: dur(10), OwnerID: "A"}}},
		Population: Population{AtStart: []string{"A", "B"}}}
}

func TestInputValidation(t *testing.T) {
	tests := []struct {
		name string
		mut  func(*Input)
		want Error
	}{
		{"window", func(i *Input) { i.End = i.Start }, ErrInvalidWindow},
		{"extension", func(i *Input) { i.Extension = -1 }, ErrInvalidExtension},
		{"empty start id", func(i *Input) { i.Population.AtStart = []string{""} }, ErrEmptyParticipantID},
		{"dup start id", func(i *Input) { i.Population.AtStart = []string{"A", "A"} }, ErrDuplicateParticipant},
		{"slot no id", func(i *Input) { i.Plan.Slots[0].ID = "" }, ErrInvalidPlan},
		{"slot no kind", func(i *Input) { i.Plan.Slots[0].Kind = "" }, ErrInvalidPlan},
		{"slot no duration", func(i *Input) { i.Plan.Slots[0].Duration = 0 }, ErrInvalidPlan},
		{"dup slot id", func(i *Input) { i.Plan.Slots[1].ID = "o" }, ErrDuplicateSlotID},
		{"turn unknown owner", func(i *Input) { i.Plan.Slots[1].OwnerID = "Z" }, ErrUnknownTurnOwner},
		{"turn no owner", func(i *Input) { i.Plan.Slots[1].OwnerID = "" }, ErrUnknownTurnOwner},
		{"dup turn owner", func(i *Input) {
			i.Plan.Slots = append(i.Plan.Slots, PlanSlot{ID: "tA2", Kind: KindTurn, Duration: dur(1), OwnerID: "A"})
		}, ErrDuplicateTurnOwner},
		{"late empty id", func(i *Input) { i.Population.Late = []Arrival{{At: at(5)}} }, ErrEmptyParticipantID},
		{"late dup of start", func(i *Input) { i.Population.Late = []Arrival{{ID: "A", At: at(5)}} }, ErrDuplicateParticipant},
		{"late dup of late", func(i *Input) { i.Population.Late = []Arrival{{ID: "C", At: at(5)}, {ID: "C", At: at(6)}} }, ErrDuplicateParticipant},
		{"late at start", func(i *Input) { i.Population.Late = []Arrival{{ID: "C", At: at(0)}} }, ErrInvalidArrival},
		{"late slot id clash", func(i *Input) {
			i.Plan.Slots[0].ID = "late-C"
			i.Population.Late = []Arrival{{ID: "C", At: at(5)}}
		}, ErrDuplicateSlotID},
		{"late duration", func(i *Input) {
			i.Plan.LateTurnDuration = 0
			i.Population.Late = []Arrival{{ID: "C", At: at(5)}}
		}, ErrLateTurnDurationRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := baseInput()
			tt.mut(&in)
			_, err := Compute(in)
			if !errors.Is(err, tt.want) || err.Error() != string(tt.want) {
				t.Fatalf("got %v want %v", err, tt.want)
			}
		})
	}
	if _, err := Compute(baseInput()); err != nil {
		t.Fatal(err)
	}
}

// ---- extra behaviours not worth a vector -----------------------------------

func TestNonTurnOwnerIsSpeaker(t *testing.T) {
	in := baseInput()
	in.Plan.Slots[0].OwnerID = "B"
	in.Now = at(5)
	res, _ := Compute(in)
	if res.Speaker != "B" {
		t.Fatalf("speaker %q", res.Speaker)
	}
}

func TestSkipCurrentNonOwnedKindAndTurnAfterClosingDropped(t *testing.T) {
	// Skipping a turn after the closing has started cannot happen; a turn placed
	// after the closing in the plan is dropped instead of re-queued.
	in := Input{Start: at(0), End: at(100), Now: at(50),
		Plan:       Plan{Slots: []PlanSlot{{ID: "c", Kind: KindClosing, Duration: dur(10)}, {ID: "tA", Kind: KindTurn, Duration: dur(10), OwnerID: "A"}}},
		Population: Population{AtStart: []string{"A"}},
		Presence:   map[string][]Interval{}}
	res, err := Compute(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Slots[1].Status != StatusDropped {
		t.Fatalf("%+v", res.Slots)
	}
}

func TestPresenceUnknownMeansNeverNotConnected(t *testing.T) {
	in := baseInput()
	in.Now = at(20)
	in.Adjustments = []Adjustment{{Kind: AdjMasterSet, At: at(15), By: "B"}}
	res, _ := Compute(in)
	if len(res.Rejected) != 0 || res.Master != "B" {
		t.Fatalf("%+v", res)
	}
}

func TestPresenceIntervalBoundaries(t *testing.T) {
	in := baseInput()
	in.Now = at(30)
	in.Presence = map[string][]Interval{"A": {{Start: at(0), End: at(10)}, {Start: at(10), End: at(20)}}, "B": {{Start: at(0)}}}
	in.Adjustments = []Adjustment{{Kind: AdjMasterSet, At: at(20), By: "A"}, {Kind: AdjMasterSet, At: at(19.5), By: "A"}}
	res, _ := Compute(in)
	// sorted: 19.5 accepted (A connected), 20 rejected (master already set); A's interval [10,20) excludes 20 but master is set first.
	if res.Master != "A" || len(res.Rejected) != 1 || res.Rejected[0].Index != 0 || res.Rejected[0].Err != ErrNotConnected && res.Rejected[0].Err != ErrMasterAlreadySet {
		t.Fatalf("%+v", res.Rejected)
	}
}

func TestEarlyEndAfterLapseCanBeRequestedAgain(t *testing.T) {
	in := baseInput()
	in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "tB", Kind: KindTurn, Duration: dur(80), OwnerID: "B"})
	in.Now = at(90)
	in.Adjustments = []Adjustment{
		{Kind: AdjEndEarlyRequest, At: at(11), By: "A"},
		{Kind: AdjEndEarlyRequest, At: at(80), By: "B"},
		{Kind: AdjEndEarlyApprove, At: at(85), By: "A"},
	}
	res, _ := Compute(in)
	if len(res.EarlyEnds) != 2 || res.EarlyEnds[0].Outcome != EarlyEndLapsed || res.EarlyEnds[1].Outcome != EarlyEndApproved {
		t.Fatalf("%+v %+v", res.EarlyEnds, res.Rejected)
	}
	// approval exactly at the lapse instant is still valid; one nanosecond later is not.
	in.Adjustments = []Adjustment{{Kind: AdjEndEarlyRequest, At: at(11), By: "A"}, {Kind: AdjEndEarlyApprove, At: at(11).Add(EndEarlyLapse), By: "B"}}
	res, _ = Compute(in)
	if res.EarlyEnds[0].Outcome != EarlyEndApproved {
		t.Fatalf("inclusive lapse: %+v", res.EarlyEnds)
	}
	in.Adjustments[1].At = at(11).Add(EndEarlyLapse + 1)
	res, _ = Compute(in)
	if res.EarlyEnds[0].Outcome != EarlyEndLapsed || res.Rejected[0].Err != ErrEndEarlyLapsed {
		t.Fatalf("exclusive lapse: %+v", res)
	}
}

func TestLateArrivalSameInstantAsSlotBoundary(t *testing.T) {
	// The last turn ends at 20 and the closing starts at 20: an arrival at 20 finds the closing started.
	in := Input{Start: at(0), End: at(100), Now: at(30),
		Plan:       Plan{LateTurnDuration: dur(5), Slots: []PlanSlot{{ID: "tA", Kind: KindTurn, Duration: dur(20), OwnerID: "A"}, {ID: "c", Kind: KindClosing, Duration: dur(10)}}},
		Population: Population{AtStart: []string{"A"}, Late: []Arrival{{ID: "B", At: at(20)}}}}
	res, _ := Compute(in)
	if len(res.Unscheduled) != 1 || res.Unscheduled[0] != "B" {
		t.Fatalf("%+v", res.Unscheduled)
	}
	in.Population.Late[0].At = at(19.999)
	res, _ = Compute(in)
	if len(res.Unscheduled) != 0 || len(res.Slots) != 3 {
		t.Fatalf("%+v", res)
	}
}

func TestLateArrivalWithoutClosingAndNoTurns(t *testing.T) {
	in := Input{Start: at(0), End: at(100), Now: at(5),
		Plan:       Plan{LateTurnDuration: dur(5), Slots: []PlanSlot{{ID: "o", Kind: KindOpening, Duration: dur(50)}}},
		Population: Population{AtStart: []string{"A"}, Late: []Arrival{{ID: "B", At: at(2)}}}}
	res, _ := Compute(in)
	if len(res.Pending) != 1 || res.Pending[0].OwnerID != "B" {
		t.Fatalf("%+v", res.Pending)
	}
}

func TestMeetingElapsedClamps(t *testing.T) {
	in := baseInput()
	in.Now = at(500)
	res, _ := Compute(in)
	if res.MeetingElapsed != dur(100) || res.MeetingRemaining != 0 || res.Phase != PhaseClosed {
		t.Fatalf("%+v", res)
	}
}

// ---- properties -------------------------------------------------------------

func randomInput(r *rand.Rand) Input {
	ids := []string{"A", "B", "C", "D"}
	in := Input{Start: at(0), End: at(float64(300 + r.Intn(900))), Extension: dur(float64(r.Intn(2) * 120))}
	in.Population.AtStart = ids
	in.Plan.LateTurnDuration = dur(30)
	in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "open", Kind: KindOpening, Duration: dur(float64(20 + r.Intn(60)))})
	for _, id := range ids {
		in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "t" + id, Kind: KindTurn, Duration: dur(float64(30 + r.Intn(200))), OwnerID: id})
	}
	in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "close", Kind: KindClosing, Duration: dur(60)})
	if r.Intn(2) == 0 {
		in.Population.Late = []Arrival{{ID: "E", At: at(float64(1 + r.Intn(600)))}}
	}
	if r.Intn(2) == 0 {
		in.Presence = map[string][]Interval{}
		for _, id := range append(ids, "E") {
			s := float64(r.Intn(300))
			in.Presence[id] = []Interval{{Start: at(s), End: at(s + float64(r.Intn(900)))}, {Start: at(s + 950)}}
		}
	}
	kinds := []AdjustmentKind{AdjMasterSet, AdjMasterRelease, AdjPause, AdjResume, AdjSkip, AdjExtend, AdjReorder, AdjEndEarlyRequest, AdjEndEarlyApprove, "bogus"}
	for i := r.Intn(12); i > 0; i-- {
		a := Adjustment{Kind: kinds[r.Intn(len(kinds))], At: at(float64(r.Intn(1300) - 50)), By: append(ids, "E", "Q")[r.Intn(6)]}
		if a.Kind == AdjReorder {
			a.Order = []string{"B", "C", "D"}[:r.Intn(4)]
		}
		in.Adjustments = append(in.Adjustments, a)
	}
	in.Now = at(float64(r.Intn(1700) - 100))
	return in
}

func TestRandomisedInvariants(t *testing.T) {
	r := rand.New(rand.NewSource(20261112))
	for n := 0; n < 3000; n++ {
		in := randomInput(r)
		res, err := Compute(in)
		if err != nil {
			t.Fatalf("%v", err)
		}
		again, _ := Compute(in)
		if !reflect.DeepEqual(res, again) {
			t.Fatal("not deterministic")
		}
		var prevEnd time.Time
		for i, s := range res.Slots {
			if s.Status == StatusCut {
				if !s.Start.IsZero() {
					t.Fatal("cut slot has times")
				}
				continue
			}
			if s.End.Before(s.Start) || s.End.After(in.End) || s.Start.Before(in.Start) {
				t.Fatalf("slot %d out of window: %+v end=%v", i, s, in.End)
			}
			if !prevEnd.IsZero() && s.Start.Before(prevEnd) && s.Status != StatusSkipped && s.Status != StatusDropped {
				t.Fatalf("overlapping slots at %d: %+v prev end %v", i, s, prevEnd)
			}
			if s.End.After(prevEnd) {
				prevEnd = s.End
			}
		}
		cur := 0
		for _, s := range res.Slots {
			if s.Status == StatusCurrent {
				cur++
			}
		}
		if cur > 1 || (res.CurrentIndex >= 0) != (cur == 1) {
			t.Fatalf("current slot inconsistency: %d %d", cur, res.CurrentIndex)
		}
		if res.Phase != PhaseStructured && res.CurrentIndex >= 0 {
			t.Fatal("current slot outside structured phase")
		}
		// adjustments in the future do not change the result
		in2 := in
		in2.Adjustments = append(append([]Adjustment(nil), in.Adjustments...), Adjustment{Kind: AdjPause, At: in.Now.Add(time.Second), By: "A"})
		res2, _ := Compute(in2)
		res2.NotYetEffective = res.NotYetEffective
		if !reflect.DeepEqual(res, res2) {
			t.Fatal("future adjustment changed the agenda")
		}
		// reload within 100 ms yields the same current slot unless a boundary lies in between
		in3 := in
		in3.Now = in.Now.Add(100 * time.Millisecond)
		res3, _ := Compute(in3)
		if res.CurrentIndex >= 0 && res3.CurrentIndex >= 0 && res.Slots[res.CurrentIndex].End.After(in3.Now) &&
			res.Slots[res.CurrentIndex].ID != res3.Slots[res3.CurrentIndex].ID {
			t.Fatal("slot changed within the reload window")
		}
	}
}

func TestNoWallClockInSource(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	needle := "time" + ".Now("
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), needle) {
			t.Errorf("%s reads the wall clock", f)
		}
	}
	if len(files) < 3 {
		t.Fatal("no source files found")
	}
}
