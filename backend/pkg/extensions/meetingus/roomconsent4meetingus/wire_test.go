package roomconsent4meetingus

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// golden compares v's JSON with testdata/name (UPDATE_GOLDEN=1 rewrites it).
// The UI mirrors these files; api4meetingus decodes their request bodies.
func golden(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := "testdata/" + name
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s changed (regenerate with UPDATE_GOLDEN=1 after a deliberate wire change):\n%s", name, got)
	}
}

// answerBody is the room_consent_answer HTTP body of req (api4meetingus's
// RoomConsentAnswerRequest).
func answerBody(req AnswerRequest) map[string]any {
	return map[string]any{"product": string(req.Product), "spaceID": string(req.SpaceID), "meetingID": req.MeetingID,
		"requestId": req.RequestID, "choice": string(req.Choice), "basedOnSeq": req.BasedOnSeq,
		"disclosure": map[string]any{"wordingId": req.WordingID, "locale": req.Locale, "version": req.Version, "hash": req.Hash, "kind": req.Kind},
		"occurrence": map[string]any{"id": req.OccurrenceID, "revision": req.OccurrenceRevision, "start": req.OccurrenceStart}}
}

// TestWireGoldens pins the room_consent, room_consent_request and
// room_consent_answer bodies.
func TestWireGoldens(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	fresh := e.view("u2")
	asked := e.ask("u1", ScopeSeries)
	refusedAsk := e.ask("u2", ScopeSeries)
	open := e.view("u2")
	nm, err := e.cs.Consent(e.ctx, Request{UserID: "u2", Location: loc, ETag: open.ETag})
	if err != nil {
		t.Fatal(err)
	}
	unsupported := e.view("u2", "fr")
	notFound := e.view("stranger1")
	yes := e.answerReq("u2", YesSeries)
	recorded := e.answer(yes)
	replayed := e.answer(yes)
	stale := e.answerReq("u3", YesSeries)
	stale.Hash = strings.Repeat("0", 64)
	refused := e.answer(stale)
	no := e.answerReq("u3", NoCall)
	no.Version = 0
	mismatch := e.answer(no)
	e.disc.Set(c.ConsentDisclosure{}, os.ErrNotExist)
	unavailable := e.view("u2")

	// a call request: its prompt hash covers the call; a yes_call to a call
	// moved since the view is refused state_changed (B1)
	ec := newEnv(t)
	ec.inRoom(gateWith("u1", "u2", "u3"))
	ec.ask("u1", ScopeCall)
	callView := ec.view("u2")
	yesCall := ec.answerReq("u2", YesCall)
	moved := ec.answerReq("u3", YesCall)
	recordedCall := ec.answer(yesCall)
	s := baseSchedule()
	s.StartsAt, s.EndsAt = s.StartsAt.Add(time.Hour), s.EndsAt.Add(time.Hour)
	ec.sched.Set(s, nil)
	movedRefused := ec.answer(moved)

	golden(t, "consent-view-wire.json", struct {
		Fresh              View `json:"fresh"`
		Open               View `json:"open"`
		NotModified        View `json:"notModified"`
		WordingUnsupported View `json:"wordingUnsupported"`
		NotFound           View `json:"notFound"`
		ConsentUnavailable View `json:"consentUnavailable"`
		RequestBody        any  `json:"requestBody"`
		Requested          any  `json:"requested"`
		RequestRefused     any  `json:"requestRefused"`
		CallRequest        View `json:"callRequest"`
	}{fresh, open, nm, unsupported, notFound, unavailable,
		map[string]any{"product": string(product), "spaceID": space, "meetingID": meetingID, "requestID": "ask-request-000001", "scope": "series"},
		asked, refusedAsk, callView})
	golden(t, "consent-answer-wire.json", struct {
		YesBody      any          `json:"yesBody"`
		Recorded     AnswerResult `json:"recorded"`
		Replayed     AnswerResult `json:"replayed"`
		StaleBody    any          `json:"staleBody"`
		Refused      AnswerResult `json:"refused"`
		NoBody       any          `json:"noBody"`
		NoMismatched AnswerResult `json:"noMismatched"`
		YesCallBody  any          `json:"yesCallBody"`
		RecordedCall AnswerResult `json:"recordedCall"`
		MovedBody    any          `json:"movedBody"`
		MovedRefused AnswerResult `json:"movedRefused"`
	}{answerBody(yes), recorded, replayed, answerBody(stale), refused, answerBody(no), mismatch, answerBody(yesCall), recordedCall, answerBody(moved),
		movedRefused})
}

// TestWireHeldGolden pins a view with mineHeld (follow-up A3): a choice made
// in a meeting that cannot be resolved blocks this one.
func TestWireHeldGolden(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		{Scope: HoldUnknown, MeetingID: "gone1", CommandID: "h:gone", Choice: NoCall, At: e.clk.Now(), BasedOnSeq: -1}}})
	golden(t, "consent-view-held-wire.json", struct {
		Held View `json:"held"`
	}{e.view("u2")})
}

// TestWireNoRevisionGolden pins the views and refusals of a meeting whose
// schedule has no OccurrenceRevision (follow-up A5): series consent works,
// a call ask and a yes_call are consent_unavailable.
func TestWireNoRevisionGolden(t *testing.T) {
	e := newEnv(t)
	s := baseSchedule()
	s.OccurrenceRevision = ""
	e.sched.Set(s, nil)
	e.inRoom(gateWith("u1", "u2", "u3"))
	fresh := e.view("u2")
	callAsk := e.ask("u1", ScopeCall)
	e.clk.Add(time.Minute)
	seriesAsk := e.ask("u1", ScopeSeries)
	yesCall := e.answerReq("u2", YesCall)
	yesCallRefused := e.answer(yesCall)
	yesSeries := e.answerReq("u2", YesSeries)
	recorded := e.answer(yesSeries)
	golden(t, "consent-no-revision-wire.json", struct {
		Fresh          View         `json:"fresh"`
		CallAsk        AskResult    `json:"callAsk"`
		SeriesAsk      AskResult    `json:"seriesAsk"`
		YesCallBody    any          `json:"yesCallBody"`
		YesCallRefused AnswerResult `json:"yesCallRefused"`
		YesSeriesBody  any          `json:"yesSeriesBody"`
		Recorded       AnswerResult `json:"recorded"`
	}{fresh, callAsk, seriesAsk, answerBody(yesCall), yesCallRefused, answerBody(yesSeries), recorded})
}

// TestWireMembersGolden pins room_consent_members (follow-up A6): its
// request body and its answers.
func TestWireMembersGolden(t *testing.T) {
	e, _ := membersEnv(t)
	e.answered("u1", YesSeries)
	e.answered("u3", NoSeries)
	list := e.members("u2")
	nm, err := e.cs.Members(e.ctx, MembersRequest{UserID: "u2", Location: loc, ETag: list.ETag})
	if err != nil {
		t.Fatal(err)
	}
	notFound := e.members("stranger1")
	e.disc.Set(c.ConsentDisclosure{}, os.ErrNotExist)
	unavailable := e.members("u2")
	golden(t, "consent-members-wire.json", struct {
		RequestBody        any         `json:"requestBody"`
		Members            MembersView `json:"members"`
		NotModified        MembersView `json:"notModified"`
		NotFound           MembersView `json:"notFound"`
		ConsentUnavailable MembersView `json:"consentUnavailable"`
	}{map[string]any{"product": string(product), "spaceID": space, "meetingID": meetingID, "etag": list.ETag}, list, nm, notFound, unavailable})
}
