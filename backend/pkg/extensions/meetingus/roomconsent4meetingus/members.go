package roomconsent4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// The per-member consent status (follow-up A6, product-owner decision
// 2026-11-13: "We don't need to show on screen who consented and who not
// but it can be on member profile or behind tooltip on consent/recording
// status." / "Should not be in face but should be available"). It is a
// separate, policy-gated read; the per-viewer view (Consent) is unchanged.

// MaxListedMembers bounds the roster a status list is computed for (a
// longer roster is consent_unavailable: the reads stay bounded).
const MaxListedMembers = 64

// Member statuses: two states only. "not_agreed" covers refused,
// unanswered, withdrawn, stale and held alike (they are indistinguishable).
const (
	MemberAgreed    = "agreed"
	MemberNotAgreed = "not_agreed"
)

// MembersRequest is a room_consent_members read.
type MembersRequest struct {
	UserID string
	room4meetingus.Location
	// ETag of the list the client holds (notModified when unchanged).
	ETag string
}

// MemberStatus is one roster person's status for the room's call.
type MemberStatus struct {
	ContactID string `json:"contactId"`
	Status    string `json:"status"`
}

// MembersView is the session roster's status list, in contact id order. A
// view with Reason (not_found or consent_unavailable) carries nothing else;
// a not-modified one is {"notModified":true}.
type MembersView struct {
	Reason      string         `json:"reason,omitempty"`
	Members     []MemberStatus `json:"members"`
	ETag        string         `json:"etag,omitempty"`
	NotModified bool           `json:"notModified,omitempty"`
}

// MarshalJSON writes a reason-only or a not-modified list alone.
func (v MembersView) MarshalJSON() ([]byte, error) {
	type plain MembersView
	switch {
	case v.Reason != "":
		return json.Marshal(struct {
			Reason string `json:"reason"`
		}{v.Reason})
	case v.NotModified:
		return json.Marshal(struct {
			NotModified bool `json:"notModified"`
		}{true})
	}
	return json.Marshal(plain(v))
}

var errBadRoster = errors.New("roomconsent4meetingus: invalid session roster")

// validRoster: at most MaxListedMembers people, valid and unique contact and
// user ids, each a member or the mentor.
func validRoster(roster []c.SessionMember) bool {
	if len(roster) > MaxListedMembers {
		return false
	}
	contacts, users := map[string]bool{}, map[string]bool{}
	for _, m := range roster {
		if !room4meetingus.ValidID(m.ContactID) || !room4meetingus.ValidID(m.UserID) || contacts[m.ContactID] || users[m.UserID] ||
			m.Kind != c.KindMember && m.Kind != c.KindMentor {
			return false
		}
		contacts[m.ContactID], users[m.UserID] = true, true
	}
	return true
}

// Members is the per-member consent status of the room's call (follow-up
// A6): for every person of the product's session roster (the expected
// members and the mentor), "agreed" exactly when MayRecordNow would count
// them for this call (a series or call yes under a current disclosure, no
// held reduction that blocks the meeting, a stream that is not closed, a
// meeting that is not cancelled), else "not_agreed". Only a person the
// authority admits to the session AND who is on that roster may read it;
// everyone else, and every product whose binding does not set
// ConsentMemberStatusVisible, gets the same not_found. It reads, per
// person, the stream head, the call summary and the hold (three small
// documents, whatever the streams' lengths; the roster is capped at
// MaxListedMembers). It never writes.
func (s *Service) Members(ctx context.Context, req MembersRequest) (MembersView, error) {
	if !room4meetingus.ValidID(req.UserID) || !validLocation(req.Location) || len(req.ETag) > 64 {
		return MembersView{}, room4meetingus.ErrInvalidRequest
	}
	if err := s.room.LimitUser(ctx, room4meetingus.OpConsentMembers, req.UserID); err != nil {
		return MembersView{}, err
	}
	b, ok := s.binding(req.Location)
	if !ok || !b.ConsentMemberStatusVisible || b.Roster == nil {
		return MembersView{Reason: string(c.ReasonNotFound)}, nil
	}
	now := s.room.Now()
	var v MembersView
	err := ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		v, err = s.members(ctx, tx, b, req, now)
		return err
	})
	switch {
	case errors.Is(err, errNotMember):
		return MembersView{Reason: string(c.ReasonNotFound)}, nil
	case errors.Is(err, errBadRoster):
		return MembersView{Reason: ReasonConsentUnavailable}, nil
	case err != nil:
		return MembersView{}, unavailable(err)
	}
	if req.ETag != "" && req.ETag == v.ETag {
		return MembersView{NotModified: true}, nil
	}
	return v, nil
}

// members computes the list through tx (reads only).
func (s *Service) members(ctx context.Context, tx dal.ReadTransaction, b room4meetingus.ProductBinding, req MembersRequest, now time.Time) (
	MembersView, error) {
	loc := req.Location
	m, ok, err := s.room.AuthorizeMember(ctx, tx, b, req.UserID, loc, now)
	if err != nil {
		return MembersView{}, err
	}
	if !ok {
		return MembersView{}, errNotMember
	}
	var st state
	if err := s.readSchedule(ctx, tx, b, loc, &st); err != nil {
		return MembersView{}, err
	}
	roster, err := b.Roster.SessionRoster(ctx, room4meetingus.ReadOnly(tx), c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID})
	if err != nil {
		return MembersView{}, fmt.Errorf("session roster: %w", err)
	}
	if !validRoster(roster) {
		return MembersView{}, errBadRoster
	}
	if !slices.Contains(roster, c.SessionMember{ContactID: m.ContactID, UserID: req.UserID, Kind: m.Kind}) {
		return MembersView{}, errNotMember // only the session's members and mentor
	}
	if st.cur == nil {
		return MembersView{}, errBadRoster // no valid disclosure (or a series the store cannot key): nothing to list
	}
	users := make([]consent.UserID, len(roster))
	for i, r := range roster {
		users[i] = consent.UserID(r.UserID)
	}
	holds, err := readHolds(ctx, tx, loc, users)
	if err != nil {
		return MembersView{}, err
	}
	sums, err := consentstore4meetingus.OnRead(tx).Decisive(ctx, streamKey(loc, st.series, ""), users, st.occ.ID)
	if err != nil {
		return MembersView{}, err
	}
	v := MembersView{Members: make([]MemberStatus, len(roster))}
	for i, r := range roster {
		u := users[i]
		sum, h := sums[u], holds[u]
		status := MemberNotAgreed
		if !st.sched.Cancelled && !sum.Closed() && !h.blocks(st.series, loc.MeetingID) &&
			consent.EffectiveAny(sum.Events(), u, st.occ, st.cur.all(), now).Consented {
			status = MemberAgreed
		}
		v.Members[i] = MemberStatus{ContactID: r.ContactID, Status: status}
	}
	slices.SortFunc(v.Members, func(a, b MemberStatus) int { return strings.Compare(a.ContactID, b.ContactID) })
	v.ETag = membersETag(v.Members)
	return v, nil
}

// membersETag is the list's hash (it holds no clock reading).
func membersETag(ms []MemberStatus) string {
	b, _ := json.Marshal(ms) // plain strings only
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}
