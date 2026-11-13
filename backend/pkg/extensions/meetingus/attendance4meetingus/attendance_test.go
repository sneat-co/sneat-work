package attendance4meetingus

import (
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var epoch = time.Date(2026, 11, 12, 19, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return epoch.Add(time.Duration(sec) * time.Second) }
func atp(sec int) *time.Time {
	t := at(sec)
	return &t
}
func iv(a, b int) Interval { return Interval{Start: at(a), End: atp(b)} }

// ---- golden vectors -------------------------------------------------------

type vSpan struct {
	StartSec int  `json:"startSec"`
	EndSec   *int `json:"endSec"`
}
type vParticipant struct {
	ID                string  `json:"id"`
	Connections       []vSpan `json:"connections"`
	Waiting           []vSpan `json:"waiting"`
	EventsComplete    bool    `json:"eventsComplete"`
	AnalyticsComplete bool    `json:"analyticsComplete"`
}
type vJoin struct {
	AtSec        int       `json:"atSec"`
	Others       []string  `json:"others"`
	Simultaneous *[]string `json:"simultaneous"`
	RemainingSec *int      `json:"remainingSec"`
}
type vFacts struct {
	ConnectedSec              int      `json:"connectedSec"`
	LowerBoundSec             *int     `json:"lowerBoundSec"`
	FirstJoinSec              *int     `json:"firstJoinSec"`
	LastLeaveSec              *int     `json:"lastLeaveSec"`
	RawFirstJoinSec           *int     `json:"rawFirstJoinSec"`
	RawLastLeaveSec           *int     `json:"rawLastLeaveSec"`
	WaitingSec                int      `json:"waitingSec"`
	NeedsReview               bool     `json:"needsReview"`
	Reasons                   []string `json:"reasons"`
	Joins                     []vJoin  `json:"joins"`
	ConnectedAtEarlyEnd       *bool    `json:"connectedAtEarlyEnd"`
	ConnectedAfterEarlyEndSec *int     `json:"connectedAfterEarlyEndSec"`
}
type vEarly struct {
	AtSec                 int      `json:"atSec"`
	Approvers             []string `json:"approvers"`
	ConnectedAtEnd        []string `json:"connectedAtEnd"`
	MissingApprovals      []string `json:"missingApprovals"`
	ApproversNotConnected []string `json:"approversNotConnected"`
	Unanimous             bool     `json:"unanimous"`
	NeedsReview           bool     `json:"needsReview"`
	Reasons               []string `json:"reasons"`
}
type vector struct {
	Name  string `json:"name"`
	Input struct {
		StartSec     int            `json:"startSec"`
		EndSec       int            `json:"endSec"`
		Roster       []string       `json:"roster"`
		Participants []vParticipant `json:"participants"`
		EarlyEnd     *struct {
			AtSec     int      `json:"atSec"`
			Approvers []string `json:"approvers"`
		} `json:"earlyEnd"`
	} `json:"input"`
	Expect struct {
		NeedsReview  *bool             `json:"needsReview"`
		EarlyEnd     *vEarly           `json:"earlyEnd"`
		Participants map[string]vFacts `json:"participants"`
		Order        []string          `json:"order"`
	} `json:"expect"`
}

func spans(in []vSpan) []Interval {
	out := []Interval{}
	for _, s := range in {
		i := Interval{Start: at(s.StartSec)}
		if s.EndSec != nil {
			i.End = atp(*s.EndSec)
		}
		out = append(out, i)
	}
	return out
}

func sec(t *time.Time) *int {
	if t == nil {
		return nil
	}
	s := int(t.Sub(epoch) / time.Second)
	return &s
}

func nz(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func TestGoldenVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Epoch   string   `json:"epoch"`
		Vectors []vector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file.Epoch != epoch.Format(time.RFC3339) {
		t.Fatalf("epoch %s", file.Epoch)
	}
	for _, v := range file.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			in := Input{Start: at(v.Input.StartSec), End: at(v.Input.EndSec), Roster: v.Input.Roster}
			for _, p := range v.Input.Participants {
				in.Participants = append(in.Participants, Participant{ID: p.ID, Connections: spans(p.Connections), Waiting: spans(p.Waiting),
					Completeness: Completeness{EventsComplete: p.EventsComplete, AnalyticsComplete: p.AnalyticsComplete}})
			}
			if e := v.Input.EarlyEnd; e != nil {
				in.EarlyEnd = &EarlyEnd{At: at(e.AtSec), Approvers: e.Approvers}
			}
			res, err := Compute(in)
			if err != nil {
				t.Fatal(err)
			}
			if v.Expect.NeedsReview != nil && res.NeedsReview != *v.Expect.NeedsReview {
				t.Errorf("needsReview %v", res.NeedsReview)
			}
			if x := v.Expect.EarlyEnd; x != nil {
				g := res.EarlyEnd
				if g == nil {
					t.Fatal("no early end")
				}
				got := vEarly{AtSec: *sec(&g.At), Approvers: g.Approvers, ConnectedAtEnd: g.ConnectedAtEnd, MissingApprovals: g.MissingApprovals,
					ApproversNotConnected: g.ApproversNotConnected, Unanimous: g.Unanimous, NeedsReview: g.NeedsReview, Reasons: reasonStrings(g.ReviewReasons)}
				if !reflect.DeepEqual(got, *x) {
					t.Errorf("early end\n got %+v\nwant %+v", got, *x)
				}
			}
			if v.Expect.Order != nil {
				var ids []string
				for _, f := range res.Participants {
					ids = append(ids, f.ID)
				}
				if !reflect.DeepEqual(ids, v.Expect.Order) {
					t.Errorf("order %v", ids)
				}
			}
			byID := map[string]Facts{}
			for _, f := range res.Participants {
				byID[f.ID] = f
			}
			for id, want := range v.Expect.Participants {
				f, ok := byID[id]
				if !ok {
					t.Fatalf("missing %s", id)
				}
				got := vFacts{ConnectedSec: int(f.Connected / time.Second), FirstJoinSec: sec(f.FirstJoin), LastLeaveSec: sec(f.LastLeave),
					WaitingSec: int(f.WaitingTotal / time.Second), NeedsReview: f.NeedsReview, Reasons: reasonStrings(f.ReviewReasons), Joins: []vJoin{}}
				for idx, j := range f.Joins {
					vj := vJoin{AtSec: *sec(&j.At), Others: nz(j.OthersConnected)}
					if idx < len(want.Joins) {
						if want.Joins[idx].RemainingSec != nil {
							r := int(j.RemainingToEnd / time.Second)
							vj.RemainingSec = &r
						}
						if want.Joins[idx].Simultaneous != nil {
							sm := nz(j.Simultaneous)
							vj.Simultaneous = &sm
						}
					}
					got.Joins = append(got.Joins, vj)
				}
				if want.LowerBoundSec != nil {
					lb := int(f.ConnectedLowerBound / time.Second)
					got.LowerBoundSec = &lb
				}
				if want.RawFirstJoinSec != nil {
					got.RawFirstJoinSec = sec(f.RawFirstJoin)
				}
				if want.RawLastLeaveSec != nil || (want.RawFirstJoinSec != nil && f.RawLastLeave == nil) {
					got.RawLastLeaveSec = sec(f.RawLastLeave)
				}
				if want.ConnectedAtEarlyEnd != nil {
					b := f.ConnectedAtEarlyEnd
					got.ConnectedAtEarlyEnd = &b
				}
				if want.ConnectedAfterEarlyEndSec != nil {
					s := int(f.ConnectedAfterEarlyEnd / time.Second)
					got.ConnectedAfterEarlyEndSec = &s
				}
				if !reflect.DeepEqual(got, want) {
					gj, _ := json.Marshal(got)
					wj, _ := json.Marshal(want)
					t.Errorf("%s\n got %s\nwant %s", id, gj, wj)
				}
			}
		})
	}
}

