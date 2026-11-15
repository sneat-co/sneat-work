package room4meetingus

import (
	"encoding/json"
	"errors"
	"reflect"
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
	// the same prompt sent again keeps its deadline
	e.clk.Add(10 * time.Second)
	ch = stageChange(1, "u_host01", "u_guest01")
	ch.Prompt = &c.StagePrompt{PromptID: "pr_41", UserID: "u_V12x", QuestionID: "q_1Aa0"}
	if st = e.setStage(ch); st.Rev != 2 || st.Prompt.ExpiresAt != t0.Add(c.PromptTTL) {
		t.Fatalf("%+v %+v", st, st.Prompt)
	}
	// accepting (T9): the caller joins onAir, the prompt is cleared, the turn starts
	ch = stageChange(2, "u_host01", "u_guest01", "u_V12x")
	ends := e.clk.Now().Add(2 * time.Minute).In(time.FixedZone("x", 3600))
	ch.Turn = &c.StageTurn{UserID: "u_V12x", PromptID: "pr_41", EndsAt: ends}
	st = e.setStage(ch)
	if st.Rev != 3 || st.Prompt != nil || !st.Turn.EndsAt.Equal(ends) || st.Turn.EndsAt.Location() != time.UTC {
		t.Fatalf("%+v %+v", st, st.Turn)
	}
	// the running turn is sent again unchanged (any zone) while a new prompt opens
	ch = stageChange(3, "u_host01", "u_V12x")
	ch.Turn = &c.StageTurn{UserID: "u_V12x", PromptID: "pr_41", EndsAt: ends}
	ch.Prompt = &c.StagePrompt{PromptID: "pr_42", UserID: "u_W", QuestionID: "q_2"}
	if st = e.setStage(ch); st.Prompt.ExpiresAt != e.clk.Now().Add(c.PromptTTL) || st.Turn.PromptID != "pr_41" {
		t.Fatalf("%+v %+v", st.Prompt, st.Turn)
	}
	// a stale revision is refused and writes nothing
	if _, err := e.svc.SetStage(e.ctx, stageChange(3)); !errors.Is(err, c.ErrStageConflict) {
		t.Fatal(err)
	}
	got, err := e.svc.Stage(e.ctx, stageSubject)
	if err != nil || got.Rev != 4 || !slices.Equal(got.OnAir, []string{"u_host01", "u_V12x"}) || got.Prompt.PromptID != "pr_42" {
		t.Fatalf("%+v %v", got, err)
	}
	// nobody on air, no prompt, no turn: an empty list, stored as such
	if st = e.setStage(stageChange(4)); st.OnAir == nil || len(st.OnAir) != 0 || st.Prompt != nil || st.Turn != nil {
		t.Fatalf("%+v", st)
	}
	if f := e.roomFields(); !slices.Contains(f, "stage") {
		t.Fatal(f)
	}
}

// promptStage stores an open prompt pr_41 for u_V12x and returns its rev.
func (e *env) promptStage() int {
	e.t.Helper()
	ch := stageChange(0, "u_host01")
	ch.Prompt = &c.StagePrompt{PromptID: "pr_41", UserID: "u_V12x", QuestionID: "q_1Aa0"}
	return e.setStage(ch).Rev
}

func acceptChange(rev int, endsAt time.Time) c.StageChange {
	ch := stageChange(rev, "u_host01", "u_V12x")
	ch.Turn = &c.StageTurn{UserID: "u_V12x", PromptID: "pr_41", EndsAt: endsAt}
	return ch
}

