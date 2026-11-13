package agenda4meetingus

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"
)

// topicOwners: no owner, turn owners, an observer (F) or late joiner (E), and an id without evidence (T).
var topicOwners = []string{"", "A", "D", "E", "F", "T"}

// withTopics (T1) leaves the plan as it is, mixes 1-3 topics into the turns at random plan positions,
// or replaces the turns by topics (a plan with zero turns). The first and the last slot stay in place.
func withTopics(r *rand.Rand, slots []PlanSlot, duration func() time.Duration) []PlanSlot {
	mode := r.Intn(3)
	if mode == 0 {
		return slots
	}
	body := slices.Clone(slots[1 : len(slots)-1])
	if mode == 2 {
		body = nil
	}
	for k := 1 + r.Intn(3); k > 0; k-- {
		tp := PlanSlot{ID: fmt.Sprintf("k%d", k), Kind: KindTopic, Duration: duration(), OwnerID: topicOwners[r.Intn(len(topicOwners))], Title: fmt.Sprintf("Topic %d", k)}
		body = slices.Insert(body, r.Intn(len(body)+1), tp)
	}
	return append(append([]PlanSlot{slots[0]}, body...), slots[len(slots)-1])
}

// advInput is the adversarial generator for the finality properties: a coarse 30 s grid (many equal
// timestamps), received times equal to, 30 s before, or up to 720 s after the provider time, leaves
// received before joins, duplicate sessions, observers, random adjustments (pause, resume, skip,
// extend, reorder, early end, master changes) and topics (T1: none, mixed with the turns, or a
// topics-only plan; owners empty, a turn owner, an observer or an unknown id).
func advInput(r *rand.Rand) Input {
	grid := func(n int) float64 { return float64(r.Intn(n)) * 30 }
	ids := []string{"A", "B", "C", "D"}
	in := Input{Start: at(0), End: at(1200), Extension: dur(300), Grace: dur(30), Expected: []string{"E"}}
	in.Plan.LateTurnDuration = dur(float64(r.Intn(2) * 90))
	in.Plan.MinTurn = dur(float64(r.Intn(3) * 30))
	in.Plan.MaxPause = dur(float64(r.Intn(3) * 150))
	in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "open", Kind: KindOpening, Duration: dur(60)})
	for _, id := range ids {
		in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "t" + id, Kind: KindTurn, Duration: dur(float64(60 + 30*r.Intn(8))), OwnerID: id})
	}
	in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "close", Kind: KindClosing, Duration: dur(120)})
	in.Plan.Slots = withTopics(r, in.Plan.Slots, func() time.Duration { return dur(float64(60 + 30*r.Intn(8))) })
	in.Connections = map[string][]Interval{}
	all := append(ids, "E", "F")
	for _, id := range all {
		for k := r.Intn(4); k > 0; k-- {
			s := grid(40) - 120
			var recv float64
			switch r.Intn(5) {
			case 0:
				recv = s
			case 1:
				recv = s - 30
			case 2:
				recv = s + grid(25)
			default:
				recv = s + 30*float64(r.Intn(2))
			}
			iv := Interval{Start: at(s), StartReceivedAt: atp(recv)}
			if r.Intn(3) > 0 {
				e := s + 30 + grid(20)
				er := e + 30*float64(r.Intn(3))
				if r.Intn(5) == 0 {
					er = recv - 30
				}
				iv.End, iv.EndReceivedAt = atp(e), atp(er)
			}
			in.Connections[id] = append(in.Connections[id], iv)
			if r.Intn(4) == 0 {
				in.Connections[id] = append(in.Connections[id], iv)
			}
		}
	}
	kinds := []AdjustmentKind{AdjMasterSet, AdjMasterRelease, AdjPause, AdjResume, AdjSkip, AdjExtend, AdjReorder, AdjEndEarlyRequest, AdjEndEarlyApprove, AdjDone}
	for i := r.Intn(10); i > 0; i-- {
		a := Adjustment{Seq: len(in.Adjustments) + 1, Kind: kinds[r.Intn(len(kinds))], At: at(grid(40)), By: all[r.Intn(6)]}
		if a.Kind == AdjReorder {
			a.Order = []string{"B", "C", "D"}[:r.Intn(4)]
		}
		in.Adjustments = append(in.Adjustments, a)
	}
	in.Now = at(grid(50))
	return in
}

// keyed indexes slots by (id, attempt): the identity is unique, the occurrence suffix only keeps a
// regression from silently overwriting a duplicate.
func keyed(res Result) map[string]SlotResult {
	m := map[string]SlotResult{}
	n := map[string]int{}
	for _, s := range res.Slots {
		k := fmt.Sprintf("%s#%d", s.ID, s.Attempt)
		n[k]++
		m[fmt.Sprintf("%s/%d", k, n[k])] = s
	}
	return m
}

func dumpInput(in Input) string {
	j, _ := json.Marshal(in)
	return string(j)
}

func readerAt(in Input, k time.Time) Result {
	v := truncateEvidence(in, k)
	v.Now = k
	res, _ := Compute(v)
	return res
}