func reasonStrings(rs []ReviewReason) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, string(r))
	}
	return out
}

// ---- errors and edge cases -----------------------------------------------

func TestComputeErrors(t *testing.T) {
	good := Input{Start: at(0), End: at(100)}
	tests := []struct {
		name string
		in   Input
		want Error
	}{
		{"empty window", Input{Start: at(5), End: at(5)}, ErrInvalidWindow},
		{"inverted window", Input{Start: at(9), End: at(5)}, ErrInvalidWindow},
		{"empty id", Input{Start: at(0), End: at(9), Participants: []Participant{{}}}, ErrEmptyParticipantID},
		{"empty roster id", Input{Start: at(0), End: at(9), Roster: []string{""}}, ErrEmptyParticipantID},
		{"early end before", Input{Start: at(0), End: at(9), EarlyEnd: &EarlyEnd{At: at(-1)}}, ErrEarlyEndOutsideWindow},
		{"early end at end", Input{Start: at(0), End: at(9), EarlyEnd: &EarlyEnd{At: at(9)}}, ErrEarlyEndOutsideWindow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Compute(tt.in)
			if !errors.Is(err, tt.want) || err.Error() != string(tt.want) {
				t.Fatalf("got %v want %v", err, tt.want)
			}
		})
	}
	if res, err := Compute(good); err != nil || len(res.Participants) != 0 || res.NeedsReview {
		t.Fatalf("empty input: %+v %v", res, err)
	}
}

