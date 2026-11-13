package roomtest

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func TestConsentFakes(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	k := record.NewKeyWithID("groups", "g1")
	err := db.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
		d := NewDisclosure(c.ConsentDisclosure{WordingID: "w1", Version: 1})
		subj := c.DisclosureSubject{Subject: c.Subject{MeetingID: "m1"}, SeriesID: "s1"}
		if got, err := d.CurrentDisclosure(ctx, tx, subj); err != nil || got.WordingID != "w1" {
			t.Fatal(got, err)
		}
		d.Set(c.ConsentDisclosure{WordingID: "w2"}, nil)
		d.ReadThrough(k)
		if got, err := d.CurrentDisclosure(ctx, tx, subj); err != nil || got.WordingID != "w2" || d.Get().WordingID != "w2" {
			t.Fatal(got, err)
		}
		if _, err := d.CurrentDisclosure(ctx, failingTx{tx}, subj); err == nil {
			t.Fatal("read error not returned")
		}
		d.Set(c.ConsentDisclosure{}, errors.New("down"))
		d.ReadThrough()
		if _, err := d.CurrentDisclosure(ctx, tx, subj); err == nil {
			t.Fatal("no error")
		}
		if n, last := d.Calls(); n != 4 || last.SeriesID != "s1" {
			t.Fatal(n, last)
		}

		r := NewRecording(false)
		member := c.RecordingQuery{UserID: "u1", Kind: c.KindMember, Connected: true}
		if got, err := r.RecordingRights(ctx, tx, member); err != nil || !got.CanRequest || !got.CanControl {
			t.Fatal(got, err)
		}
		led := NewRecording(true)
		if got, _ := led.RecordingRights(ctx, tx, member); got.CanRequest || got.CanControl {
			t.Fatal("a member in a mentor-led group", got)
		}
		r.ReadThrough(k)
		r.Decide(func(c.RecordingQuery) (c.RecordingRights, error) { return c.RecordingRights{}, errors.New("down") })
		if _, err := r.RecordingRights(ctx, tx, member); err == nil {
			t.Fatal("no error")
		}
		if _, err := r.RecordingRights(ctx, failingTx{tx}, member); err == nil {
			t.Fatal("read error not returned")
		}
		if q := r.Queries(); len(q) != 3 || q[0].UserID != "u1" {
			t.Fatal(q)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRosterFake(t *testing.T) {
	r := NewRoster(c.SessionMember{ContactID: "c1", UserID: "u1", Kind: c.KindMember})
	got, err := r.SessionRoster(context.Background(), nil, c.Subject{})
	if err != nil || len(got) != 1 || got[0].UserID != "u1" || r.Calls() != 1 {
		t.Fatal(got, err)
	}
	got[0].UserID = "changed"
	r.Set(nil, errors.New("down"))
	if got, err := r.SessionRoster(context.Background(), nil, c.Subject{}); err == nil || len(got) != 0 || r.Calls() != 2 {
		t.Fatal(got, err)
	}
}
