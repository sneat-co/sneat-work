package agenda4meetingus

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

var epoch = time.Date(2026, 11, 12, 19, 0, 0, 0, time.UTC)

func at(sec float64) time.Time      { return epoch.Add(time.Duration(sec * float64(time.Second))) }
func atp(sec float64) *time.Time    { t := at(sec); return &t }
func dur(sec float64) time.Duration { return time.Duration(sec * float64(time.Second)) }

// ---- golden vectors -------------------------------------------------------

var updateVectors = flag.Bool("update", false, "regenerate testdata/vectors.json from testdata/gen_vectors.py")

//go:generate python3 testdata/gen_vectors.py testdata/vectors.json

// TestVectorsAreReproducible regenerates the golden vectors from the committed generator. The inputs
// and the expected values in the generator are hand-computed (never produced by the implementation);
// run `go test -run TestVectorsAreReproducible -update` or `go generate` after editing it.
func TestVectorsAreReproducible(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	out := filepath.Join(t.TempDir(), "vectors.json")
	if b, err := exec.Command(py, "testdata/gen_vectors.py", out).CombinedOutput(); err != nil {
		t.Fatalf("generator failed: %v\n%s", err, b)
	}
	got, _ := os.ReadFile(out)
	if *updateVectors {
		if err := os.WriteFile("testdata/vectors.json", got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, _ := os.ReadFile("testdata/vectors.json")
	if !bytes.Equal(got, want) {
		t.Fatal("testdata/vectors.json is stale: run go generate (or go test -run TestVectorsAreReproducible -update)")
	}
}

type vSlot struct {
	ID          string   `json:"id"`
	Kind        SlotKind `json:"kind"`
	DurationSec float64  `json:"durationSec"`
	Owner       string   `json:"owner"`
	Title       string   `json:"title"`
}
type vPlan struct {
	Slots               []vSlot `json:"slots"`
	LateTurnDurationSec float64 `json:"lateTurnDurationSec"`
}
type vConn struct {
	StartSec     float64  `json:"startSec"`
	EndSec       *float64 `json:"endSec"`
	StartRecvSec *float64 `json:"startRecvSec"`
	EndRecvSec   *float64 `json:"endRecvSec"`
}
type vAdj struct {
	Seq   int      `json:"seq"`
	Kind  string   `json:"kind"`
	AtSec float64  `json:"atSec"`
	By    string   `json:"by"`
	Order []string `json:"order"`
}
type vInput struct {
	StartSec            float64            `json:"startSec"`
	EndSec              float64            `json:"endSec"`
	ExtensionSec        float64            `json:"extensionSec"`
	GraceSec            float64            `json:"graceSec"`
	MinTurnSec          float64            `json:"minTurnSec"`
	MaxPauseSec         float64            `json:"maxPauseSec"`
	Expected            []string           `json:"expected"`
	TzOffsetHours       int                `json:"tzOffsetHours"`
	PlanRef             string             `json:"planRef"`
	Plan                *vPlan             `json:"plan"`
	AllConnected        []string           `json:"allConnected"`
	AllConnectedFromSec float64            `json:"allConnectedFromSec"`
	Connections         map[string][]vConn `json:"connections"`
	Adjustments         []vAdj             `json:"adjustments"`
	Voters              []string           `json:"voters"`
	MasterEligible      []string           `json:"masterEligible"`
}

func (v vInput) toInput(plans map[string]vPlan, now float64) Input {
	p := v.Plan
	if v.PlanRef != "" {
		pp := plans[v.PlanRef]
		p = &pp
	}
	zone := time.FixedZone("x", v.TzOffsetHours*3600)
	tm := func(sec float64) time.Time { return at(sec).In(zone) }
	tp := func(sec *float64) *time.Time {
		if sec == nil {
			return nil
		}
		t := tm(*sec)
		return &t
	}
	in := Input{Start: tm(v.StartSec), End: tm(v.EndSec), Extension: dur(v.ExtensionSec), Grace: dur(v.GraceSec), Now: tm(now)}
	in.Plan.LateTurnDuration = dur(p.LateTurnDurationSec)
	in.Plan.MinTurn = dur(v.MinTurnSec)
	in.Plan.MaxPause = dur(v.MaxPauseSec)
	in.Expected = v.Expected
	in.Voters, in.MasterEligible = v.Voters, v.MasterEligible
	for _, s := range p.Slots {
		in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: s.ID, Kind: s.Kind, Duration: dur(s.DurationSec), OwnerID: s.Owner, Title: s.Title})
	}
	in.Connections = map[string][]Interval{}
	if v.Connections == nil && len(v.AllConnected) == 0 {
		in.Connections = nil
	}
	for _, id := range v.AllConnected {
		in.Connections[id] = []Interval{{Start: tm(v.AllConnectedFromSec)}}
	}
	for id, cs := range v.Connections {
		in.Connections[id] = []Interval{}
		for _, c := range cs {
			iv := Interval{Start: tm(c.StartSec), End: tp(c.EndSec), StartReceivedAt: tp(c.StartRecvSec), EndReceivedAt: tp(c.EndRecvSec)}
			in.Connections[id] = append(in.Connections[id], iv)
		}
	}
	for i, a := range v.Adjustments {
		seq := a.Seq
		if seq == 0 {
			seq = i + 1
		}
		in.Adjustments = append(in.Adjustments, Adjustment{Seq: seq, Kind: AdjustmentKind(a.Kind), At: tm(a.AtSec), By: a.By, Order: a.Order})
	}
	return in
}