func TestMergeIntervalsTable(t *testing.T) {
	open := Interval{Start: at(50)}
	tests := []struct {
		name string
		in   []Interval
		want []Interval
	}{
		{"nil", nil, []Interval{}},
		{"single", []Interval{iv(0, 10)}, []Interval{iv(0, 10)}},
		{"zero length and reversed dropped", []Interval{iv(5, 5), iv(9, 3)}, []Interval{}},
		{"overlap", []Interval{iv(0, 10), iv(5, 15)}, []Interval{iv(0, 15)}},
		{"contained", []Interval{iv(0, 20), iv(5, 15)}, []Interval{iv(0, 20)}},
		{"touching", []Interval{iv(0, 10), iv(10, 20)}, []Interval{iv(0, 20)}},
		{"gap", []Interval{iv(0, 10), iv(11, 20)}, []Interval{iv(0, 10), iv(11, 20)}},
		{"unsorted dup", []Interval{iv(11, 20), iv(0, 10), iv(0, 10)}, []Interval{iv(0, 10), iv(11, 20)}},
		{"same start different end", []Interval{iv(0, 20), iv(0, 10)}, []Interval{iv(0, 20)}},
		{"open swallows later", []Interval{iv(60, 70), open, iv(55, 56)}, []Interval{open}},
		{"open merges earlier overlapping", []Interval{iv(40, 55), open}, []Interval{{Start: at(40)}}},
		{"open same start as closed", []Interval{iv(50, 60), open}, []Interval{open}},
		{"closed absorbs closed then open", []Interval{iv(0, 10), iv(5, 8), open}, []Interval{iv(0, 10), open}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MergeIntervals(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

func TestClipIntervals(t *testing.T) {
	got := ClipIntervals([]Interval{iv(-10, 5), iv(8, 30), {Start: at(40)}, iv(-5, -1)}, at(0), at(20))
	want := []Interval{iv(0, 5), iv(8, 20)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	got = ClipIntervals([]Interval{{Start: at(10)}}, at(0), at(20))
	if !reflect.DeepEqual(got, []Interval{iv(10, 20)}) {
		t.Fatalf("open: %v", got)
	}
}

func TestEarlyEndDoesNotShortenWindow(t *testing.T) {
	in := Input{Start: at(0), End: at(1200), EarlyEnd: &EarlyEnd{At: at(240)},
		Participants: []Participant{{ID: "A", Connections: []Interval{iv(0, 100), iv(500, 800)}}}}
	res, _ := Compute(in)
	if res.Participants[0].Connected != 400*time.Second {
		t.Fatalf("connected %v", res.Participants[0].Connected)
	}
}

func earlyEndFact(t *testing.T, e EarlyEnd, conns map[string][]Interval) *EarlyEndFact {
	var ps []Participant
	for _, id := range []string{"A", "B", "C"} {
		ps = append(ps, Participant{ID: id, Connections: conns[id], Completeness: Completeness{EventsComplete: true, AnalyticsComplete: true}})
	}
	res, err := Compute(Input{Start: at(0), End: at(1200), Participants: ps, EarlyEnd: &e})
	if err != nil {
		t.Fatal(err)
	}
	return res.EarlyEnd
}

// D-155 (a) with Grace: a participant who left less than Grace before the vote still counts as a voter.
func TestEarlyEndVotersIncludeARecentLeaver(t *testing.T) {
	conns := map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60)}}, "C": {iv(-60, 245)}}
	f := earlyEndFact(t, EarlyEnd{At: at(250), Approvers: []string{"A", "B"}}, conns)
	if f.Unanimous || len(f.ConnectedAtEnd) != 3 || f.MissingApprovals[0] != "C" {
		t.Fatalf("default grace: %+v", f)
	}
	f = earlyEndFact(t, EarlyEnd{At: at(250), Approvers: []string{"A", "B"}, Grace: 2 * time.Second}, conns)
	if !f.Unanimous || len(f.ConnectedAtEnd) != 2 {
		t.Fatalf("2 s grace: %+v", f)
	}
}

// MA1: a difference between the agenda's voters and the voters derived from complete evidence flags review.
func TestEarlyEndMismatchWithTheAgenda(t *testing.T) {
	conns := map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60)}}, "C": {{Start: at(245)}}}
	base := EarlyEnd{At: at(250), Approvers: []string{"A", "B"}}
	check := func(agenda []string, want bool) {
		e := base
		e.AgendaVoters = agenda
		f := earlyEndFact(t, e, conns)
		got := false
		for _, r := range f.ReviewReasons {
			got = got || r == ReasonEarlyEndMismatch
		}
		if got != want || f.NeedsReview != want {
			t.Fatalf("agenda %v: reasons %v", agenda, f.ReviewReasons)
		}
	}
	check(nil, false)                          // the agenda's voters are not supplied
	check([]string{"A", "B", "C"}, false)      // agreement
	check([]string{"C", "B", "A", "A"}, false) // order and duplicates do not matter
	check([]string{"A", "B"}, true)            // the agenda never saw C join (late evidence)
	check([]string{"A", "B", "D"}, true)       // same size, different member
	check([]string{}, true)
}

