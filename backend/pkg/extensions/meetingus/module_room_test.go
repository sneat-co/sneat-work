package meetingus

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/api4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/daily4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

type factory struct{}

func (factory) ExtensionID() coretypes.ExtID                 { return "commitius" }
func (factory) NewRecordData() dbo4meetingus.MeetingInstance { return &dbo4meetingus.Meeting{} }

type noTransport struct{ p.Transport }

type recovery struct{}

func (recovery) RecoverIntent(context.Context, room4meetingus.IntentFailure) error { return nil }

func paths(m extension.Config) []string {
	var out []string
	m.Register(extension.NewModuleRegistrationArgs(func(method, path string, _ http.HandlerFunc) {
		out = append(out, method+" "+path)
	}, nil))
	sort.Strings(out)
	return out
}

func TestModuleMountsNoRoomEndpoint(t *testing.T) {
	if got := paths(Module()); len(got) != 1 || got[0] != "POST /meetingus/about" {
		t.Fatal(got)
	}
}

func TestModuleWithRoom(t *testing.T) {
	m, err := ModuleWithRoom(
		room4meetingus.WithClock(func() time.Time { return time.Unix(0, 0) }),
		room4meetingus.WithTransport("acct1", p.ModeTest, noTransport{}),
		room4meetingus.WithAliasKey(p.NewSecret("0123456789abcdef0123456789abcdef")),
		room4meetingus.WithIntentRecovery(recovery{}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
			Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}}),
	)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 4, DelayersCount: 0})
	got := paths(m)
	want := []string{"POST " + api4meetingus.RoomEnterPath, "POST " + api4meetingus.RoomEnterStatusPath, "POST " + api4meetingus.RoomStatePath, "POST /meetingus/about"}
	sort.Strings(want)
	for i := range want {
		if got[i] != want[i] {
			t.Fatal(got)
		}
	}
	if _, err := ModuleWithRoom(); !errors.Is(err, room4meetingus.ErrInvalidConfig) {
		t.Fatal(err)
	}
}

type stubVerifier struct{}

func (stubVerifier) Verify([]byte, http.Header, time.Time) (string, error) {
	return "", p.ErrUnauthenticated
}

type stubParser struct{}

func (stubParser) ParseEvent([]byte) p.Event { return p.Event{} }

func roomOpts(extra ...room4meetingus.Option) []room4meetingus.Option {
	return append([]room4meetingus.Option{
		room4meetingus.WithClock(func() time.Time { return time.Unix(0, 0) }),
		room4meetingus.WithTransport("acct1", p.ModeTest, noTransport{}),
		room4meetingus.WithAliasKey(p.NewSecret("0123456789abcdef0123456789abcdef")),
		room4meetingus.WithIntentRecovery(recovery{}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
			Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}}),
	}, extra...)
}

func TestModuleWithRoomAndProviderFeed(t *testing.T) {
	m, err := ModuleWithRoom(roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Verifier: stubVerifier{}, Parser: stubParser{}}))...)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 5, DelayersCount: 0})
	found := false
	for _, s := range paths(m) {
		found = found || s == "POST "+api4meetingus.RoomProviderEventsPath
	}
	if !found {
		t.Fatal(paths(m))
	}
	// an incomplete feed is a configuration error, not a silently missing endpoint
	if _, err := ModuleWithRoom(roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Parser: stubParser{}}))...); err == nil {
		t.Fatal("feed without a verifier accepted")
	}
}