// TestFinalNeverChangesForLaterReaders: a slot a reader was shown as final never changes for a reader
// with a later clock and a longer evidence prefix (prefixes ordered by received time).
func TestFinalNeverChangesForLaterReaders(t *testing.T) {
	r := rand.New(rand.NewSource(424242))
	checked, fails := 0, 0
	for n := 0; n < 12000 && fails < 3; n++ {
		in := advInput(r)
		for _, ks := range []float64{0, 60, 150, 300, 600, 900} {
			k1 := at(ks)
			if k1.After(in.Now) {
				continue
			}
			a := readerAt(in, k1)
			for _, k2s := range []float64{ks + 30, ks + 300} {
				k2 := at(k2s)
				if k2.After(in.Now) {
					k2 = in.Now
				}
				b := readerAt(in, k2)
				bm := keyed(b)
				for key, s := range keyed(a) {
					if !s.Final {
						continue
					}
					checked++
					l, ok := bm[key]
					if !ok || !l.Start.Equal(s.Start) || l.Late != s.Late || l.OwnerID != s.OwnerID ||
						(s.Status != StatusCurrent && (!l.End.Equal(s.End) || l.SkipReason != s.SkipReason || l.Status != s.Status)) {
						fails++
						t.Errorf("final slot changed k1=%v k2=%v key=%s\nshort %+v\nlater %+v\ninput %s", ks, k2.Sub(epoch).Seconds(), key, s, l, dumpInput(in))
						break
					}
				}
			}
		}
	}
	if checked < 100000 {
		t.Fatalf("property exercised too rarely: %d final slots", checked)
	}
	t.Logf("checked %d final slots", checked)
}

// TestNoBackdating: every final slot that ran was shown as the current slot, starting at that
// instant, to a reader at the slot's start with the evidence known then (adjustments included).
func TestNoBackdating(t *testing.T) {
	r := rand.New(rand.NewSource(777))
	fails, checked := 0, 0
	for n := 0; n < 12000 && fails < 3; n++ {
		in := advInput(r)
		res, _ := Compute(in)
		for _, s := range res.Slots {
			if !s.Final || s.Status == StatusCut || s.Start.Equal(s.End) || s.Status == StatusSkipped || s.Status == StatusDropped {
				continue
			}
			checked++
			rv := readerAt(in, s.Start)
			if rv.CurrentIndex < 0 || rv.Slots[rv.CurrentIndex].ID != s.ID || !rv.Slots[rv.CurrentIndex].Start.Equal(s.Start) {
				fails++
				t.Errorf("backdated %s start=%v: the reader at the start saw phase=%s\ninput %s", s.ID, s.Start.Sub(epoch).Seconds(), rv.Phase, dumpInput(in))
				break
			}
		}
	}
	if checked < 10000 {
		t.Fatalf("property exercised too rarely: %d slots", checked)
	}
}

// TestVersionNeverDecreases: for a fixed evidence set as the clock grows, and for longer evidence prefixes.
func TestVersionNeverDecreases(t *testing.T) {
	r := rand.New(rand.NewSource(5150))
	pairs := 0
	for n := 0; n < 4000; n++ {
		in := advInput(r)
		prev := int64(-1)
		for sec := -60.0; sec <= 1500; sec += 30 {
			in.Now = at(sec)
			res, _ := Compute(in)
			if res.Version < prev || res.Timeline().TimelineVersion != res.Version {
				t.Fatalf("version %d after %d at %v\ninput %s", res.Version, prev, sec, dumpInput(in))
			}
			prev = res.Version
			pairs++
		}
		in.Now = at(1500)
		for _, ks := range []float64{0, 100, 400, 800} {
			a, b := readerAt(in, at(ks)), readerAt(in, at(ks+200))
			if b.Version < a.Version {
				t.Fatalf("version went down with a longer prefix %d -> %d at %v\ninput %s", a.Version, b.Version, ks, dumpInput(in))
			}
			pairs++
		}
	}
	if pairs < 100000 {
		t.Fatalf("too few pairs %d", pairs)
	}
}

// TestProjectionsAreNeverFinal: only records created before Now carry the final and provisional flags.
func TestProjectionsAreNeverFinal(t *testing.T) {
	r := rand.New(rand.NewSource(99))
	for n := 0; n < 3000; n++ {
		in := advInput(r)
		res, _ := Compute(in)
		for _, s := range res.Slots {
			if (s.Final || s.Provisional) && s.Status == StatusPending {
				t.Fatalf("pending slot flagged final/provisional: %+v\ninput %s", s, dumpInput(in))
			}
			if s.Final && s.Provisional {
				t.Fatalf("both flags: %+v", s)
			}
		}
	}
}

// TestLongConnectedGetsTurn: a member connected all along gets a turn when the plan fits (topics in
// the plan included; a topics-only plan has only the late joiner E).
func TestLongConnectedGetsTurn(t *testing.T) {
	r := rand.New(rand.NewSource(31337))
	for n := 0; n < 3000; n++ {
		in := advInput(r)
		in.Adjustments = nil
		in.Now = at(1300)
		in.Plan.MinTurn = 0
		total := time.Duration(0)
		for _, p := range in.Plan.Slots {
			total += p.Duration
		}
		total += in.Plan.LateTurnDuration
		if total > in.End.Sub(in.Start) || in.Plan.LateTurnDuration == 0 {
			continue
		}
		members := slices.Clone(in.Expected)
		for _, p := range in.Plan.Slots {
			if p.Kind == KindTurn {
				members = append(members, p.OwnerID)
			}
		}
		id := members[r.Intn(len(members))]
		in.Connections[id] = []Interval{{Start: at(-60), End: atp(1250)}}
		res, _ := Compute(in)
		got := false
		for _, s := range res.Slots {
			if s.OwnerID == id && (s.Status == StatusDone || s.Status == StatusCurrent) && s.End.After(s.Start) {
				got = true
			}
		}
		if !got || res.StructuredEnd.After(in.End) || res.StructuredEnd.IsZero() {
			t.Fatalf("%s connected all along got no turn; ended %s at %v\nslots %+v\ninput %s", id, res.StructuredEndedBy, res.StructuredEnd.Sub(epoch).Seconds(), res.Slots, dumpInput(in))
		}
	}
}