func TestWaitingNeverCountedAsConnected(t *testing.T) {
	in := Input{Start: at(0), End: at(100), Participants: []Participant{{ID: "A", Waiting: []Interval{iv(0, 50)}, Completeness: Completeness{true, true}}}}
	res, _ := Compute(in)
	f := res.Participants[0]
	if f.Connected != 0 || f.WaitingTotal != 50*time.Second || f.FirstJoin != nil {
		t.Fatalf("%+v", f)
	}
}

// ---- property tests -------------------------------------------------------

func randIntervals(r *rand.Rand, n int) []Interval {
	out := make([]Interval, 0, n)
	for i := 0; i < n; i++ {
		a := r.Intn(1400) - 100
		switch r.Intn(6) {
		case 0:
			out = append(out, Interval{Start: at(a)})
		case 1:
			out = append(out, iv(a, a-r.Intn(50))) // zero or reversed
		default:
			out = append(out, iv(a, a+r.Intn(300)))
		}
	}
	return out
}

func TestProperties(t *testing.T) {
	r := rand.New(rand.NewSource(20261112))
	for i := 0; i < 500; i++ {
		in := randIntervals(r, r.Intn(10))
		m := MergeIntervals(in)
		// idempotent
		if !reflect.DeepEqual(MergeIntervals(m), m) {
			t.Fatalf("not idempotent %v", in)
		}
		// order independent
		sh := append([]Interval(nil), in...)
		r.Shuffle(len(sh), func(a, b int) { sh[a], sh[b] = sh[b], sh[a] })
		if !reflect.DeepEqual(MergeIntervals(sh), m) {
			t.Fatalf("order dependent %v", in)
		}
		// duplicates add nothing
		if !reflect.DeepEqual(MergeIntervals(append(append([]Interval(nil), in...), in...)), m) {
			t.Fatalf("duplicates changed result")
		}
		// disjoint and sorted
		for j := 1; j < len(m); j++ {
			if m[j-1].End == nil || !m[j-1].End.Before(m[j].Start) {
				t.Fatalf("not disjoint %v", m)
			}
		}
		// clipping never exceeds the window and the total equals the window-bounded union
		start, end := at(0), at(1200)
		res, err := Compute(Input{Start: start, End: end, Participants: []Participant{{ID: "A", Connections: in}}})
		if err != nil {
			t.Fatal(err)
		}
		f := res.Participants[0]
		if f.Connected < 0 || f.Connected > end.Sub(start) {
			t.Fatalf("connected %v exceeds window", f.Connected)
		}
		for _, c := range f.Merged {
			if c.Start.Before(start) || c.End.After(end) {
				t.Fatalf("merged outside window %v", c)
			}
		}
		if f.ConnectedLowerBound > f.Connected {
			t.Fatalf("lower bound %v exceeds connected %v", f.ConnectedLowerBound, f.Connected)
		}
		// second-resolution brute force oracle
		covered := 0
		for s := 0; s < 1200; s++ {
			for _, x := range in {
				if x.End == nil && !at(s).Before(x.Start) || x.End != nil && !at(s).Before(x.Start) && at(s).Before(*x.End) {
					covered++
					break
				}
			}
		}
		if f.Connected != time.Duration(covered)*time.Second {
			t.Fatalf("oracle %d vs %v for %v", covered, f.Connected, in)
		}
		// participant order does not change per-participant facts
		other := randIntervals(r, 4)
		snapshot := make([]Interval, len(in))
		copy(snapshot, in)
		a, _ := Compute(Input{Start: start, End: end, Participants: []Participant{{ID: "A", Connections: in}, {ID: "B", Connections: other}}})
		if !reflect.DeepEqual(snapshot, in) {
			t.Fatal("input was mutated")
		}
		b, _ := Compute(Input{Start: start, End: end, Participants: []Participant{{ID: "B", Connections: other}, {ID: "A", Connections: sh}}})
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("participant order or interval order changed facts")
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
	if len(files) == 0 {
		t.Fatal("no source files found")
	}
}