var instantKeys = map[string]bool{"serverNow": true, "pausedAt": true, "structuredEnd": true, "extensionEnd": true,
	"start": true, "end": true, "requestedAt": true, "lapsesAt": true, "approvedAt": true, "pauseEndsAt": true, "declinedAt": true,
	"effectiveNow": true, "effectiveAt": true, "provisionalUntil": true, "waitingUntil": true}

// secView renames every wire instant "k": "<RFC3339>" to "kSec": <seconds from the epoch> (null stays null).
func secView(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if instantKeys[k] {
				if str, ok := val.(string); ok {
					t, err := time.Parse(time.RFC3339Nano, str)
					if err != nil {
						panic(err)
					}
					out[k+"Sec"] = t.Sub(epoch).Seconds()
				} else {
					out[k+"Sec"] = nil
				}
				continue
			}
			out[k] = secView(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = secView(x[i])
		}
		return out
	}
	return v
}

func wireMap(t *testing.T, r Result) map[string]any {
	b, err := json.Marshal(r.Timeline())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	out := secView(m).(map[string]any)
	cur := ""
	if r.CurrentIndex >= 0 {
		s := r.Slots[r.CurrentIndex]
		cur = fmt.Sprintf("%s#%d", s.ID, s.Attempt)
	}
	out["currentSlot"] = cur
	ids := []any{}
	for _, p := range r.Pending {
		ids = append(ids, p.SlotID)
	}
	out["pendingIds"] = ids
	return out
}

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
	if len(file.Vectors) < 30 {
		t.Fatalf("only %d vectors", len(file.Vectors))
	}
	for _, v := range file.Vectors {
		for _, c := range v.Checkpoints {
			t.Run(fmt.Sprintf("%s@%v", v.Name, c.NowSec), func(t *testing.T) {
				res, err := Compute(v.Input.toInput(file.Plans, c.NowSec))
				if err != nil {
					t.Fatal(err)
				}
				got := wireMap(t, res)
				if err := partialSlots(c.Expect, got); err != nil {
					t.Error(err)
				}
				if err := subset("$", c.Expect, got); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// ---- wire format ------------------------------------------------------------

func wireInput() Input {
	return Input{Start: at(0), End: at(600), Extension: dur(120), Now: at(100),
		Plan: Plan{LateTurnDuration: dur(60), Slots: []PlanSlot{
			{ID: "open", Kind: KindOpening, Duration: dur(30)},
			{ID: "tA", Kind: KindTurn, Duration: dur(200), OwnerID: "A"},
			{ID: "tB", Kind: KindTurn, Duration: dur(200), OwnerID: "B"},
			{ID: "close", Kind: KindClosing, Duration: dur(60)}}},
		Connections: map[string][]Interval{"A": {{Start: at(-30)}}, "B": {{Start: at(-30), StartReceivedAt: atp(-20)}}},
		Adjustments: []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(10), By: "A"}, {Seq: 2, Kind: AdjPause, At: at(50), By: "A"}, {Seq: 3, Kind: AdjResume, At: at(500), By: "B"}}}
}

func TestWireFormatGolden(t *testing.T) {
	res, err := Compute(wireInput())
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.MarshalIndent(res.Timeline(), "", " ")
	got = append(got, '\n')
	path := "testdata/timeline-wire.json"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Fatalf("wire format changed:\n%s", got)
	}
	// every instant is an RFC 3339 UTC string with milliseconds, durations are *Ms integers
	if strings.Contains(string(got), "0001-01-01") || strings.Contains(string(got), "+00:00") {
		t.Fatal("zero or non-UTC instant on the wire")
	}
}

func TestTimelineTimeZoneIndependent(t *testing.T) {
	a, _ := Compute(wireInput())
	in := wireInput()
	zone := time.FixedZone("x", 3*3600)
	in.Start, in.End, in.Now = in.Start.In(zone), in.End.In(zone), in.Now.In(zone)
	b, _ := Compute(in)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("result depends on the input time zone")
	}
	ja, _ := json.Marshal(a.Timeline())
	jb, _ := json.Marshal(b.Timeline())
	if string(ja) != string(jb) {
		t.Fatal("wire shape depends on the input time zone")
	}
}

