package room4meetingus

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var stageSubject = c.Subject{Product: product, SpaceID: space, MeetingID: meetingID}

func stageChange(rev int, onAir ...string) c.StageChange {
	return c.StageChange{Subject: stageSubject, Rev: rev, By: "u_host01", OnAir: onAir}
}

func (e *env) setStage(ch c.StageChange) c.Stage {
	e.t.Helper()
	st, err := e.svc.SetStage(e.ctx, ch)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// roomFields is the stored room document's field names, sorted.
func (e *env) roomFields() []string {
	e.t.Helper()
	var doc map[string]any
	if !e.get(RoomKey(loc), &doc) {
		e.t.Fatal("no room")
	}
	var keys []string
	for k := range doc {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Sheet C regression: a CommittedMe room (never given a stage) is stored
// exactly as before the stage was added: the same six fields, no "stage".
func TestRoomRecordWithoutStageIsUnchanged(t *testing.T) {
	want := []string{"createdAt", "currentEpoch", "meetingID", "meetingKey", "product", "spaceID"}
	b, err := json.Marshal(RoomRecord{Product: "commitius", SpaceID: "s1", MeetingID: "m1", MeetingKey: "k", CurrentEpoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	const golden = `{"product":"commitius","spaceID":"s1","meetingID":"m1","meetingKey":"k","currentEpoch":1,"createdAt":"0001-01-01T00:00:00Z"}`
	if string(b) != golden {
		t.Fatalf("got  %s\nwant %s", b, golden)
	}
	e, _, _ := twoConnected(t)
	if got := e.roomFields(); !slices.Equal(got, want) {
		t.Fatalf("stored room fields %v, want %v", got, want)
	}
	if st, err := e.svc.Stage(e.ctx, stageSubject); err != nil || st != nil {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestSetStageNeedsARoom(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.SetStage(e.ctx, stageChange(0, "u_host01")); !errors.Is(err, c.ErrNoRoom) {
		t.Fatal(err)
	}
	if e.roomExists() {
		t.Fatal("a stage change created the room")
	}
}

func TestSetStageRevisionsPromptAndTurn(t *testing.T) {
	e, _, _ := twoConnected(t)
	t0 := e.clk.Now()
	ch := stageChange(0, "u_host01", "u_guest01")
	ch.Prompt = &c.StagePrompt{PromptID: "pr_41", UserID: "u_V12x", QuestionID: "q_1Aa0", ExpiresAt: t0.Add(time.Hour)}
	st := e.setStage(ch)
	if st.Rev != 1 || st.By != "u_host01" || !st.At.Equal(t0) || st.Prompt.ExpiresAt != t0.Add(c.PromptTTL) || st.Turn != nil {
		t.Fatalf("%+v %+v", st, st.Prompt)
	}
	ch.OnAir[0] = "mutated" // the stored list is a copy
	// the same prompt sent again keeps its deadline; the caller's turn starts
	e.clk.Add(10 * time.Second)
	ch = stageChange(1, "u_host01", "u_guest01", "u_V12x")
	ch.Prompt = &c.StagePrompt{PromptID: "pr_41", UserID: "u_V12x", QuestionID: "q_1Aa0"}
	ends := t0.Add(2 * time.Minute).In(time.FixedZone("x", 3600))
	ch.Turn = &c.StageTurn{UserID: "u_V12x", PromptID: "pr_41", EndsAt: ends}
	st = e.setStage(ch)
	if st.Rev != 2 || st.Prompt.ExpiresAt != t0.Add(c.PromptTTL) || !st.Turn.EndsAt.Equal(ends) || st.Turn.EndsAt.Location() != time.UTC {
		t.Fatalf("%+v %+v %+v", st, st.Prompt, st.Turn)
	}
	// a new prompt gets a new deadline
	ch = stageChange(2, "u_host01")
	ch.Prompt = &c.StagePrompt{PromptID: "pr_42", UserID: "u_W", QuestionID: "q_2"}
	if st = e.setStage(ch); st.Prompt.ExpiresAt != e.clk.Now().Add(c.PromptTTL) {
		t.Fatalf("%+v", st.Prompt)
	}
	// a stale revision is refused and writes nothing
	if _, err := e.svc.SetStage(e.ctx, stageChange(2)); !errors.Is(err, c.ErrStageConflict) {
		t.Fatal(err)
	}
	got, err := e.svc.Stage(e.ctx, stageSubject)
	if err != nil || got.Rev != 3 || !slices.Equal(got.OnAir, []string{"u_host01"}) || got.Prompt.PromptID != "pr_42" {
		t.Fatalf("%+v %v", got, err)
	}
	// nobody on air, no prompt: an empty list, stored as such
	if st = e.setStage(stageChange(3)); st.OnAir == nil || len(st.OnAir) != 0 || st.Prompt != nil {
		t.Fatalf("%+v", st)
	}
	if f := e.roomFields(); !slices.Contains(f, "stage") {
		t.Fatal(f)
	}
}

func TestSetStageShape(t *testing.T) {
	e, _, _ := twoConnected(t)
	seven := []string{"a", "b", "c", "d", "e", "f", "g"}
	cases := map[string]func(ch *c.StageChange){
		"negative rev":    func(ch *c.StageChange) { ch.Rev = -1 },
		"no by":           func(ch *c.StageChange) { ch.By = "" },
		"seven on air":    func(ch *c.StageChange) { ch.OnAir = seven },
		"duplicate":       func(ch *c.StageChange) { ch.OnAir = []string{"a", "a"} },
		"bad on-air id":   func(ch *c.StageChange) { ch.OnAir = []string{"a/b"} },
		"prompt no id":    func(ch *c.StageChange) { ch.Prompt = &c.StagePrompt{UserID: "u", QuestionID: "q"} },
		"prompt no user":  func(ch *c.StageChange) { ch.Prompt = &c.StagePrompt{PromptID: "p", QuestionID: "q"} },
		"prompt no q":     func(ch *c.StageChange) { ch.Prompt = &c.StagePrompt{PromptID: "p", UserID: "u"} },
		"turn no user":    func(ch *c.StageChange) { ch.Turn = &c.StageTurn{PromptID: "p", EndsAt: tStart} },
		"turn no prompt":  func(ch *c.StageChange) { ch.Turn = &c.StageTurn{UserID: "u", EndsAt: tStart} },
		"turn no end":     func(ch *c.StageChange) { ch.Turn = &c.StageTurn{UserID: "u", PromptID: "p"} },
		"unbound product": func(ch *c.StageChange) { ch.Product = "other" },
		"bad meeting":     func(ch *c.StageChange) { ch.MeetingID = "a/b" },
	}
	for name, mutate := range cases {
		ch := stageChange(0, "u_host01")
		mutate(&ch)
		if _, err := e.svc.SetStage(e.ctx, ch); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	six := stageChange(0, seven[:c.MaxOnAir]...)
	if st := e.setStage(six); len(st.OnAir) != c.MaxOnAir {
		t.Fatalf("%+v", st)
	}
	if _, err := e.svc.Stage(e.ctx, c.Subject{Product: product, SpaceID: coretypes.SpaceID("bad-space"), MeetingID: meetingID}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
}

func TestStageStorageFaults(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.db.fault = failNth("read", "rooms/commitius~sess1$", 1)
	if _, err := e.svc.SetStage(e.ctx, stageChange(0)); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Fatal(err)
	}
	e.db.fault = failNth("write", "rooms/commitius~sess1$", 1)
	if _, err := e.svc.SetStage(e.ctx, stageChange(0)); err == nil {
		t.Fatal("write fault")
	}
	e.db.fault = failNth("read", "rooms/commitius~sess1$", 1)
	if _, err := e.svc.Stage(e.ctx, stageSubject); err == nil {
		t.Fatal("read fault")
	}
	e.db.fault = nil
	if st, err := e.svc.Stage(e.ctx, stageSubject); err != nil || st != nil {
		t.Fatalf("the faulted write stored %+v (%v)", st, err)
	}
}

// A rollover to a new epoch rewrites the room record: the stage survives.
func TestStageSurvivesARollover(t *testing.T) {
	e, _, _ := twoConnected(t)
	want := e.setStage(stageChange(0, "u_host01", "u1"))
	e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed })
	e.mustAdmit("u1", 3)
	r := e.room()
	if r.CurrentEpoch != 2 || r.Stage == nil || r.Stage.Rev != want.Rev || !slices.Equal(r.Stage.OnAir, want.OnAir) {
		t.Fatalf("%+v %+v", r, r.Stage)
	}
}
