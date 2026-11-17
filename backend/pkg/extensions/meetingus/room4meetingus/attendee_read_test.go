// Copyright (c) 2026 Sneat.co
package room4meetingus

import (
	"context"
	"errors"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"reflect"
	"testing"
)

func TestAttendeeInTxPrivateFacts(t *testing.T) {
	for _, mode := range []string{"absent", "consent", "revoked-only", "mirror-only", "both"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			if mode == "consent" {
				e.consent("u1", c.ConsentYes, "synthetic-wording")
			}
			if mode == "mirror-only" || mode == "both" {
				e.put(AttendeeKey(loc, "u1"), &c.Attendee{Removed: &c.AttendeeRemoval{At: tStart, By: "host01", Reason: c.ReasonNotFound}})
			}
			if mode == "revoked-only" || mode == "both" {
				e.put(RevocationKey(loc, "u1"), &RevocationRecord{UserID: "u1", Reason: c.ReasonNotFound, RevokedAt: tStart})
			}
			before := e.db.writtenJSON()
			var got c.AttendeeSnapshot
			err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) (err error) {
				got, err = e.svc.AttendeeInTx(ctx, tx, subject, "u1")
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Revoked != (mode == "revoked-only" || mode == "both") {
				t.Fatalf("revocation presence=%v", got.Revoked)
			}
			if (got.Attendee != nil) != (mode == "consent" || mode == "mirror-only" || mode == "both") {
				t.Fatal("wrong attendee presence")
			}
			if mode == "consent" && got.Attendee.Consents.Broadcast.Answer != c.ConsentYes {
				t.Fatal("lost consent")
			}
			if mode == "mirror-only" && got.Attendee.Removed == nil {
				t.Fatal("lost mirror")
			}
			if before != e.db.writtenJSON() || e.roomExists() {
				t.Fatal("read mutated room state")
			}
		})
	}
}

func TestAttendeeInTxValidationAndReadFailure(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct {
		sub c.Subject
		uid string
	}{{c.Subject{}, "u1"}, {c.Subject{Product: "unbound", SpaceID: space, MeetingID: meetingID}, "u1"}, {subject, ""}, {subject, "bad/id"}} {
		_, err := e.svc.AttendeeInTx(e.ctx, noAttendeeReads{}, tc.sub, tc.uid)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.AttendeeInTx(e.ctx, nil, subject, "u1"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	for _, path := range []string{"/attendees/u1$", "/revocations/u1$"} {
		e.db.fault = failNth("read", path, 1)
		var got c.AttendeeSnapshot
		err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) (err error) {
			got, err = e.svc.AttendeeInTx(ctx, tx, subject, "u1")
			return err
		})
		if err == nil || !reflect.DeepEqual(got, c.AttendeeSnapshot{}) {
			t.Fatalf("error=%v snapshot=%+v", err, got)
		}
	}
}

// Any read during request validation is a regression.
type noAttendeeReads struct{ dal.ReadSession }

func (noAttendeeReads) GetMulti(context.Context, []record.Record) error {
	panic("invalid request read storage")
}