// ---- validation -----------------------------------------------------------

func baseInput() Input {
	return Input{Start: at(0), End: at(100), Now: at(0), Expected: []string{"B"},
		Plan: Plan{LateTurnDuration: dur(5), Slots: []PlanSlot{
			{ID: "o", Kind: KindOpening, Duration: dur(10)},
			{ID: "tA", Kind: KindTurn, Duration: dur(10), OwnerID: "A"},
			{ID: "c", Kind: KindClosing, Duration: dur(10)}}},
		Connections: map[string][]Interval{"A": {{Start: at(-10)}}, "B": {{Start: at(-10)}}}}
}

func TestInputValidation(t *testing.T) {
	tests := []struct {
		name string
		mut  func(*Input)
		want Error
	}{
		{"window", func(i *Input) { i.End = i.Start }, ErrInvalidWindow},
		{"extension", func(i *Input) { i.Extension = -1 }, ErrInvalidExtension},
		{"grace", func(i *Input) { i.Grace = -1 }, ErrInvalidGrace},
		{"slot no id", func(i *Input) { i.Plan.Slots[0].ID = "" }, ErrInvalidPlan},
		{"slot no kind", func(i *Input) { i.Plan.Slots[0].Kind = "" }, ErrInvalidPlan},
		{"slot no duration", func(i *Input) { i.Plan.Slots[0].Duration = 0 }, ErrInvalidPlan},
		{"two closings", func(i *Input) {
			i.Plan.Slots = append(i.Plan.Slots, PlanSlot{ID: "c2", Kind: KindClosing, Duration: dur(1)})
		}, ErrInvalidPlan},
		{"negative min turn", func(i *Input) { i.Plan.MinTurn = -1 }, ErrInvalidPlan},
		{"negative late turn", func(i *Input) { i.Plan.LateTurnDuration = -1 }, ErrInvalidPlan},
		{"dup slot id", func(i *Input) { i.Plan.Slots[1].ID = "o" }, ErrDuplicateSlotID},
		{"turn no owner", func(i *Input) { i.Plan.Slots[1].OwnerID = "" }, ErrEmptyParticipantID},
		{"dup turn owner", func(i *Input) {
			i.Plan.Slots = append(i.Plan.Slots, PlanSlot{ID: "tA2", Kind: KindTurn, Duration: dur(1), OwnerID: "A"})
		}, ErrDuplicateTurnOwner},
		{"empty connection id", func(i *Input) { i.Connections[""] = nil }, ErrEmptyParticipantID},
		{"late slot id clash", func(i *Input) { i.Plan.Slots[0].ID = "late-B" }, ErrDuplicateSlotID},
		{"expected late slot id clash", func(i *Input) { i.Expected = []string{"Q"}; i.Plan.Slots[0].ID = "late-Q" }, ErrDuplicateSlotID},
		{"negative max pause", func(i *Input) { i.Plan.MaxPause = -1 }, ErrInvalidPlan},
		{"empty expected id", func(i *Input) { i.Expected = []string{""} }, ErrEmptyParticipantID},
		{"seq zero", func(i *Input) { i.Adjustments = []Adjustment{{Kind: AdjMasterSet, At: at(1), By: "A"}} }, ErrInvalidSeq},
		{"seq dup", func(i *Input) {
			i.Adjustments = []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(1), By: "A"}, {Seq: 1, Kind: AdjMasterRelease, At: at(2), By: "A"}}
		}, ErrDuplicateSeq},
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

// ---- behaviours without a vector ------------------------------------------------

func TestEvidenceHandling(t *testing.T) {
	in := baseInput()
	in.Now = at(20)
	in.Connections = map[string][]Interval{
		"A": {{Start: at(-10), End: atp(-20)}, {Start: at(-10), End: atp(-10)}, {Start: at(-10)}, {Start: at(50)}},
		"B": {{Start: at(-10), End: atp(30), EndReceivedAt: atp(40)}},
	}
	res, err := Compute(in)
	if err != nil {
		t.Fatal(err)
	}
	if !res.NeedsReview || len(res.ReviewReasons) != 1 || res.ReviewReasons[0] != "invalid_interval" {
		t.Fatalf("%v %v", res.NeedsReview, res.ReviewReasons)
	}
	// B's leave (provider 30) was not received by Now (20): B is still connected; evidence for the future is ignored.
	if len(res.Rejected) != 0 || res.Phase != PhaseStructured {
		t.Fatalf("%+v", res)
	}
}

