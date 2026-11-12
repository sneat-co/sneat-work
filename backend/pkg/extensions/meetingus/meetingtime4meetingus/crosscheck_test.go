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

func atp(sec *float64) *time.Time {
	if sec == nil {
		return nil
	}
	t := at(*sec)
	return &t
}

type vConn struct {
	StartSec     float64  `json:"startSec"`
	EndSec       *float64 `json:"endSec"`
	StartRecvSec *float64 `json:"startRecvSec"`
	EndRecvSec   *float64 `json:"endRecvSec"`
}

// TestEarlyEndAgendaAndAttendanceAgree proves the two packages apply the same D-155 (a) rule with the
// same Grace to the same evidence, and that attendance flags (never silently ignores) a difference
// caused by evidence the agenda did not have.
func TestEarlyEndAgendaAndAttendanceAgree(t *testing.T) {
	raw, err := os.ReadFile("testdata/early-end-cross.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name         string             `json:"name"`
			Connections  map[string][]vConn `json:"connections"`
			RequestAtSec float64            `json:"requestAtSec"`
			RequestBy    string             `json:"requestBy"`
			Approvals    []struct {
				AtSec float64 `json:"atSec"`
				By    string  `json:"by"`
			} `json:"approvals"`
			Expect struct {
				Outcome        string  `json:"outcome"`
				ApprovedAtSec  float64 `json:"approvedAtSec"`
				EffectiveAtSec float64 `json:"effectiveAtSec"`
				Mismatch       bool    `json:"mismatch"`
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
			for id, cs := range c.Connections {
				var list []meetingtime4meetingus.Interval
				for _, p := range cs {
					list = append(list, meetingtime4meetingus.Interval{Start: at(p.StartSec), End: atp(p.EndSec),
						StartReceivedAt: atp(p.StartRecvSec), EndReceivedAt: atp(p.EndRecvSec)})
				}
				conns[id] = list
				// attendance works on complete provider evidence: provider times only
				var prov []attendance4meetingus.Interval
				for _, p := range cs {
					prov = append(prov, attendance4meetingus.Interval{Start: at(p.StartSec), End: atp(p.EndSec)})
				}
				parts = append(parts, attendance4meetingus.Participant{ID: id, Connections: prov,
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
			approvers := []string{c.RequestBy}
			for i, a := range c.Approvals {
				adj = append(adj, agenda4meetingus.Adjustment{Seq: i + 2, Kind: agenda4meetingus.AdjEndEarlyApprove, At: at(a.AtSec), By: a.By})
				lastApproval = a.AtSec
				approvers = append(approvers, a.By)
			}
			res, err := agenda4meetingus.Compute(agenda4meetingus.Input{Start: at(0), End: at(1200), Plan: plan, Expected: []string{"E"},
				Connections: conns, Adjustments: adj, Now: at(600)})
			if err != nil || len(res.EarlyEnds) != 1 {
				t.Fatalf("%v %+v", err, res.EarlyEnds)
			}
			rec := res.EarlyEnds[0]
			if string(rec.Outcome) != c.Expect.Outcome {
				t.Fatalf("agenda outcome %s, want %s", rec.Outcome, c.Expect.Outcome)
			}
			checkAt := at(lastApproval)
			var agendaVoters []string
			if rec.Outcome == agenda4meetingus.EarlyEndApproved {
				if !rec.ApprovedAt.Equal(at(c.Expect.ApprovedAtSec)) || !rec.EffectiveAt.Equal(at(c.Expect.EffectiveAtSec)) || !res.StructuredEnd.Equal(rec.EffectiveAt) {
					t.Fatalf("approved at %v effective %v structured end %v", rec.ApprovedAt, rec.EffectiveAt, res.StructuredEnd)
				}
				checkAt, agendaVoters = rec.ApprovedAt, rec.Voters
			}
			facts, err := attendance4meetingus.Compute(attendance4meetingus.Input{Start: at(0), End: at(1200), Participants: parts,
				EarlyEnd: &attendance4meetingus.EarlyEnd{At: checkAt, Approvers: approvers, Grace: meetingtime4meetingus.DefaultGrace, AgendaVoters: agendaVoters}})
			if err != nil {
				t.Fatal(err)
			}
			ee := facts.EarlyEnd
			mismatch := false
			for _, r := range ee.ReviewReasons {
				mismatch = mismatch || r == attendance4meetingus.ReasonEarlyEndMismatch
			}
			if mismatch != c.Expect.Mismatch {
				t.Fatalf("mismatch flag %v, want %v (%+v, agenda voters %v)", mismatch, c.Expect.Mismatch, ee, agendaVoters)
			}
			switch {
			case rec.Outcome == agenda4meetingus.EarlyEndApproved && !c.Expect.Mismatch:
				if !ee.Unanimous || !reflect.DeepEqual(ee.ConnectedAtEnd, rec.Voters) {
					t.Fatalf("attendance disagrees: unanimous=%v connected=%v agenda voters=%v", ee.Unanimous, ee.ConnectedAtEnd, rec.Voters)
				}
			case rec.Outcome != agenda4meetingus.EarlyEndApproved && ee.Unanimous:
				t.Fatalf("attendance calls a request the agenda did not pass unanimous: %+v", ee)
			}
		})
	}
}
