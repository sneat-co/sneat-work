package roomconsent4meetingus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

var _ c.ConsentWithdrawer = (*Service)(nil)

func TestNewNeedsARoom(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, room4meetingus.ErrInvalidConfig) {
		t.Fatal(err)
	}
}

// Nothing is written on a read; the view of a fresh room.
func TestViewOfAFreshRoom(t *testing.T) {
	e := newEnv(t)
	before, _ := e.writes()
	v := e.view("u1")
	if v.Reason != "" || v.Disclosure == nil || v.Disclosure.Locale != "en" || v.Request != nil || v.Mine != MineNone ||
		v.Recording != RecordingOff || v.CanRequest || v.CanControlRecording || v.BasedOnSeq != 0 || v.ETag == "" {
		t.Fatalf("%+v", v)
	}
	if strings.Join(v.Locales, ",") != "en,de,ru" || v.Disclosure.WordingID != wordingV1 || v.Disclosure.Version != 1 || v.Disclosure.Kind != "group" ||
		!strings.Contains(string(v.Disclosure.Facts), `"company":"Petamatic Limited"`) {
		t.Fatalf("%+v", v.Disclosure)
	}
	if de := e.view("u1", "DE"); de.Disclosure.Locale != "de" || de.Disclosure.Hash == v.Disclosure.Hash {
		t.Fatalf("%+v", de.Disclosure)
	}
	if after, w := e.writes(); after != before || w != "" {
		t.Fatal("a read wrote", after-before, w)
	}
	if n := e.lim.count(room4meetingus.OpConsent); n != 2 {
		t.Fatal("rate limit not consulted", n)
	}
	e.inRoom(gateWith("u1"))
	if v := e.view("u1"); !v.CanRequest || !v.CanControlRecording {
		t.Fatal("a connected member of a peer group", v)
	}
}

func TestViewNotModified(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	v := e.view("u1")
	nm, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc, ETag: v.ETag})
	if err != nil || !nm.NotModified || mustJSON(t, nm) != `{"notModified":true}` {
		t.Fatal(nm, err)
	}
	e.ask("u2", ScopeSeries)
	if v2 := e.view("u1"); v2.ETag == v.ETag {
		t.Fatal("an ask must change the etag")
	}
}

// One uniform not_found for a stranger, an unknown product and a product
// without a disclosure source.
func TestViewNotFound(t *testing.T) {
	e := newEnv(t)
	for _, req := range []Request{
		{UserID: "stranger1", Location: loc},
		{UserID: "u1", Location: room4meetingus.Location{Product: "unknown", SpaceID: space, MeetingID: meetingID}},
		{UserID: "u1", Location: room4meetingus.Location{Product: noConsent, SpaceID: space, MeetingID: meetingID}},
	} {
		v, err := e.cs.Consent(e.ctx, req)
		if err != nil || mustJSON(t, v) != `{"reason":"not_found"}` {
			t.Fatal(req, v, err)
		}
	}
}

func TestViewInvalidRequests(t *testing.T) {
	e := newEnv(t)
	for _, req := range []Request{
		{UserID: "", Location: loc},
		{UserID: "u1", Location: room4meetingus.Location{Product: product, SpaceID: space}},
		{UserID: "u1", Location: loc, Locale: strings.Repeat("a", 36)},
		{UserID: "u1", Location: loc, ETag: strings.Repeat("a", 65)},
	} {
		if _, err := e.cs.Consent(e.ctx, req); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Fatal(req, err)
		}
	}
	e.lim.set(room4meetingus.OpConsent, true)
	var rl *room4meetingus.RateLimitedError
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.As(err, &rl) {
		t.Fatal(err)
	}
}

func TestViewLocaleUnsupported(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	e.ask("u2", ScopeSeries)
	v := e.view("u1", "fr")
	if v.Reason != ReasonWordingUnsupported || v.Disclosure != nil || strings.Join(v.Locales, ",") != "en,de,ru" ||
		v.Request == nil || v.Request.Disclosure != nil || v.Mine != MineAnswerNeeded {
		t.Fatalf("%+v", v)
	}
	if bad := e.view("u1", "x"); bad.Reason != ReasonWordingUnsupported {
		t.Fatal(bad)
	}
}

