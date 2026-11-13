package room4meetingus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func TestHarnessDetectsViolations(t *testing.T) {
	db := newRecDB()
	ctx := context.Background()
	k := record.NewKeyWithID("c", "d")
	run := func(f func(tx *recTx) error) error {
		return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return f(tx.(*recTx))
		})
	}
	rec := func() record.Record { return record.NewRecordWithData(k, &map[string]any{"a": 1}) }
	cases := map[string]func(tx *recTx) error{
		"read after write": func(tx *recTx) error {
			_ = tx.Set(ctx, rec())
			return tx.GetMulti(ctx, []record.Record{rec()})
		},
		"exists after write": func(tx *recTx) error {
			_ = tx.Set(ctx, rec())
			_, err := tx.Exists(ctx, k)
			return err
		},
		"get after write": func(tx *recTx) error {
			_ = tx.Insert(ctx, rec())
			return tx.Get(ctx, rec())
		},
		"query after write": func(tx *recTx) error {
			_ = tx.Delete(ctx, k)
			_, err := tx.ExecuteQueryToRecordsReader(ctx, nil)
			return err
		},
		"recordset query after write": func(tx *recTx) error {
			_ = tx.DeleteMulti(ctx, []*record.Key{k})
			_, err := tx.ExecuteQueryToRecordsetReader(ctx, nil)
			return err
		},
		"double set": func(tx *recTx) error {
			_ = tx.SetMulti(ctx, []record.Record{rec()})
			return tx.InsertMulti(ctx, []record.Record{rec()})
		},
		"prefix update": func(tx *recTx) error {
			_ = tx.Update(ctx, k, []update.Update{update.ByFieldName("a", 1)})
			return tx.UpdateRecord(ctx, rec(), []update.Update{update.ByFieldName("a.b", 1)})
		},
		"same path": func(tx *recTx) error {
			return tx.UpdateMulti(ctx, []*record.Key{k}, []update.Update{update.ByFieldPath(update.FieldPath{"x", "y"}, 1), update.ByFieldName("x.y", 2)})
		},
	}
	for name, f := range cases {
		db.violations = nil
		if err := run(f); !errors.Is(err, errHarness) || len(db.violations) != 1 {
			t.Errorf("%s: %v %v", name, err, db.violations)
		}
	}
	// disjoint paths and reads before writes are fine
	db.violations = nil
	err := run(func(tx *recTx) error {
		if _, err := tx.Exists(ctx, k); err != nil {
			return err
		}
		if err := tx.Get(ctx, rec()); err != nil && !strings.Contains(err.Error(), "not found") {
			return err
		}
		return tx.UpdateMulti(ctx, []*record.Key{record.NewKeyWithID("c", "e")}, nil)
	})
	if errors.Is(err, errHarness) || len(db.violations) != 0 || conflicts("a.b", "a.c") || !conflicts("a", "a.b") {
		t.Fatal(err, db.violations)
	}
}

func TestHappyPath(t *testing.T) {
	e := newEnv(t)
	res := e.mustAdmit("u1", 1)
	if res.RoomURL == "" || !strings.HasPrefix(res.RoomURL, "https://fake.daily.test/grpt-") || res.Attempt != AttemptAdmitted ||
		res.Admission != AdmissionMinted || res.CredentialExpiresAt != e.clk.Now().Add(DefaultTokenLifetime) ||
		res.ClosesAt != tStart.Add(30*time.Minute) || res.OpensAt != tStart.Add(-5*time.Minute) || res.StartsAt != tStart {
		t.Fatalf("%+v", res)
	}
	g := e.gate(1)
	if g.Provider.State != ProviderReady || len(g.Credentials) != 1 || g.Credentials[0].Slot != 1 || len(g.OpenAdmissions) != 0 ||
		len(g.Participants) != 1 || g.MeetingKey != dbo4meetingus.NewMeetingKey(space, product, meetingID).String() {
		t.Fatalf("%+v", g)
	}
	// the token really admits one connection with the slot user id
	if _, err := e.fake.Join(g.RoomName, res.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	att := e.attempt("u1", 1)
	adm := e.admission("u1", 1)
	if att.State != AttemptAdmitted || adm.State != AdmissionMinted || adm.ActualExpiry == nil || *adm.ActualExpiry != res.CredentialExpiresAt {
		t.Fatal(att, adm)
	}
	var m dbo4meetingus.Meeting
	if !e.get(dbo4meetingus.NewMeetingKey(space, product, meetingID), &m) || len(m.UserIDs) != 0 {
		t.Fatal("canonical meeting not created or holds state", m)
	}
	var lr LocatorRecord
	if !e.get(LocatorKey("acct1", "test", g.RoomName), &lr) || lr.Epoch != 1 || lr.MeetingID != meetingID {
		t.Fatal(lr)
	}
	if e.http.creates.Load() != 1 || e.tr.tokens.Load() != 1 {
		t.Fatal(e.http.creates.Load(), e.tr.tokens.Load())
	}
	// one authority decision per transaction (tx1, tx2, tx3), none outside
	if q := e.auth.Queries(); len(q) != 3 || q[0].Role != c.RoleParticipant || q[0].SpaceID != space {
		t.Fatal(q)
	}
}