func TestNoEvidenceVariants(t *testing.T) {
	for name, conns := range map[string]map[string][]Interval{"nil": nil, "empty": {}, "all in the future": {"A": {{Start: at(500)}}}} {
		in := baseInput()
		in.Connections = conns
		in.Now = at(20)
		res, _ := Compute(in)
		if !res.NeedsReview || res.ReviewReasons[0] != "no_connection_evidence" {
			t.Fatalf("%s: %+v", name, res.ReviewReasons)
		}
		if res.Phase != PhaseWaiting || res.Speaker != "" {
			t.Fatalf("%s: nobody connected means nobody speaks: %v", name, res.Phase)
		}
	}
}

func TestDefaultGraceAndExplicitGrace(t *testing.T) {
	// A's join (provider -10) is received at 20, ten seconds after A's boundary at 10: with the default 30 s
	// grace A's turn starts at 20, the instant the evidence arrived; with a 5 s grace A is skipped at 15 and
	// speaks as attempt 2 from 20.
	in := baseInput()
	in.Connections = map[string][]Interval{"A": {{Start: at(-10), StartReceivedAt: atp(20)}}}
	in.Now = at(25)
	def, _ := Compute(in)
	in.Grace = dur(5)
	short, _ := Compute(in)
	find := func(r Result, attempt int) (SlotResult, bool) {
		for _, s := range r.Slots {
			if s.ID == "tA" && s.Attempt == attempt && s.Status != StatusSkipped {
				return s, true
			}
		}
		return SlotResult{}, false
	}
	d, ok1 := find(def, 1)
	s2, ok2 := find(short, 2)
	if !ok1 || !ok2 || !d.Start.Equal(at(20)) || !s2.Start.Equal(at(20)) || def.Speaker != "A" || short.Speaker != "A" {
		t.Fatalf("default: %+v short: %+v", def.Slots, short.Slots)
	}
	if _, ok := find(short, 1); ok {
		t.Fatal("with a 5 s grace the first attempt is skipped")
	}
}

func TestZeroLateTurnDurationGivesLateJoinersNoTurn(t *testing.T) {
	in := baseInput()
	in.Plan.LateTurnDuration = 0
	in.Now = at(50)
	res, err := Compute(in)
	if err != nil || len(res.Unscheduled) != 1 || res.Unscheduled[0] != "B" {
		t.Fatalf("%v %+v", err, res.Unscheduled)
	}
	for _, s := range res.Slots {
		if s.OwnerID == "B" {
			t.Fatalf("B got a slot: %+v", s)
		}
	}
}

func TestOnlyExpectedMembersGetTurnsObserversAreListed(t *testing.T) {
	in := baseInput()
	in.Connections["mentor"] = []Interval{{Start: at(-10)}}
	in.Now = at(50)
	res, err := Compute(in)
	if err != nil || len(res.Observers) != 1 || res.Observers[0] != "mentor" {
		t.Fatalf("%v %+v", err, res.Observers)
	}
	for _, s := range res.Slots {
		if s.OwnerID == "mentor" {
			t.Fatalf("observer got a slot: %+v", s)
		}
	}
	// an observer can still act (e.g. become master) but never speaks
	states := map[string]ExpectedState{}
	for _, e := range res.Expected {
		states[e.ID] = e.State
	}
	if states["A"] != StateConnected || len(res.Expected) != 2 {
		t.Fatalf("%+v", res.Expected)
	}
}

func TestNonTurnOwnerIsSpeaker(t *testing.T) {
	in := baseInput()
	in.Plan.Slots[0].OwnerID = "B"
	in.Now = at(5)
	res, _ := Compute(in)
	if res.Speaker != "B" {
		t.Fatalf("speaker %q", res.Speaker)
	}
}

func TestPlanWithoutClosingAnchorsToScheduledEnd(t *testing.T) {
	in := baseInput()
	in.Plan.Slots = in.Plan.Slots[:2]
	in.Plan.Slots[1].Duration = dur(500)
	in.Now = at(99)
	res, _ := Compute(in)
	if res.Speaker != "A" || res.Slots[1].End != at(100) || !res.Slots[1].Truncated {
		t.Fatalf("%+v", res.Slots)
	}
	in.Plan.Slots[1].Duration = dur(20) // plan ends at 30 without a closing slot
	res, _ = Compute(in)
	if res.StructuredEndedBy != "plan" || res.Phase != PhaseInformal {
		t.Fatalf("%v %v", res.StructuredEndedBy, res.Phase)
	}
}