// The disclosure source failing, or an invalid disclosure: consent_unavailable.
func TestViewConsentUnavailable(t *testing.T) {
	e := newEnv(t)
	e.disc.Set(c.ConsentDisclosure{}, errors.New("down"))
	if v := e.view("u1"); mustJSON(t, v) != `{"reason":"consent_unavailable"}` {
		t.Fatal(v)
	}
	bad := baseDisclosure()
	bad.Kind = c.SessionOneToOne
	e.disc.Set(bad, nil)
	if v := e.view("u1"); v.Reason != ReasonConsentUnavailable {
		t.Fatal(v)
	}
}

// Failures of what a view reads are service errors.
func TestViewReadFailures(t *testing.T) {
	e := newEnv(t)
	e.auth.Set(c.EntryDecision{}, errors.New("authority down"))
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e = newEnv(t)
	e.sched.Set(c.Schedule{}, errors.New("schedule down"))
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e = newEnv(t)
	other := baseSchedule()
	other.MeetingID = "elsewhere"
	e.sched.Set(other, nil)
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal("a schedule of another meeting", err)
	}
	for _, key := range []string{"recordingConsentRequests", "/epochs/1", "recordingConsents/"} {
		e = newEnv(t)
		e.inRoom(gateWith("u1"))
		e.ask("u1", ScopeSeries)
		k := key
		e.db.setFault(func(op, key string) error {
			if op == "read" && strings.Contains(key, k) {
				return errors.New("read failed")
			}
			return nil
		})
		if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
			t.Fatal(k, err)
		}
	}
	// a room whose current epoch has no gate; a requests record of another series
	e = newEnv(t)
	e.put(room4meetingus.RoomKey(loc), &room4meetingus.RoomRecord{CurrentEpoch: 2})
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e = newEnv(t)
	e.put(RequestsKey(loc, series), &RequestsRecord{Product: string(product), Series: "elsewhere"})
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	// no database at all
	noDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, errors.New("no database") })
	if _, err := e.cs.Consent(noDB, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
}

// Recording rights: the product's policy, with the viewer's connection.
func TestViewRights(t *testing.T) {
	e := newEnv(t)
	if v := e.view("mentor1"); v.CanRequest || v.CanControlRecording {
		t.Fatal("a mentor in a peer group", v)
	}
	e.rec.Decide(func(q c.RecordingQuery) (c.RecordingRights, error) { return c.PeerOrMentorRights(q, true), nil })
	if v := e.view("mentor1"); v.CanRequest {
		t.Fatal("not connected", v)
	}
	g := gateWith("mentor1")
	g.Participants[0].Kind = "mentor"
	e.inRoom(g)
	if v := e.view("mentor1"); !v.CanRequest || !v.CanControlRecording {
		t.Fatal("a connected mentor in a mentor-led group", v)
	}
	q := e.rec.Queries()
	if last := q[len(q)-1]; !last.Connected || last.SeriesID != series || last.ContactID != "c-mentor1" || last.Kind != c.KindMentor ||
		last.SessionKind != c.SessionGroup {
		t.Fatalf("%+v", last)
	}
	left := time.Now()
	g.Connections[0].LeftAt = &left
	e.inRoom(g)
	if v := e.view("mentor1"); v.CanRequest {
		t.Fatal("left", v)
	}
	e.rec.Decide(func(c.RecordingQuery) (c.RecordingRights, error) {
		return c.RecordingRights{CanRequest: true}, errors.New("down")
	})
	if v := e.view("mentor1"); v.CanRequest || v.CanControlRecording {
		t.Fatal("a failing policy grants nothing", v)
	}
	// a product without a recording policy
	none := newEnv(t, func(b *room4meetingus.ProductBinding) { b.Recording = nil })
	if v := none.view("u1"); v.CanRequest || v.CanControlRecording {
		t.Fatal(v)
	}
}
