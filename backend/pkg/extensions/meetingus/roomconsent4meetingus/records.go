package roomconsent4meetingus

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

const requestsCollection = "recordingConsentRequests"

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p)) + ":" + p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RequestsKey is the series' open recording requests:
// spaces/{s}/ext/meetingus/recordingConsentRequests/{digest(product, series)}.
func RequestsKey(loc room4meetingus.Location, series string) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKey(loc.SpaceID, const4meetingus.ExtensionID, requestsCollection, digest(string(loc.Product), series))
}

// Scope of a request: the whole series or one call.
type Scope string

// Request scopes.
const (
	ScopeSeries Scope = "series"
	ScopeCall   Scope = "call"
)

// Ask is one request to record. ID is the server's id the answers name;
// ClientRequestID makes the asker's retry idempotent.
type Ask struct {
	ID              string    `json:"id" firestore:"id"`
	Scope           Scope     `json:"scope" firestore:"scope"`
	MeetingID       string    `json:"meetingID" firestore:"meetingID"`
	OccurrenceStart time.Time `json:"occurrenceStart" firestore:"occurrenceStart"`
	AskedBy         string    `json:"askedBy" firestore:"askedBy"`
	AskedByContact  string    `json:"askedByContact" firestore:"askedByContact"`
	ClientRequestID string    `json:"clientRequestID" firestore:"clientRequestID"`
	AskedAt         time.Time `json:"askedAt" firestore:"askedAt"`
	LapsesAt        time.Time `json:"lapsesAt" firestore:"lapsesAt"`
}

func (a *Ask) open(now time.Time) bool { return a != nil && now.Before(a.LapsesAt) }

// RequestsRecord holds a series' requests: at most one series ask and one
// call ask per meeting (at most MaxCallAsks, lapsed ones dropped on write).
type RequestsRecord struct {
	Product string `json:"product" firestore:"product"`
	Series  string `json:"series" firestore:"series"`
	// SeriesAsk is the series request (nil: none).
	SeriesAsk *Ask  `json:"seriesAsk,omitempty" firestore:"seriesAsk,omitempty"`
	CallAsks  []Ask `json:"callAsks" firestore:"callAsks"`
}

// callAsk is the call ask of a meeting.
func (r *RequestsRecord) callAsk(meetingID string) *Ask {
	for i := range r.CallAsks {
		if r.CallAsks[i].MeetingID == meetingID {
			return &r.CallAsks[i]
		}
	}
	return nil
}

// live: a call ask is open and still about its call as scheduled now (a
// rescheduled call's ask lapses: its prompt named the old date and time).
func (a *Ask) live(start, now time.Time) bool {
	return a.open(now) && (a.Scope != ScopeCall || a.OccurrenceStart.Equal(start))
}

// open is the request a viewer of meetingID (scheduled at start) sees at
// now: the series ask when open, else the meeting's call ask when live.
func (r *RequestsRecord) open(meetingID string, start, now time.Time) *Ask {
	if r.SeriesAsk.open(now) {
		return r.SeriesAsk
	}
	if a := r.callAsk(meetingID); a.live(start, now) {
		return a
	}
	return nil
}

// byID is the open ask with id at now (series, or the meeting's live call ask).
func (r *RequestsRecord) byID(id, meetingID string, start, now time.Time) *Ask {
	for _, a := range []*Ask{r.SeriesAsk, r.callAsk(meetingID)} {
		if a.live(start, now) && a.ID == id {
			return a
		}
	}
	return nil
}
