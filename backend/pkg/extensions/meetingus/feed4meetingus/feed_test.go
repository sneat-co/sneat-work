package feed4meetingus

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/daily4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func TestNewValidatesConfig(t *testing.T) {
	ok := Config{Now: func() time.Time { return tStart }, Mode: p.ModeTest, Verifier: verifier(t), Parser: daily4meetingus.WebhookParser{}}
	if f, err := New(ok); err != nil || f.cf.LeaveGrace != DefaultLeaveGrace {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*Config){
		"no clock":     func(c *Config) { c.Now = nil },
		"bad mode":     func(c *Config) { c.Mode = "" },
		"no verifier":  func(c *Config) { c.Verifier = nil },
		"no parser":    func(c *Config) { c.Parser = nil },
		"grace short":  func(c *Config) { c.LeaveGrace = time.Second },
		"grace long":   func(c *Config) { c.LeaveGrace = 2 * time.Hour },
		"grace signed": func(c *Config) { c.LeaveGrace = -time.Minute },
	} {
		cfg := ok
		mut(&cfg)
		if _, err := New(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatal(name)
		}
	}
	cfg := ok
	cfg.Mode, cfg.LeaveGrace = p.ModeLive, time.Hour
	if _, err := New(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestIngestSignatureCases(t *testing.T) {
	e := newEnv(t)
	res := e.admitted("u1", 1)
	room := e.roomName()
	user := e.userID("u1", 1)
	now := e.clk.Now()
	body := join("evt-1", room, user, "sess-1", now).body()

	// wrong secret
	if _, err := e.feed.Ingest(e.ctx, body, dailyfake.SignWebhook([]byte("wrong-key-0123456789abcdef012345"), now, body).Header); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	// unsigned
	if _, err := e.feed.Ingest(e.ctx, body, http.Header{}); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	// stale (signed 2 minutes ago, tolerance 1 minute)
	if _, err := e.feed.Ingest(e.ctx, body, dailyfake.SignWebhook(hookKey, now.Add(-2*time.Minute), body).Header); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	// tampered body
	w := e.signed(body)
	if _, err := e.feed.Ingest(e.ctx, bytes.Replace(body, []byte("sess-1"), []byte("sess-2"), 1), w.Header); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	if n := len(e.db.writtenJSON()); strings.Contains(e.db.writtenJSON(), inboxCollection) {
		t.Fatal("unauthenticated delivery stored", n)
	}
	// valid
	r := e.deliver(w)
	if r.Outcome != OutcomeStored || !r.Verified || r.State != StateProcessed || r.EventID == "" {
		t.Fatalf("%+v", r)
	}
	// replayed: the same delivery again, and the same event re-signed later (provider retry)
	for _, again := range []dailyfake.Webhook{w, dailyfake.SignWebhook(hookKey, now.Add(30*time.Second), body)} {
		if r2 := e.deliver(again); r2.Outcome != OutcomeDuplicate || r2.EventID != r.EventID || r2.State != StateProcessed {
			t.Fatalf("%+v", r2)
		}
	}
	// rotated secret: the old and the new key both verify during the rotation
	newKey := []byte("rotated-key-0123456789abcdef0123")
	v, err := daily4meetingus.NewWebhookVerifier([]daily4meetingus.WebhookSecret{
		{Account: account, Secret: p.NewSecret(base64.StdEncoding.EncodeToString(hookKey))},
		{Account: account, Secret: p.NewSecret(base64.StdEncoding.EncodeToString(newKey))}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	e.feed.cf.Verifier = v
	leaveBody := leave("evt-2", room, user, "sess-1", now, time.Minute).body()
	if r := e.deliver(dailyfake.SignWebhook(newKey, now, leaveBody)); r.Outcome != OutcomeStored || r.State != StateProcessed {
		t.Fatalf("%+v", r)
	}
	if r := e.deliver(dailyfake.SignWebhook(hookKey, now, join("evt-3", room, user, "sess-3", now).body())); r.Outcome != OutcomeStored {
		t.Fatalf("%+v", r)
	}
	// verification envelope: signed is a no-op, unsigned is refused
	env := []byte(`{"test":"test"}`)
	if r := e.deliver(e.signed(env)); r.Outcome != OutcomeVerification || !r.Verified || r.EventID != "" {
		t.Fatalf("%+v", r)
	}
	if _, err := e.feed.Ingest(e.ctx, env, http.Header{}); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	// too large: refused before anything else
	if _, err := e.feed.Ingest(e.ctx, make([]byte, MaxBody+1), w.Header); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	_ = res
}

func TestIngestClassifiesByRoom(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	now := e.clk.Now()
	legacy := join("evt-l", "commitius-mentorship-room", "someone", "sess-l", now).body()
	// not a group room: not ours, whether verified or not; nothing stored
	if r := e.deliver(e.signed(legacy)); r.Outcome != OutcomeNotOurs || !r.Verified {
		t.Fatalf("%+v", r)
	}
	if r, err := e.feed.Ingest(e.ctx, legacy, http.Header{}); err != nil || r.Outcome != OutcomeNotOurs || r.Verified {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := e.feed.Ingest(e.ctx, []byte("not json"), http.Header{}); err != nil || r.Outcome != OutcomeNotOurs {
		t.Fatalf("%+v %v", r, err)
	}
	// a live group room on the test feed: refused, logged, not stored
	live := "grpl-" + strings.Repeat("a", 40)
	if r := e.deliver(e.signed(join("evt-m", live, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA-1", "sess-m", now).body())); r.Outcome != OutcomeRefused || !r.Verified {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(logs.all(), "refused a signed event of a live group room on the test feed") {
		t.Fatal(logs.all())
	}
	if strings.Contains(e.db.writtenJSON(), inboxCollection) || strings.Contains(e.db.writtenJSON(), live) {
		t.Fatal("stored", e.db.writtenJSON())
	}
}

func TestEventStates(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	room := e.roomName()
	now := e.clk.Now()
	mk := func(typ, id, extra string) []byte {
		return []byte(`{"version":"1.0.0","type":"` + typ + `","id":"` + id + `","event_ts":` + fmt.Sprint(secs(now)) +
			`,"payload":{"room":"` + room + `"` + extra + `}}`)
	}
	for _, x := range []struct {
		body  []byte
		state EventState
		kind  p.EventKind
	}{
		{mk("recording.started", "r1", `,"recording_id":"rec-1"`), StateDeferred, p.EventRecordingStarted},
		{mk("recording.ready-to-download", "r2", `,"recording_id":"rec-1"`), StateDeferred, p.EventRecordingStopped},
		{mk("recording.error", "r3", `,"recording_id":"rec-1"`), StateDeferred, p.EventRecordingError},
		{mk("meeting.started", "m1", `,"meeting_id":"mtg-1"`), StateDeferred, p.EventMeetingStarted},
		{mk("meeting.ended", "m2", `,"meeting_id":"mtg-1"`), StateDeferred, p.EventMeetingEnded},
		{mk("transcript.started", "x1", ``), StateIgnored, p.EventUnknown},
		{mk("recording.error", "r4", ``), StateMalformed, p.EventRecordingError}, // no recording id
	} {
		r := e.deliver(e.signed(x.body))
		if r.Outcome != OutcomeStored || r.State != x.state {
			t.Fatalf("%s: %+v", x.body, r)
		}
		rec := e.inbox(r.EventID)
		if rec.Kind != string(x.kind) || rec.Pending || rec.BlocksRoom != "" || rec.ReceivedAt.IsZero() || rec.ProviderAt.IsZero() ||
			rec.RoomName != room || rec.Account != account || rec.Mode != string(p.ModeTest) {
			t.Fatalf("%+v", rec)
		}
	}
	// none of those affects completeness
	if _, complete, err := e.feed.Connections(e.ctx, loc, 1); err != nil || !complete {
		t.Fatal(complete, err)
	}
	if ids, _, _ := e.feed.ListUnprocessed(e.ctx, "", 10); len(ids) != 0 {
		t.Fatal(ids)
	}
	// a malformed connection event blocks completeness for good, and is never processed
	bad := join("j-bad", room, e.userID("u1", 1), "", now).body() // no session id
	r := e.deliver(e.signed(bad))
	rec := e.inbox(r.EventID)
	if r.State != StateMalformed || rec.Pending || rec.BlocksRoom != room || rec.Problem != "session_id" {
		t.Fatalf("%+v %+v", r, rec)
	}
	if _, complete, _ := e.feed.Connections(e.ctx, loc, 1); complete {
		t.Fatal("complete despite a malformed connection event")
	}
	if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateMalformed {
		t.Fatal(st, err)
	}
	// an event without an id is keyed by its payload hash
	noID := []byte(`{"version":"1.0.0","type":"transcript.started","event_ts":` + fmt.Sprint(secs(now)) + `,"payload":{"room":"` + room + `"}}`)
	r1 := e.deliver(e.signed(noID))
	r2 := e.deliver(e.signed(noID))
	if r1.Outcome != OutcomeStored || r2.Outcome != OutcomeDuplicate || r1.EventID != r2.EventID {
		t.Fatalf("%+v %+v", r1, r2)
	}
	// an id reused with another payload: the first is kept, an error is logged
	r3 := e.deliver(e.signed(mk("recording.started", "r1", `,"recording_id":"rec-2"`)))
	if r3.Outcome != OutcomeDuplicate || e.inbox(r3.EventID).RecordingID != "rec-1" ||
		!strings.Contains(logs.all(), "provider event id reused with a different payload") {
		t.Fatalf("%+v", r3)
	}
}

// Stored events never hold a display name or a token, and the raw payload
// is kept only as its hash.
func TestNothingSecretStored(t *testing.T) {
	e := newEnv(t)
	res := e.admitted("u1", 1)
	sid, err := e.fake.Join(e.roomName(), res.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	e.clk.Add(time.Minute)
	_ = e.fake.Leave(sid)
	e.deliverAll()
	all := e.db.writtenJSON()
	if !strings.Contains(all, inboxCollection) {
		t.Fatal("nothing stored")
	}
	for _, bad := range []string{dailyfake.DisplayName, res.Credential.Reveal(), "user_name"} {
		if strings.Contains(all, bad) || strings.Contains(logs.all(), bad) {
			t.Fatalf("%q stored or logged", bad)
		}
	}
}

func TestUnknownRoomEpochAndIdentityAreKept(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	room := e.roomName()
	user := e.userID("u1", 1)
	now := e.clk.Now()
	locKey := room4meetingus.LocatorKey(account, string(p.ModeTest), room)
	var lr room4meetingus.LocatorRecord
	e.get(locKey, &lr)

	// the event arrives before the locator exists (out of order across rooms)
	moved := lr
	moved.RoomName = "grpt-" + strings.Repeat("q", 40)
	e.put(locKey, &moved)
	r := e.deliver(e.signed(join("j1", room, user, "s1", now).body()))
	rec := e.inbox(r.EventID)
	if r.Outcome != OutcomeStored || r.State != StateUnmatched || !rec.Pending || rec.Unmatched != string(room4meetingus.ConnectionUnknownRoom) ||
		rec.BlocksRoom != room || rec.Attempts != 1 {
		t.Fatalf("%+v %+v", r, rec)
	}
	// unknown epoch: the locator names an epoch with no gate
	moved = lr
	moved.Epoch = 7
	e.put(locKey, &moved)
	// not due yet (backoff): nothing happens
	if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateUnmatched || e.inbox(r.EventID).Attempts != 1 {
		t.Fatal(st, err)
	}
	e.clk.Add(time.Minute)
	if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateUnmatched {
		t.Fatal(st, err)
	}
	if rec := e.inbox(r.EventID); rec.Unmatched != string(room4meetingus.ConnectionUnknownEpoch) || rec.Attempts != 2 ||
		!rec.NextAttemptAt.Equal(e.clk.Now().Add(2*time.Minute)) {
		t.Fatalf("%+v", rec)
	}
	// an unknown identity in the right room
	r2 := e.deliver(e.signed(join("j2", room, strings.Repeat("Z", 32)+"-1", "s2", now).body()))
	if r2.State != StateUnmatched {
		t.Fatalf("%+v", r2)
	}
	// both pending, the room's facts incomplete
	ids, _, err := e.feed.ListUnprocessed(e.ctx, "", 10)
	if err != nil || len(ids) != 2 {
		t.Fatal(ids, err)
	}
	if _, complete, _ := e.feed.Connections(e.ctx, loc, 1); complete {
		t.Fatal("complete with unmatched events")
	}
	// the locator appears: a retry applies the first; the second stays unmatched
	e.put(locKey, &lr)
	e.clk.Add(2 * time.Minute)
	for _, id := range ids {
		if _, err := e.feed.Process(e.ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if rec := e.inbox(r.EventID); rec.State != StateProcessed || rec.Pending || rec.BlocksRoom != "" || rec.Unmatched != "" ||
		rec.Epoch != 1 || rec.MeetingRef != meetingID || rec.SpaceID != string(space) || rec.Product != string(product) || rec.ProcessedAt == nil {
		t.Fatalf("%+v", rec)
	}
	if ids, _, _ := e.feed.ListUnprocessed(e.ctx, "", 10); len(ids) != 1 || ids[0] != r2.EventID {
		t.Fatal(ids)
	}
	conns, complete, err := e.feed.Connections(e.ctx, loc, 1)
	if err != nil || complete || len(conns["c-u1"]) != 1 {
		t.Fatal(conns, complete, err)
	}
	// processing an already processed event is a no-op; an unknown id is an error
	if st, err := e.feed.Process(e.ctx, r.EventID); err != nil || st != StateProcessed {
		t.Fatal(st, err)
	}
	if _, err := e.feed.Process(e.ctx, "nope"); !errors.Is(err, ErrUnknownEvent) {
		t.Fatal(err)
	}
	for _, n := range []int{0, 501} {
		if _, _, err := e.feed.ListUnprocessed(e.ctx, "", n); !errors.Is(err, ErrInvalidConfig) {
			t.Fatal(n, err)
		}
	}
	if ids, _, _ := e.feed.ListUnprocessed(e.ctx, "", 1); len(ids) != 1 {
		t.Fatal(ids)
	}
}

func TestConnectionsAndFirstJoin(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	e.admitted("u1", 2) // second device, slot 2
	e.admitted("mentor1", 1)
	e.admitted("u2", 1) // never joins
	room := e.roomName()
	now := e.clk.Now()
	if _, _, _, err := e.feed.FirstJoin(e.ctx, loc, 2, c.KindMentor); !errors.Is(err, ErrUnknownEpoch) {
		t.Fatal("unknown epoch")
	}
	if _, _, err := e.feed.Connections(e.ctx, loc, 2); !errors.Is(err, ErrUnknownEpoch) {
		t.Fatal(err)
	}
	if _, err := e.feed.ConnectionFacts(e.ctx, loc, 2); !errors.Is(err, ErrUnknownEpoch) {
		t.Fatal(err)
	}
	if _, found, _, err := e.feed.FirstJoin(e.ctx, loc, 1, c.KindMentor); err != nil || found {
		t.Fatal(found, err)
	}
	e.deliver(e.signed(join("a", room, e.userID("u1", 1), "s1", now).body()))
	e.deliver(e.signed(join("b", room, e.userID("u1", 2), "s2", now.Add(time.Second)).body()))
	e.deliver(e.signed(join("c", room, e.userID("mentor1", 1), "s3", now.Add(2*time.Second)).body()))
	e.deliver(e.signed(leave("d", room, e.userID("mentor1", 1), "s3", now.Add(2*time.Second), time.Minute).body()))
	e.deliver(e.signed(join("e", room, e.userID("mentor1", 1), "s4", now.Add(30*time.Second)).body()))
	// m3: open sessions keep the facts incomplete (self-healing), per participant
	fs, err := e.feed.ConnectionFacts(e.ctx, loc, 1)
	wantGaps := []Gap{{Code: GapOpenSession, Class: room4meetingus.GapSelfHealing, ContactID: "c-mentor1"},
		{Code: GapOpenSession, Class: room4meetingus.GapSelfHealing, ContactID: "c-u1"}}
	if err != nil || fs.Complete || !slices.Equal(fs.Gaps, wantGaps) || fs.Participants["c-u1"] || fs.Participants["c-mentor1"] ||
		!fs.Participants["c-u2"] || len(fs.Participants) != 3 || len(fs.Intervals) != 2 || len(fs.Intervals["c-u1"]) != 2 ||
		len(fs.Intervals["c-mentor1"]) != 2 {
		t.Fatalf("%+v %v", fs, err)
	}
	if _, ok := fs.Intervals["c-u2"]; ok {
		t.Fatal("a participant without connections is listed")
	}
	e.deliver(e.signed(leave("f", room, e.userID("mentor1", 1), "s4", now.Add(30*time.Second), time.Minute).body()))
	e.deliver(e.signed(leave("g", room, e.userID("u1", 1), "s1", now, time.Minute).body()))
	fs, _ = e.feed.ConnectionFacts(e.ctx, loc, 1)
	if fs.Complete || !fs.Participants["c-mentor1"] || fs.Participants["c-u1"] {
		t.Fatalf("%+v", fs)
	}
	j, found, complete, err := e.feed.FirstJoin(e.ctx, loc, 1, c.KindMentor)
	if err != nil || !found || complete || j.ContactID != "c-mentor1" || j.SessionID != "s3" || !j.At.Equal(now.Add(2*time.Second)) ||
		!j.ReceivedAt.Equal(now) {
		t.Fatalf("%+v %v %v %v", j, found, complete, err)
	}
	e.deliver(e.signed(leave("h", room, e.userID("u1", 2), "s2", now.Add(time.Second), time.Minute).body()))
	if conns, complete, _ := e.feed.Connections(e.ctx, loc, 1); !complete || len(conns) != 2 {
		t.Fatal(conns, complete)
	}
	// a session without a join instant (another parser may report one) is no join fact, and a gap
	mAlias := e.admission("mentor1", 1).Alias
	d, _ := e.connections(mAlias)
	left := now.Add(time.Minute)
	d.Sessions = append([]room4meetingus.SessionFact{{SessionID: "s0", Slot: 1, LeaveAt: &left, LeaveReceivedAt: &left, Leaves: 1}}, d.Sessions...)
	e.put(room4meetingus.ConnectionsKey(loc, 1, mAlias), &d)
	if j, found, complete, _ := e.feed.FirstJoin(e.ctx, loc, 1, c.KindMentor); !found || complete || j.SessionID != "s3" {
		t.Fatalf("%+v %v %v", j, found, complete)
	}
	// an unattributed join (after the credential expired) is no join fact either
	e.deliver(e.signed(join("i", room, e.userID("mentor1", 1), "s00", now.Add(-time.Hour)).body()))
	if j, _, _, _ := e.feed.FirstJoin(e.ctx, loc, 1, c.KindMentor); j.SessionID != "s3" {
		t.Fatalf("%+v", j)
	}
	// a connection still open long after the close is a lost leave (settleable)
	e.deliver(e.signed(join("k", room, e.userID("u2", 1), "s9", now).body()))
	e.clk.Add(time.Hour)
	fs, _ = e.feed.ConnectionFacts(e.ctx, loc, 1)
	if !slices.Contains(fs.Gaps, Gap{Code: room4meetingus.GapLostLeave, Class: room4meetingus.GapSettleable, ContactID: "c-u2"}) {
		t.Fatalf("%+v", fs.Gaps)
	}
}

func TestEarlierJoinOrder(t *testing.T) {
	t0 := time.Unix(1800000000, 0)
	a := JoinFact{ContactID: "a", At: t0, ReceivedAt: t0}
	for _, x := range []struct {
		b    JoinFact
		want bool
	}{
		{JoinFact{ContactID: "b", At: t0.Add(time.Second), ReceivedAt: t0}, true},
		{JoinFact{ContactID: "b", At: t0.Add(-time.Second), ReceivedAt: t0}, false},
		{JoinFact{ContactID: "b", At: t0, ReceivedAt: t0.Add(time.Second)}, true},
		{JoinFact{ContactID: "b", At: t0, ReceivedAt: t0.Add(-time.Second)}, false},
		{JoinFact{ContactID: "b", At: t0, ReceivedAt: t0}, true},
		{JoinFact{ContactID: "0", At: t0, ReceivedAt: t0}, false},
	} {
		if earlierJoin(a, x.b) != x.want {
			t.Fatalf("%+v", x.b)
		}
	}
}

// A participant whose first admission was never revealed (Pending) is not
// listed in the facts, like AdmittedPeople.
func TestFactsSkipPendingParticipants(t *testing.T) {
	e := newEnv(t)
	e.admitted("u1", 1)
	e.admitted("u2", 1)
	g := e.gate()
	for i := range g.Participants {
		if g.Participants[i].UserID == "u2" {
			g.Participants[i].Pending = true
		}
	}
	e.put(room4meetingus.EpochKey(loc, 1), &g)
	fs, err := e.feed.ConnectionFacts(e.ctx, loc, 1)
	if _, listed := fs.Participants["c-u2"]; err != nil || listed {
		t.Fatalf("%+v %v", fs, err)
	}
	if _, listed := fs.Participants["c-u1"]; !listed {
		t.Fatalf("%+v", fs)
	}
}