func TestClosingLongerThanWindow(t *testing.T) {
	in := baseInput()
	in.Plan.Slots[2].Duration = dur(500)
	in.Now = at(5)
	res, _ := Compute(in)
	if res.Slots[len(res.Slots)-1].ID != "c" || res.Slots[len(res.Slots)-1].Status != StatusCurrent {
		t.Fatalf("closing must start at the window start: %+v", res.Slots)
	}
}

func TestOtherSlotKindsRunInOrderAndAreCutAtTheClosing(t *testing.T) {
	in := baseInput()
	in.Plan.Slots = []PlanSlot{{ID: "o", Kind: KindOpening, Duration: dur(10)}, {ID: "b", Kind: "break", Duration: dur(95)}, {ID: "tA", Kind: KindTurn, Duration: dur(10), OwnerID: "A"}, {ID: "c", Kind: KindClosing, Duration: dur(10)}}
	in.Now = at(50)
	res, _ := Compute(in)
	if res.Slots[1].ID != "b" || res.Slots[1].End != at(90) || !res.Slots[1].Truncated || res.Slots[2].Status != StatusDropped {
		t.Fatalf("%+v", res.Slots)
	}
	in.Plan.Slots[1].Duration = dur(300)
	in.Plan.Slots[2].Kind = "extra"
	res, _ = Compute(in)
	if res.Slots[2].Status != StatusCut && res.Slots[2].Status != StatusPending {
		t.Fatalf("%+v", res.Slots)
	}
}

func TestSkipOnNonTurnAndWithoutSlot(t *testing.T) {
	in := baseInput()
	in.Now = at(15)
	in.Adjustments = []Adjustment{
		{Seq: 1, Kind: AdjMasterSet, At: at(1), By: "B"},
		{Seq: 2, Kind: AdjSkip, At: at(2), By: "B"},   // opening is current
		{Seq: 3, Kind: AdjExtend, At: at(3), By: "B"}, // opening is current
		{Seq: 4, Kind: AdjPause, At: at(4), By: "B"},
	}
	res, _ := Compute(in)
	if len(res.Rejected) != 2 || res.Rejected[0].Err != ErrNotATurn || res.Rejected[1].Err != ErrNotATurn || !res.Paused {
		t.Fatalf("%+v", res.Rejected)
	}
	// no current slot: waiting
	in = baseInput()
	in.Connections = map[string][]Interval{"B": {{Start: at(-10)}}}
	in.Now = at(30)
	in.Adjustments = []Adjustment{
		{Seq: 1, Kind: AdjMasterSet, At: at(1), By: "B"},
		{Seq: 2, Kind: AdjPause, At: at(20), By: "B"},
		{Seq: 3, Kind: AdjSkip, At: at(21), By: "B"},
		{Seq: 4, Kind: AdjExtend, At: at(22), By: "B"},
	}
	res, _ = Compute(in)
	if res.Phase != PhaseWaiting || len(res.Rejected) != 3 || res.Rejected[0].Err != ErrNoCurrentSlot || res.Rejected[1].Err != ErrNoCurrentSlot || res.Rejected[2].Err != ErrNoCurrentSlot {
		t.Fatalf("%v %+v", res.Phase, res.Rejected)
	}
}

func TestMasterAbsentWhilePausedInWaiting(t *testing.T) {
	// a pause that survives into the waiting phase is lifted by the seat vacancy
	in := baseInput()
	in.Connections = map[string][]Interval{"A": {{Start: at(-10), End: atp(12)}}, "B": {{Start: at(-10), End: atp(25)}}}
	in.Now = at(80)
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(1), By: "B"}, {Seq: 2, Kind: AdjPause, At: at(11), By: "B"}}
	res, _ := Compute(in)
	if res.Master != "" || res.Paused {
		t.Fatalf("master=%q paused=%v", res.Master, res.Paused)
	}
}

