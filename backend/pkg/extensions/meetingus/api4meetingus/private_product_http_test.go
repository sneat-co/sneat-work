package api4meetingus

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/feed4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomagenda4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/roomconsent4meetingus"
)

type httpMeetingFactory coretypes.ExtID

func (f httpMeetingFactory) ExtensionID() coretypes.ExtID { return coretypes.ExtID(f) }
func (httpMeetingFactory) NewRecordData() dbo4meetingus.MeetingInstance {
	return &dbo4meetingus.Meeting{}
}

// Neither refusals nor status for an unknown product may call the provider or recovery.
type unusedHTTPTransport struct{ p.Transport }
type unusedHTTPRecovery struct{ room4meetingus.IntentRecovery }

func TestPrivateProductAndUnknownHaveIdenticalGenericHTTPResponses(t *testing.T) {
	at := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(t.Context(), db), "u1")
	previous := apicore.VerifyRequestAndCreateUserContext
	apicore.VerifyRequestAndCreateUserContext = func(http.ResponseWriter, *http.Request, verify.RequestOptions) (facade.ContextWithUser, error) {
		return ctx, nil
	}
	t.Cleanup(func() { apicore.VerifyRequestAndCreateUserContext = previous })
	hidden := roomtest.NewAuthority(c.EntryDecision{Reason: c.ReasonCancelled})
	group := roomtest.NewAuthority(c.EntryDecision{Reason: c.ReasonCancelled})
	schedule := roomtest.NewSchedule(c.Schedule{})
	room, err := room4meetingus.New(room4meetingus.WithClock(func() time.Time { return at }),
		room4meetingus.WithTransport("fixture", p.ModeTest, unusedHTTPTransport{}),
		room4meetingus.WithAliasKey(p.NewSecret(strings.Repeat("x", p.MinAliasKeyLen))),
		room4meetingus.WithIntentRecovery(unusedHTTPRecovery{}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "private", Authority: hidden, Schedule: schedule, Meetings: httpMeetingFactory("private"), Kinds: c.ShowKinds(), Room: room4meetingus.RoomShow, InProcessOnly: true}),
		room4meetingus.WithProduct(room4meetingus.ProductBinding{Product: "group", Authority: group, Schedule: schedule, Meetings: httpMeetingFactory("group")}),
	)
	if err != nil {
		t.Fatal(err)
	}
	consent, err := roomconsent4meetingus.New(room)
	if err != nil {
		t.Fatal(err)
	}
	handlers := routes(room)
	register := func(_ string, path string, h http.HandlerFunc) { handlers[path] = h }
	RegisterAgendaRoutes(register, roomagenda4meetingus.New(room, &feed4meetingus.Feed{}))
	RegisterConsentRoutes(register, consent)
	RegisterConsentMembersRoute(register, consent)
	bodies := map[string]string{
		RoomEnterPath: enterBody, RoomEnterStatusPath: enterBody, RoomStatePath: roomBody,
		RoomAgendaPath: roomBody, RoomAgendaAdjustPath: `{"product":"commitius","spaceID":"s1","meetingID":"m1","requestID":"adjust-request-0001","kind":"early_end_vote","basedOnVersion":12,"vote":"approve","requestedAt":"2027-01-15T09:03:20.000Z"}`,
		RoomConsentPath: roomBody, RoomConsentRequestPath: goldenBodies(t, "consent-view-wire.json", "requestBody")[0],
		RoomConsentAnswerPath:  `{"product":"commitius","spaceID":"s1","meetingID":"m1","choice":"withdraw_series"}`,
		RoomConsentMembersPath: goldenBodies(t, "consent-members-wire.json", "requestBody")[0],
	}
	for path, h := range handlers {
		t.Run(path, func(t *testing.T) {
			body, ok := bodies[path]
			if !ok || !strings.Contains(body, "commitius") {
				t.Fatalf("missing valid request for %s", path)
			}
			priv := call(t, h, strings.Replace(body, "commitius", "private", 1))
			unknown := call(t, h, strings.Replace(body, "commitius", "unknown", 1))
			if priv.Code != http.StatusOK || priv.Code != unknown.Code || priv.Body.String() != unknown.Body.String() || !reflect.DeepEqual(priv.Header(), unknown.Header()) {
				t.Fatalf("private %d %s %v; unknown %d %s %v", priv.Code, priv.Body, priv.Header(), unknown.Code, unknown.Body, unknown.Header())
			}
		})
	}
	if len(hidden.Queries()) != 0 || schedule.Calls() != 0 {
		t.Fatal("private policy or schedule was consulted")
	}
	served := call(t, handlers[RoomStatePath], strings.Replace(roomBody, "commitius", "group", 1))
	if served.Code != http.StatusOK || !strings.Contains(served.Body.String(), `"reason":"cancelled"`) || len(group.Queries()) != 1 {
		t.Fatalf("group state failed to reach its own authority: %d %s", served.Code, served.Body)
	}
}