// Astra #89 major: a turn names someone on air, and starts only by accepting
// the open, unexpired prompt for that person (T9), which it clears; its end
// is bounded; the running turn cannot be retargeted or moved.
func TestTurnFollowsTheAcceptedPrompt(t *testing.T) {
	e, _, _ := twoConnected(t)
	rev := e.promptStage()
	now := e.clk.Now()
	refused := map[string]struct {
		ch   func() c.StageChange
		want error
	}{
		"turn not on air": {func() c.StageChange {
			ch := acceptChange(rev, now.Add(time.Minute))
			ch.OnAir = []string{"u_host01"}
			return ch
		}, ErrInvalidRequest},
		"turn for another person": {func() c.StageChange {
			ch := acceptChange(rev, now.Add(time.Minute))
			ch.OnAir = append(ch.OnAir, "u_other")
			ch.Turn.UserID = "u_other"
			return ch
		}, c.ErrStageTransition},
		"turn for another prompt": {func() c.StageChange {
			ch := acceptChange(rev, now.Add(time.Minute))
			ch.Turn.PromptID = "pr_99"
			return ch
		}, c.ErrStageTransition},
		"prompt kept beside its turn": {func() c.StageChange {
			ch := acceptChange(rev, now.Add(time.Minute))
			ch.Prompt = &c.StagePrompt{PromptID: "pr_41", UserID: "u_V12x", QuestionID: "q_1Aa0"}
			return ch
		}, c.ErrStageTransition},
		"turn already over": {func() c.StageChange { return acceptChange(rev, now) }, ErrInvalidRequest},
		"turn far too long": {func() c.StageChange { return acceptChange(rev, now.Add(c.MaxTurn+time.Second)) }, ErrInvalidRequest},
	}
	for name, tc := range refused {
		if _, err := e.svc.SetStage(e.ctx, tc.ch()); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	// a turn with no prompt to accept
	e2, _, _ := twoConnected(t)
	if _, err := e2.svc.SetStage(e2.ctx, acceptChange(0, e2.clk.Now().Add(time.Minute))); !errors.Is(err, c.ErrStageTransition) {
		t.Fatal(err)
	}
	// an expired prompt cannot be accepted
	e2.promptStage()
	e2.clk.Add(c.PromptTTL + time.Nanosecond)
	if _, err := e2.svc.SetStage(e2.ctx, acceptChange(1, e2.clk.Now().Add(time.Minute))); !errors.Is(err, c.ErrStageTransition) {
		t.Fatal(err)
	}
	// accepted at the last instant, with the longest turn allowed
	e.clk.Add(c.PromptTTL)
	ends := e.clk.Now().Add(c.MaxTurn)
	st := e.setStage(acceptChange(rev, ends))
	// the running turn cannot be moved or handed to someone else
	moved := acceptChange(st.Rev, ends.Add(time.Second))
	other := acceptChange(st.Rev, ends)
	other.OnAir = append(other.OnAir, "u_other")
	other.Turn.UserID = "u_other"
	for name, ch := range map[string]c.StageChange{"moved": moved, "other": other} {
		if _, err := e.svc.SetStage(e.ctx, ch); !errors.Is(err, c.ErrStageTransition) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// after its end the running turn may still be carried, and then cleared (T10)
	e.clk.Add(c.MaxTurn + time.Minute)
	st = e.setStage(acceptChange(st.Rev, ends))
	if st = e.setStage(stageChange(st.Rev, "u_host01")); st.Turn != nil {
		t.Fatalf("%+v", st)
	}
}

// Claude #89 m3: a promptID names one invitation; re-sending it for another
// person or question, or reopening an accepted one, is refused.
func TestPromptIDCannotBeRetargeted(t *testing.T) {
	e, _, _ := twoConnected(t)
	rev := e.promptStage()
	for name, pr := range map[string]c.StagePrompt{
		"other person":   {PromptID: "pr_41", UserID: "u_other", QuestionID: "q_1Aa0"},
		"other question": {PromptID: "pr_41", UserID: "u_V12x", QuestionID: "q_other"},
	} {
		ch := stageChange(rev, "u_host01")
		ch.Prompt = &pr
		if _, err := e.svc.SetStage(e.ctx, ch); !errors.Is(err, c.ErrStageTransition) {
			t.Errorf("%s: %v", name, err)
		}
	}
	st := e.setStage(acceptChange(rev, e.clk.Now().Add(time.Minute)))
	ch := stageChange(st.Rev, "u_host01", "u_V12x")
	ch.Turn = st.Turn
	ch.Prompt = &c.StagePrompt{PromptID: "pr_41", UserID: "u_V12x", QuestionID: "q_1Aa0"}
	if _, err := e.svc.SetStage(e.ctx, ch); !errors.Is(err, c.ErrStageTransition) {
		t.Fatal(err)
	}
}

// Claude #89 m1: the json and firestore tags of the stored room and stage
// types are the same, so a dropped firestore omitempty (writing stage: null
// on every CommittedMe room) or a renamed field fails here.
func TestStageTagsMatch(t *testing.T) {
	for _, v := range []any{RoomRecord{}, c.Stage{}, c.StagePrompt{}, c.StageTurn{}} {
		rt := reflect.TypeOf(v)
		for i := range rt.NumField() {
			f := rt.Field(i)
			if j, fs := f.Tag.Get("json"), f.Tag.Get("firestore"); j == "" || j != fs {
				t.Errorf("%s.%s: json %q, firestore %q", rt.Name(), f.Name, j, fs)
			}
		}
	}
	if f, _ := reflect.TypeOf(RoomRecord{}).FieldByName("Stage"); f.Tag.Get("firestore") != "stage,omitempty" {
		t.Fatal(f.Tag)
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

// A rollover to a new epoch rewrites the room record: the whole stage
// (prompt, turn, rev, by, at) survives, and so does every other room field.
func TestStageSurvivesARollover(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.promptStage()
	ch := acceptChange(1, e.clk.Now().Add(time.Minute))
	e.setStage(ch)
	ch = stageChange(2, "u_host01", "u_V12x")
	ch.Turn = &c.StageTurn{UserID: "u_V12x", PromptID: "pr_41", EndsAt: e.room().Stage.Turn.EndsAt}
	ch.Prompt = &c.StagePrompt{PromptID: "pr_42", UserID: "u_W", QuestionID: "q_2"}
	want := e.setStage(ch)
	before := e.room()
	e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed })
	e.mustAdmit("u1", 3)
	r := e.room()
	if r.CurrentEpoch != 2 || !reflect.DeepEqual(*r.Stage, want) {
		t.Fatalf("%+v\n%+v", r.Stage, want)
	}
	r.CurrentEpoch = before.CurrentEpoch
	if !reflect.DeepEqual(r, before) {
		t.Fatalf("%+v\n%+v", r, before)
	}
}

// Sheet C regression: a room that never had a stage stays stored without a
// "stage" field after a rollover to a new epoch, with every other field
// unchanged.
func TestNoStageRoomStaysWithoutStageAfterRollover(t *testing.T) {
	want := []string{"createdAt", "currentEpoch", "meetingID", "meetingKey", "product", "spaceID"}
	e, _, _ := twoConnected(t)
	if got := e.roomFields(); !slices.Equal(got, want) {
		t.Fatalf("after entry: %v, want %v", got, want)
	}
	before := e.room()
	e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed })
	e.mustAdmit("u1", 3)
	r := e.room()
	if r.CurrentEpoch != 2 || r.Stage != nil {
		t.Fatalf("%+v", r)
	}
	if got := e.roomFields(); !slices.Equal(got, want) {
		t.Fatalf("after rollover: %v, want %v", got, want)
	}
	r.CurrentEpoch = before.CurrentEpoch
	if !reflect.DeepEqual(r, before) {
		t.Fatalf("%+v\n%+v", r, before)
	}
}