func TestEarlyEndAfterLapseCanBeRequestedAgain(t *testing.T) {
	in := baseInput()
	in.Plan.Slots[1].Duration = dur(150)
	in.End, in.Now = at(300), at(130)
	in.Adjustments = []Adjustment{
		{Seq: 1, Kind: AdjEndEarlyRequest, At: at(11), By: "A"},
		{Seq: 2, Kind: AdjEndEarlyRequest, At: at(80), By: "B"},
		{Seq: 3, Kind: AdjEndEarlyApprove, At: at(85), By: "A"},
	}
	res, _ := Compute(in)
	if len(res.EarlyEnds) != 2 || res.EarlyEnds[0].Outcome != EarlyEndLapsed || res.EarlyEnds[1].Outcome != EarlyEndApproved {
		t.Fatalf("%+v %+v", res.EarlyEnds, res.Rejected)
	}
	// approval exactly at the lapse instant is still valid; one nanosecond later is not.
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjEndEarlyRequest, At: at(11), By: "A"}, {Seq: 2, Kind: AdjEndEarlyApprove, At: at(11).Add(EndEarlyLapse), By: "B"}}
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

func TestEarlyEndNobodyConnectedDoesNotPass(t *testing.T) {
	in := baseInput()
	in.End = at(500)
	in.Plan.Slots[1].Duration = dur(80)
	in.Connections = map[string][]Interval{"A": {{Start: at(-10), End: atp(50)}}, "B": {{Start: at(-10), End: atp(50)}}}
	in.Now = at(200)
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjEndEarlyRequest, At: at(40), By: "A"}}
	res, _ := Compute(in)
	if len(res.EarlyEnds) != 1 || res.EarlyEnds[0].Outcome != EarlyEndLapsed || res.StructuredEndedBy == "early_end" {
		t.Fatalf("%+v", res.EarlyEnds)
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

func TestAssertionAtBoundaryOfNotConnected(t *testing.T) {
	// review m9: A's interval [10,20) excludes 20, so a master volunteer at 20 is not_connected (not already_set).
	in := baseInput()
	in.Now = at(30)
	in.Connections = map[string][]Interval{"A": {{Start: at(0), End: atp(10)}, {Start: at(10), End: atp(20)}}, "B": {{Start: at(0)}}}
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(20), By: "A"}}
	res, _ := Compute(in)
	if len(res.Rejected) != 1 || res.Rejected[0].Err != ErrNotConnected {
		t.Fatalf("%+v", res.Rejected)
	}
	in.Adjustments[0].At = at(19.5)
	res, _ = Compute(in)
	if len(res.Rejected) != 0 || res.Master != "A" {
		t.Fatalf("%+v", res)
	}
}

// ---- properties -------------------------------------------------------------

func randomInput(r *rand.Rand) Input {
	ids := []string{"A", "B", "C", "D"}
	in := Input{Start: at(0), End: at(float64(300 + r.Intn(900))), Extension: dur(float64(r.Intn(2) * 120)), Grace: dur(float64(1 + r.Intn(40)))}
	in.Plan.LateTurnDuration = dur(30)
	in.Plan.MinTurn = dur(float64(r.Intn(40)))
	in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "open", Kind: KindOpening, Duration: dur(float64(20 + r.Intn(60)))})
	for _, id := range ids {
		in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "t" + id, Kind: KindTurn, Duration: dur(float64(30 + r.Intn(200))), OwnerID: id})
	}
	in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "close", Kind: KindClosing, Duration: dur(60)})
	in.Plan.Slots = withTopics(r, in.Plan.Slots, func() time.Duration { return dur(float64(30 + r.Intn(200))) })
	in.Connections = map[string][]Interval{}
	for _, id := range append(ids, "E") {
		for k := r.Intn(3); k > 0; k-- {
			s := float64(r.Intn(900) - 100)
			iv := Interval{Start: at(s), StartReceivedAt: atp(s + float64(r.Intn(80)))}
			if r.Intn(3) > 0 {
				e := s + float64(1+r.Intn(500))
				iv.End, iv.EndReceivedAt = atp(e), atp(e+float64(r.Intn(80)))
			}
			in.Connections[id] = append(in.Connections[id], iv)
		}
	}
	kinds := []AdjustmentKind{AdjMasterSet, AdjMasterRelease, AdjPause, AdjResume, AdjSkip, AdjExtend, AdjReorder, AdjEndEarlyRequest, AdjEndEarlyApprove, AdjDone, "bogus"}
	for i := r.Intn(12); i > 0; i-- {
		a := Adjustment{Seq: len(in.Adjustments) + 1, Kind: kinds[r.Intn(len(kinds))], At: at(float64(r.Intn(1300) - 50)), By: append(ids, "E", "Q")[r.Intn(6)]}
		if a.Kind == AdjReorder {
			a.Order = []string{"B", "C", "D"}[:r.Intn(4)]
		}
		in.Adjustments = append(in.Adjustments, a)
	}
	in.Now = at(float64(r.Intn(1700) - 100))
	return in
}