func TestRoomModulePresenceObserver(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls int
	}{{"configured", 1}, {"nil", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			const userID, requestID = "member1", "room-request-001"
			now := func() time.Time { return time.Unix(1800003600, 0).UTC() }
			key := []byte("fixture-hook-key-0123456789abcdef")
			fake := dailyfake.New(now, dailyfake.WithWebhooks(key))
			transport, err := daily4meetingus.New(daily4meetingus.Config{
				Mode: p.ModeTest, RoomHost: "fake.daily.test", APIKey: p.NewSecret(fake.APIKey()),
				HTTPClient: fake.Client(), Now: now,
			})
			if err != nil {
				t.Fatal(err)
			}
			verifier, err := daily4meetingus.NewWebhookVerifier([]daily4meetingus.WebhookSecret{
				{Account: "acct1", Secret: p.NewSecret(base64.StdEncoding.EncodeToString(key))},
			}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}

			loc := room4meetingus.Location{Product: "commitius", SpaceID: "space1", MeetingID: "meeting1"}
			subject := c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}
			db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
			ctx := facade.WithSneatDB(t.Context(), db)
			admissionKey := room4meetingus.AdmissionKey(loc, 1, room4meetingus.AttemptID(userID, requestID))
			assertJoined := func(ctx context.Context) {
				t.Helper()
				admission := &room4meetingus.AdmissionRecord{}
				rec := record.NewRecordWithData(admissionKey, admission)
				if err := db.GetMulti(ctx, []record.Record{rec}); err != nil || !rec.Exists() ||
					admission.JoinedAt == nil || !admission.JoinedAt.Equal(now()) || admission.State != room4meetingus.AdmissionJoined {
					t.Fatalf("join not committed: exists=%t state=%s err=%v", rec.Exists(), admission.State, err)
				}
			}
			feed := room4meetingus.ProviderFeed{Verifier: verifier, Parser: daily4meetingus.WebhookParser{}}
			calls := 0
			if tc.calls > 0 {
				feed.OnPresenceChanged = func(ctx context.Context, got c.Subject, epoch int) {
					calls++
					if got != subject || epoch != 1 {
						t.Fatalf("presence hint = %+v epoch %d, want %+v epoch 1", got, epoch, subject)
					}
					assertJoined(ctx)
				}
			}
			auth := roomtest.NewAuthority(c.EntryDecision{
				Allowed: true, DecisionID: "decision1", ValidUntil: now().Add(time.Minute), SpaceID: loc.SpaceID,
				ContactID: "contact1", Kind: c.KindMember, MaxDevices: 1,
			})
			schedule := roomtest.NewSchedule(c.Schedule{
				MeetingID: loc.MeetingID, OccurrenceRevision: "rev1", Kind: c.SessionGroup, SeriesID: "series1",
				OpensAt: now().Add(-5 * time.Minute), StartsAt: now(), EndsAt: now().Add(20 * time.Minute),
			})
			m, err := NewRoomModule(room4meetingus.WithClock(now), room4meetingus.WithTransport("acct1", p.ModeTest, transport),
				room4meetingus.WithAliasKey(p.NewSecret("0123456789abcdef0123456789abcdef")), room4meetingus.WithIntentRecovery(recovery{}),
				room4meetingus.WithProduct(room4meetingus.ProductBinding{
					Product: loc.Product, Authority: auth, Schedule: schedule, Meetings: factory{},
				}), room4meetingus.WithProviderFeed(feed))
			if err != nil {
				t.Fatal(err)
			}
			admitted, err := m.Room.Enter(ctx, room4meetingus.EnterRequest{
				Location: loc, UserID: userID, RequestID: requestID, Role: c.RoleParticipant,
			})
			if err != nil || admitted.Outcome != room4meetingus.OutcomeAdmitted {
				t.Fatalf("admission: %s %s %v", admitted.Outcome, admitted.Reason, err)
			}
			if _, err := fake.Join(path.Base(admitted.RoomURL), admitted.Credential.Reveal()); err != nil {
				t.Fatal(err)
			}
			events := fake.TakeWebhooks()
			if len(events) != 1 {
				t.Fatalf("got %d signed deliveries, want 1", len(events))
			}

			router := http.NewServeMux()
			m.Config.Register(extension.NewModuleRegistrationArgs(func(method, path string, handler http.HandlerFunc) {
				router.HandleFunc(method+" "+path, handler)
			}, nil))
			req := httptest.NewRequest(http.MethodPost, api4meetingus.RoomProviderEventsPath, bytes.NewReader(events[0].Body))
			req.Header = events[0].Header
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req.WithContext(ctx))
			if rec.Code != http.StatusOK || rec.Body.String() != `{"result":"accepted"}` || calls != tc.calls {
				t.Fatalf("delivery: %d %s, got %d hints, want %d", rec.Code, rec.Body.String(), calls, tc.calls)
			}
			assertJoined(ctx)
		})
	}
}

