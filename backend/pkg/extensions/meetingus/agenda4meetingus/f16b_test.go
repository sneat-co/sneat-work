package agenda4meetingus

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// ---- population vectors (PresentAtStart, SpeakingOrder) --------------------

//go:generate python3 testdata/gen_population.py testdata/population.json

func TestPopulationVectorsAreReproducible(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	out := filepath.Join(t.TempDir(), "population.json")
	if b, err := exec.Command(py, "testdata/gen_population.py", out).CombinedOutput(); err != nil {
		t.Fatalf("generator failed: %v\n%s", err, b)
	}
	got, _ := os.ReadFile(out)
	if *updateVectors {
		if err := os.WriteFile("testdata/population.json", got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, _ := os.ReadFile("testdata/population.json")
	if !bytes.Equal(got, want) {
		t.Fatal("testdata/population.json is stale: run go generate (or go test -run TestPopulationVectorsAreReproducible -update)")
	}
}

func TestPopulationVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/population.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		ShuffleKeys []struct {
			Seed, ID, Key string
		} `json:"shuffleKeys"`
		SpeakingOrder []struct {
			Name    string   `json:"name"`
			Present []string `json:"present"`
			Saved   []string `json:"saved"`
			Seed    string   `json:"seed"`
			Order   []string `json:"order"`
		} `json:"speakingOrder"`
		PresentAtStart []struct {
			Name        string             `json:"name"`
			StartSec    float64            `json:"startSec"`
			GraceSec    float64            `json:"graceSec"`
			Connections map[string][]vConn `json:"connections"`
			Present     []string           `json:"present"`
		} `json:"presentAtStart"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.ShuffleKeys) == 0 || len(file.SpeakingOrder) < 5 || len(file.PresentAtStart) < 10 {
		t.Fatal("population vectors missing")
	}
	for _, k := range file.ShuffleKeys {
		if got := ShuffleKey(k.Seed, k.ID); got != k.Key {
			t.Errorf("ShuffleKey(%q,%q) = %s, want %s", k.Seed, k.ID, got, k.Key)
		}
	}
	for _, v := range file.SpeakingOrder {
		if got := SpeakingOrder(v.Present, v.Saved, v.Seed); !reflect.DeepEqual(got, v.Order) {
			t.Errorf("%s: order %v, want %v", v.Name, got, v.Order)
		}
	}
	tp := func(sec *float64) *time.Time {
		if sec == nil {
			return nil
		}
		x := at(*sec)
		return &x
	}
	for _, v := range file.PresentAtStart {
		conns := map[string][]Interval{}
		for id, cs := range v.Connections {
			for _, c := range cs {
				conns[id] = append(conns[id], Interval{Start: at(c.StartSec), End: tp(c.EndSec), StartReceivedAt: tp(c.StartRecvSec), EndReceivedAt: tp(c.EndRecvSec)})
			}
		}
		if got := PresentAtStart(conns, at(v.StartSec), dur(v.GraceSec)); !reflect.DeepEqual(got, v.Present) {
			t.Errorf("%s: present %v, want %v", v.Name, got, v.Present)
		}
	}
}

func TestEvidenceAt(t *testing.T) {
	conns := map[string][]Interval{
		"A": {{Start: at(0), End: atp(50), EndReceivedAt: atp(120)}, {Start: at(200)}},
		"B": {{Start: at(0), StartReceivedAt: atp(150)}},
		"C": {{Start: at(10), End: atp(20)}},
	}
	got := EvidenceAt(conns, at(100))
	want := map[string][]Interval{"A": {{Start: at(0)}}, "C": {{Start: at(10), End: atp(20)}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if conns["A"][0].End == nil {
		t.Fatal("input modified")
	}
}

// ---- eligibility, done, decline ------------------------------------------

func roster4() Input {
	in := Input{Start: at(0), End: at(1200), Now: at(400)}
	in.Plan.Slots = []PlanSlot{{ID: "open", Kind: KindOpening, Duration: dur(60)},
		{ID: "tA", Kind: KindTurn, Duration: dur(200), OwnerID: "A"}, {ID: "tB", Kind: KindTurn, Duration: dur(200), OwnerID: "B"},
		{ID: "close", Kind: KindClosing, Duration: dur(120)}}
	in.Connections = map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60)}}, "M": {{Start: at(-60)}}}
	return in
}

func TestNilRestrictionsKeepEveryKnownParticipant(t *testing.T) {
	in := roster4()
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(10), By: "M"}, {Seq: 2, Kind: AdjEndEarlyRequest, At: at(100), By: "M"}}
	res, _ := Compute(in)
	if res.Master != "M" || len(res.Rejected) != 0 || !reflect.DeepEqual(res.EarlyEnds[0].Voters, []string{"A", "B", "M"}) {
		t.Fatalf("master %q rejected %+v early %+v", res.Master, res.Rejected, res.EarlyEnds)
	}
	in.Voters, in.MasterEligible = []string{}, []string{}
	res, _ = Compute(in)
	if res.Master != "" || len(res.Rejected) != 2 || res.Rejected[0].Err != ErrNotEligible || res.Rejected[1].Err != ErrNotVoter {
		t.Fatalf("empty sets must refuse everyone: %+v", res.Rejected)
	}
}

func TestDoneAndDeclineRefusals(t *testing.T) {
	in := roster4()
	in.Connections["B"] = []Interval{{Start: at(-60), End: atp(100)}}
	in.Adjustments = []Adjustment{
		{Seq: 1, Kind: AdjEndEarlyRequest, At: at(70), By: "A"},
		{Seq: 2, Kind: AdjEndEarlyDecline, At: at(71), By: "A"},  // the requester already approved
		{Seq: 3, Kind: AdjDone, At: at(80), By: "B"},             // A's turn
		{Seq: 4, Kind: AdjDone, At: at(300), By: "A"},            // B's turn was skipped (absent): waiting, no current slot
		{Seq: 5, Kind: AdjEndEarlyDecline, At: at(301), By: "A"}, // the request lapsed at 130
	}
	in.Now = at(1210)
	res, _ := Compute(in)
	want := []Error{ErrAlreadyApproved, ErrNotSpeaker, ErrNoCurrentSlot, ErrEndEarlyLapsed}
	if len(res.Rejected) != len(want) {
		t.Fatalf("rejected %+v", res.Rejected)
	}
	for i, w := range want {
		if res.Rejected[i].Err != w {
			t.Fatalf("rejected %+v", res.Rejected)
		}
	}
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjDone, At: at(1190), By: "A"}}
	in.Plan.Slots = in.Plan.Slots[:2] // A's turn only, no closing: the plan ends at 260
	res, _ = Compute(in)
	if len(res.Rejected) != 1 || res.Rejected[0].Err != ErrStructuredEnded {
		t.Fatalf("rejected %+v", res.Rejected)
	}
}

// ---- version as a change detector -----------------------------------------

// stripped is the timeline without the fields that tick with the clock.
func stripped(t *testing.T, res Result) string {
	t.Helper()
	tl := res.Timeline()
	tl.ServerNow, tl.EffectiveNow, tl.SlotElapsedMs, tl.SlotRemainingMs, tl.MeetingElapsedMs, tl.MeetingRemainingMs = "", "", 0, 0, 0, 0
	b, err := json.Marshal(tl)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestEqualVersionMeansEqualTimeline: two readers in a row (the later one with a later clock and the
// evidence received by then) that get the same timelineVersion get the same timeline, ticking
// clocks aside, so a client may skip re-rendering on an unchanged version.
func TestEqualVersionMeansEqualTimeline(t *testing.T) {
	r := rand.New(rand.NewSource(16016))
	pairs, same := 0, 0
	for n := 0; n < 1500; n++ {
		in := advInput(r)
		in.Voters = []string{"A", "B", "C", "D", "E"}
		if r.Intn(2) == 0 {
			in.Voters = nil
		}
		in.Now = at(1500)
		var prev Result
		var prevS string
		for sec := -60.0; sec <= 1500; sec += 10 {
			res := readerAt(in, at(sec))
			s := stripped(t, res)
			if sec > -60 {
				pairs++
				if res.Version == prev.Version {
					same++
					if s != prevS {
						t.Fatalf("version %d unchanged from %v to %v but the timeline changed\nbefore %s\nafter  %s\ninput %s",
							res.Version, sec-10, sec, prevS, s, dumpInput(in))
					}
				}
			}
			prev, prevS = res, s
		}
	}
	if pairs < 100000 || same < 10000 {
		t.Fatalf("property exercised too rarely: %d pairs, %d unchanged", pairs, same)
	}
}