func cloneInput(in Input) Input {
	out := in
	out.Plan.Slots = append([]PlanSlot{}, in.Plan.Slots...)
	out.Connections = map[string][]Interval{}
	for id, ivs := range in.Connections {
		out.Connections[id] = append([]Interval{}, ivs...)
	}
	out.Adjustments = nil
	for _, a := range in.Adjustments {
		if a.Order != nil {
			a.Order = append([]string{}, a.Order...)
		}
		out.Adjustments = append(out.Adjustments, a)
	}
	return out
}

func TestRandomisedInvariants(t *testing.T) {
	r := rand.New(rand.NewSource(20261112))
	for n := 0; n < 3000; n++ {
		in := randomInput(r)
		snapshot := cloneInput(in)
		res, err := Compute(in)
		if err != nil {
			t.Fatalf("%v", err)
		}
		if !reflect.DeepEqual(in, snapshot) {
			t.Fatal("input was mutated")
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
		// the same pending turn never appears twice
		seen := map[string]bool{}
		for _, p := range res.Pending {
			if seen[p.SlotID] {
				t.Fatal("pending twice")
			}
			seen[p.SlotID] = true
		}
		// adjustments in the future do not change the result
		in2 := cloneInput(in)
		in2.Adjustments = append(in2.Adjustments, Adjustment{Seq: 1000, Kind: AdjPause, At: in.Now.Add(time.Second), By: "A"})
		res2, _ := Compute(in2)
		res2.NotYetEffective = res.NotYetEffective
		if !reflect.DeepEqual(res, res2) {
			t.Fatal("future adjustment changed the agenda")
		}
		// reload within 100 ms yields the same current slot unless a boundary lies in between
		in3 := cloneInput(in)
		in3.Now = in.Now.Add(100 * time.Millisecond)
		res3, _ := Compute(in3)
		if res.CurrentIndex >= 0 && res3.CurrentIndex >= 0 && res.Slots[res.CurrentIndex].End.After(in3.Now) &&
			res.Slots[res.CurrentIndex].ID != res3.Slots[res3.CurrentIndex].ID {
			t.Fatal("slot changed within the reload window")
		}
	}
}

// comparable strips the fields that legitimately depend on input order (indexes).
func comparable(r Result) any {
	rej := map[int]Error{}
	for _, x := range r.Rejected {
		rej[x.Seq] = x.Err
	}
	r.Rejected, r.NotYetEffective = nil, nil
	return struct {
		R   Result
		Rej map[int]Error
	}{r, rej}
}

func TestInputOrderDoesNotMatter(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for n := 0; n < 1500; n++ {
		in := randomInput(r)
		want, _ := Compute(in)
		shuffled := cloneInput(in)
		r.Shuffle(len(shuffled.Adjustments), func(i, j int) {
			shuffled.Adjustments[i], shuffled.Adjustments[j] = shuffled.Adjustments[j], shuffled.Adjustments[i]
		})
		for id := range shuffled.Connections {
			ivs := shuffled.Connections[id]
			r.Shuffle(len(ivs), func(i, j int) { ivs[i], ivs[j] = ivs[j], ivs[i] })
		}
		got, _ := Compute(shuffled)
		if !reflect.DeepEqual(comparable(want), comparable(got)) {
			t.Fatalf("input order changed the agenda\nwant %+v\n got %+v", want, got)
		}
	}
}

// truncateEvidence returns the evidence as it was known at instant k: later-received joins are
// dropped and later-received leaves are forgotten.
func truncateEvidence(in Input, k time.Time) Input {
	out := cloneInput(in)
	for id, ivs := range in.Connections {
		var keep []Interval
		for _, iv := range ivs {
			if iv.JoinReceived().After(k) {
				continue
			}
			if lr, ok := iv.LeaveReceived(); ok && lr.After(k) {
				iv.End, iv.EndReceivedAt = nil, nil
			}
			keep = append(keep, iv)
		}
		out.Connections[id] = keep
	}
	return out
}

func TestLateEvidenceExampleDoesNotFlipThePast(t *testing.T) {
	// B's join (provider 310) arrives at 400. The boundary 315 is decided at 345 (Grace) without B: the
	// timeline shows the wait at 335, and C from 345, never from 315.
	in := Input{Start: at(0), End: at(1200), Now: at(335),
		Plan:        Plan{Slots: []PlanSlot{{ID: "open", Kind: KindOpening, Duration: dur(60)}, {ID: "tA", Kind: KindTurn, Duration: dur(255), OwnerID: "A"}, {ID: "tB", Kind: KindTurn, Duration: dur(255), OwnerID: "B"}, {ID: "tC", Kind: KindTurn, Duration: dur(255), OwnerID: "C"}, {ID: "close", Kind: KindClosing, Duration: dur(120)}}},
		Connections: map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60), End: atp(100)}}, "C": {{Start: at(-60)}}}}
	before, _ := Compute(in)
	in.Connections["B"] = append(in.Connections["B"], Interval{Start: at(310), StartReceivedAt: atp(400)})
	in.Now = at(500)
	after, _ := Compute(in)
	var tc SlotResult
	for _, s := range after.Slots {
		if s.ID == "tC" {
			tc = s
		}
	}
	if before.Phase != PhaseWaiting || before.Speaker != "" || !before.Provisional || tc.Start != at(345) || after.Speaker != "B" && tc.Status != StatusDone && tc.Status != StatusCurrent {
		t.Fatalf("the decision was backdated: before=%+v tC=%+v", before.Phase, tc)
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
	if len(files) < 4 {
		t.Fatal("no source files found")
	}
}

