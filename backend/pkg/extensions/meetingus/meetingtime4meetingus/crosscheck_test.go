package meetingtime4meetingus_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/attendance4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/meetingtime4meetingus"
)

var epoch = time.Date(2026, 11, 12, 19, 0, 0, 0, time.UTC)

func at(sec float64) time.Time { return epoch.Add(time.Duration(sec * float64(time.Second))) }

// TestEarlyEndAgendaAndAttendanceAgree proves the two packages apply the same
// D-155 (a) rule to the same evidence.
func TestEarlyEndAgendaAndAttendanceAgree(t *testing.T) {
	raw, err := os.ReadFile("testdata/early-end-cross.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name         string                  `json:"name"`
			Connections  map[string][][]*float64 `json:"connections"`
			RequestAtSec float64                 `json:"requestAtSec"`
			RequestBy    string                  `json:"requestBy"`
			Approvals    []struct {
				AtSec float64 `json:"atSec"`
				By    string  `json:"by"`
			} `json:"approvals"`
			Expect struct {
				Outcome       string  `json:"outcome"`
				ApprovedAtSec float64 `json:"approvedAtSec"`
			} `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			conns := map[string][]meetingtime4meetingus.Interval{}
			var parts []attendance4meetingus.Participant
			for id, ivs := range c.Connections {
				var list []meetingtime4meetingus.Interval
				for _, p := range ivs {
					iv := meetingtime4meetingus.Interval{Start: at(*p[0])}
					if p[1] != nil {
						e := at(*p[1])
						iv.End = &e
					}
					list = append(list, iv)
				}
				conns[id] = list
				parts = append(parts, attendance4meetingus.Participant{ID: id, Connections: list,
					Completeness: attendance4meetingus.Completeness{EventsComplete: true, AnalyticsComplete: true}})
			}
			plan := agenda4meetingus.Plan{LateTurnDuration: 100 * time.Second, Slots: []agenda4meetingus.PlanSlot{
				{ID: "open", Kind: agenda4meetingus.KindOpening, Duration: 60 * time.Second},
				{ID: "tA", Kind: agenda4meetingus.KindTurn, Duration: 300 * time.Second, OwnerID: "A"},
				{ID: "tB", Kind: agenda4meetingus.KindTurn, Duration: 300 * time.Second, OwnerID: "B"},
				{ID: "tC", Kind: agenda4meetingus.KindTurn, Duration: 300 * time.Second, OwnerID: "C"},
				{ID: "close", Kind: agenda4meetingus.KindClosing, Duration: 120 * time.Second}}}
			adj := []agenda4meetingus.Adjustment{{Seq: 1, Kind: agenda4meetingus.AdjEndEarlyRequest, At: at(c.RequestAtSec), By: c.RequestBy}}
			lastApproval := c.RequestAtSec
			var approvers = []string{c.RequestBy}
			for i, a := range c.Approvals {
				adj = append(adj, agenda4meetingus.Adjustment{Seq: i + 2, Kind: agenda4meetingus.AdjEndEarlyApprove, At: at(a.AtSec), By: a.By})
				lastApproval = a.AtSec
				approvers = append(approvers, a.By)
			}
			res, err := agenda4meetingus.Compute(agenda4meetingus.Input{Start: at(0), End: at(1200), Plan: plan, Connections: conns, Adjustments: adj, Now: at(500)})
			if err != nil || len(res.EarlyEnds) != 1 {
				t.Fatalf("%v %+v", err, res.EarlyEnds)
			}
			rec := res.EarlyEnds[0]
			if string(rec.Outcome) != c.Expect.Outcome {
				t.Fatalf("agenda outcome %s, want %s", rec.Outcome, c.Expect.Outcome)
			}
			checkAt := at(lastApproval)
			if rec.Outcome == agenda4meetingus.EarlyEndApproved {
				if !rec.ApprovedAt.Equal(at(c.Expect.ApprovedAtSec)) {
					t.Fatalf("approved at %v", rec.ApprovedAt)
				}
				checkAt = rec.ApprovedAt
			}
			facts, err := attendance4meetingus.Compute(attendance4meetingus.Input{Start: at(0), End: at(1200), Participants: parts,
				EarlyEnd: &attendance4meetingus.EarlyEnd{At: checkAt, Approvers: approvers}})
			if err != nil {
				t.Fatal(err)
			}
			ee := facts.EarlyEnd
			if rec.Outcome == agenda4meetingus.EarlyEndApproved {
				if !ee.Unanimous || !reflect.DeepEqual(ee.ConnectedAtEnd, rec.Voters) {
					t.Fatalf("attendance disagrees: unanimous=%v connected=%v agenda voters=%v", ee.Unanimous, ee.ConnectedAtEnd, rec.Voters)
				}
			} else if ee.Unanimous {
				t.Fatalf("attendance calls a request the agenda did not pass unanimous: %+v", ee)
			}
		})
	}
}