func TestModuleWithRoomAndAgenda(t *testing.T) {
	feed := room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Verifier: stubVerifier{}, Parser: stubParser{}})
	agenda := room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Agenda: roomtest.NewAgendaPlan(c.AgendaPlan{})})
	opts := roomOpts(feed)
	opts[len(opts)-2] = agenda // replaces the agenda-less binding
	m, err := ModuleWithRoom(opts...)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 7, DelayersCount: 0})
	n := 0
	for _, s := range paths(m) {
		if s == "POST "+api4meetingus.RoomAgendaPath || s == "POST "+api4meetingus.RoomAgendaAdjustPath {
			n++
		}
	}
	if n != 2 {
		t.Fatal(paths(m))
	}
	// without a provider feed there is no evidence: no agenda endpoints
	opts = roomOpts()
	opts[len(opts)-1] = agenda
	if m, err = ModuleWithRoom(opts...); err != nil || len(paths(m)) != 4 {
		t.Fatal(paths(m), err)
	}
}

// The consent endpoints are mounted only when some product has a
// disclosure source; they need no provider feed.
func TestModuleWithRoomAndConsent(t *testing.T) {
	consent := room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{})})
	opts := roomOpts()
	opts[len(opts)-1] = consent
	m, err := ModuleWithRoom(opts...)
	if err != nil {
		t.Fatal(err)
	}
	extension.AssertExtension(t, m, extension.Expected{ExtID: const4meetingus.ExtensionID, HandlersCount: 7, DelayersCount: 0})
	n := 0
	for _, s := range paths(m) {
		switch s {
		case "POST " + api4meetingus.RoomConsentPath, "POST " + api4meetingus.RoomConsentRequestPath, "POST " + api4meetingus.RoomConsentAnswerPath:
			n++
		}
	}
	if n != 3 {
		t.Fatal(paths(m))
	}
	// with a feed and an agenda too: every endpoint
	opts = roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Verifier: stubVerifier{}, Parser: stubParser{}}))
	opts[len(opts)-2] = room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{}),
		Agenda: roomtest.NewAgendaPlan(c.AgendaPlan{})})
	if m, err = ModuleWithRoom(opts...); err != nil || len(paths(m)) != 10 {
		t.Fatal(paths(m), err)
	}
	// with the per-member status policy: room_consent_members too (A6)
	opts = roomOpts()
	opts[len(opts)-1] = room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "commitius", Authority: roomtest.NewAuthority(c.EntryDecision{}),
		Schedule: roomtest.NewSchedule(c.Schedule{}), Meetings: factory{}, Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{}),
		Roster: roomtest.NewRoster(), ConsentMemberStatusVisible: true})
	if m, err = ModuleWithRoom(opts...); err != nil || len(paths(m)) != 8 || !slices.Contains(paths(m), "POST "+api4meetingus.RoomConsentMembersPath) {
		t.Fatal(paths(m), err)
	}
}

// NewRoomModule returns ModuleWithRoom's extension and the room service the
// host drives (Tick) and hands to the product (RoomLifecycle).
func TestNewRoomModule(t *testing.T) {
	m, err := NewRoomModule(roomOpts()...)
	if err != nil || m.Room == nil {
		t.Fatal(err)
	}
	var _ c.RoomLifecycle = m.Room
	same, _ := ModuleWithRoom(roomOpts()...)
	if !slices.Equal(paths(m.Config), paths(same)) {
		t.Fatal(paths(m.Config))
	}
	if _, err := NewRoomModule(); !errors.Is(err, room4meetingus.ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := NewRoomModule(roomOpts(room4meetingus.WithProviderFeed(room4meetingus.ProviderFeed{Parser: stubParser{}}))...); err == nil {
		t.Fatal("feed without a verifier accepted")
	}
}