var _ = sort.Strings

func TestSimultaneousLateJoinersAreOrderedByID(t *testing.T) {
	in := baseInput()
	in.Expected = []string{"B", "F", "E"}
	in.Plan.LateTurnDuration = dur(5)
	in.Connections = map[string][]Interval{"A": {{Start: at(-10)}}, "F": {{Start: at(2)}}, "E": {{Start: at(2)}}, "B": {{Start: at(1)}}}
	in.Now = at(11)
	res, _ := Compute(in)
	var late []string
	for _, p := range res.Pending {
		late = append(late, p.OwnerID)
	}
	if len(late) != 3 || late[0] != "B" || late[1] != "E" || late[2] != "F" {
		t.Fatalf("pending %v", late)
	}
	// the same joiners with no late turn are listed as unscheduled, in the same order
	in.Plan.LateTurnDuration = 0
	res, _ = Compute(in)
	if len(res.Unscheduled) != 3 || res.Unscheduled[0] != "B" || res.Unscheduled[1] != "E" || res.Unscheduled[2] != "F" {
		t.Fatalf("unscheduled %v", res.Unscheduled)
	}
}

func TestApprovalAfterTheProvisionalPassIsRecorded(t *testing.T) {
	in := baseInput()
	in.End = at(300)
	in.Plan.Slots[1].Duration = dur(150)
	in.Connections["X"] = []Interval{{Start: at(26)}}
	in.Now = at(100)
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjEndEarlyRequest, At: at(20), By: "A"}, {Seq: 2, Kind: AdjEndEarlyApprove, At: at(25), By: "B"},
		{Seq: 3, Kind: AdjEndEarlyApprove, At: at(28), By: "X"}}
	res, _ := Compute(in)
	if len(res.EarlyEnds) != 1 || res.EarlyEnds[0].Outcome != EarlyEndApproved || len(res.EarlyEnds[0].Approvals) != 3 || !res.EarlyEnds[0].ApprovedAt.Equal(at(25)) || !res.EarlyEnds[0].EffectiveAt.Equal(at(55)) {
		t.Fatalf("%+v", res.EarlyEnds)
	}
}

func TestBreakSlotBehindABlockedTurn(t *testing.T) {
	in := baseInput()
	in.Plan.Slots = []PlanSlot{{ID: "o", Kind: KindOpening, Duration: dur(10)}, {ID: "tA", Kind: KindTurn, Duration: dur(10), OwnerID: "A"},
		{ID: "brk", Kind: "break", Duration: dur(5)}, {ID: "c", Kind: KindClosing, Duration: dur(10)}}
	in.Connections = map[string][]Interval{"B": {{Start: at(-10)}}}
	in.Now = at(20)
	res, _ := Compute(in)
	if res.Phase != PhaseWaiting || res.Waiting == nil || res.Waiting.Reason != WaitGrace || len(res.Waiting.For) != 1 || res.Waiting.For[0] != "A" {
		t.Fatalf("%v %+v", res.Phase, res.Waiting)
	}
}

// MA2: the timeline version changes when a late joiner is appended (any slot-list change).
func TestVersionChangesWhenALateJoinerIsAppended(t *testing.T) {
	in := baseInput()
	in.Connections = map[string][]Interval{"A": {{Start: at(-10)}}}
	in.End = at(300)
	in.Now = at(20)
	before, _ := Compute(in)
	in.Connections["B"] = []Interval{{Start: at(5), StartReceivedAt: atp(15)}}
	after, _ := Compute(in)
	if after.Version <= before.Version || len(after.Slots) != len(before.Slots)+1 {
		t.Fatalf("version %d -> %d, slots %d -> %d", before.Version, after.Version, len(before.Slots), len(after.Slots))
	}
}
