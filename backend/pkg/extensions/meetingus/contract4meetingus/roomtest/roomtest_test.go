package roomtest

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// failingTx fails every read.
type failingTx struct{ dal.ReadTransaction }

func (failingTx) GetMulti(context.Context, []record.Record) error { return errors.New("read failed") }

func TestFakes(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()
	k := record.NewKeyWithID("members", "u1")
	err := db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		a := NewAuthority(c.EntryDecision{Allowed: true, DecisionID: "d"})
		if d, err := a.AuthorizeEntry(ctx, tx, c.EntryQuery{UserID: "u1"}); err != nil || d.DecisionID != "d" {
			t.Fatal(d, err)
		}
		a.Set(c.EntryDecision{}, errors.New("down"))
		if _, err := a.AuthorizeEntry(ctx, tx, c.EntryQuery{UserID: "u2"}); err == nil {
			t.Fatal("no error")
		}
		a.Decide(func(q c.EntryQuery) (c.EntryDecision, error) { return c.EntryDecision{ContactID: "c-" + q.UserID}, nil })
		a.ReadThrough(k)
		if d, err := a.AuthorizeEntry(ctx, tx, c.EntryQuery{UserID: "u3"}); err != nil || d.ContactID != "c-u3" {
			t.Fatal(d, err)
		}
		if _, err := a.AuthorizeEntry(ctx, failingTx{tx}, c.EntryQuery{UserID: "u4"}); err == nil {
			t.Fatal("read error not returned")
		}
		if q := a.Queries(); len(q) != 4 || q[3].UserID != "u4" {
			t.Fatal(q)
		}

		s := NewSchedule(c.Schedule{MeetingID: "m1"})
		if got, err := s.Schedule(ctx, tx, c.Subject{}); err != nil || got.MeetingID != "m1" {
			t.Fatal(got, err)
		}
		s.Set(c.Schedule{MeetingID: "m2", OpensAt: time.Unix(1, 0)}, nil)
		s.ReadThrough(k)
		if got, err := s.Schedule(ctx, tx, c.Subject{}); err != nil || got.MeetingID != "m2" || s.Get().MeetingID != "m2" {
			t.Fatal(got, err)
		}
		if _, err := s.Schedule(ctx, failingTx{tx}, c.Subject{}); err == nil {
			t.Fatal("read error not returned")
		}
		if s.Calls() != 3 {
			t.Fatal(s.Calls())
		}

		ap := NewAgendaPlan(c.AgendaPlan{MeetingID: "m1"})
		if got, err := ap.AgendaPlan(ctx, tx, c.Subject{}); err != nil || got.MeetingID != "m1" {
			t.Fatal(got, err)
		}
		ap.Set(c.AgendaPlan{MeetingID: "m2", Roster: []string{"c1"}}, nil)
		ap.ReadThrough(k)
		if got, err := ap.AgendaPlan(ctx, tx, c.Subject{}); err != nil || got.MeetingID != "m2" || ap.Get().Roster[0] != "c1" {
			t.Fatal(got, err)
		}
		if _, err := ap.AgendaPlan(ctx, failingTx{tx}, c.Subject{}); err == nil {
			t.Fatal("read error not returned")
		}
		ap.Set(c.AgendaPlan{}, errors.New("down"))
		ap.ReadThrough()
		if _, err := ap.AgendaPlan(ctx, tx, c.Subject{}); err == nil || ap.Calls() != 4 {
			t.Fatal("error not returned", ap.Calls())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var _ c.EntryAuthority = (*Authority)(nil)
	var _ c.ScheduleSource = (*Schedule)(nil)
	var _ c.AgendaPlanSource = (*AgendaPlan)(nil)
}

const importSuffix = "/meetingus/contract4meetingus/roomtest"

// offenders lists non-test .go files outside roomtest that import roomtest.
func offenders(t *testing.T, root string) []string {
	t.Helper()
	var bad []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || filepath.Base(filepath.Dir(path)) == "roomtest" {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			if strings.HasSuffix(strings.Trim(imp.Path.Value, `"`), importSuffix) {
				bad = append(bad, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return bad
}

func TestNoProductionImportsOfRoomtest(t *testing.T) {
	// backend root: .../backend/pkg/extensions/meetingus/contract4meetingus/roomtest
	root := filepath.Join("..", "..", "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal("backend root not found", err)
	}
	if bad := offenders(t, root); len(bad) > 0 {
		t.Fatalf("non-test packages import roomtest: %v", bad)
	}
}

func TestGuardDetectsViolation(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	imp := "package x\nimport _ \"example.com/m/meetingus/contract4meetingus/roomtest\"\n"
	write("prod/prod.go", imp)
	write("prod/prod_test.go", imp)
	write("roomtest/inside.go", imp)
	write("node_modules/bad/bad.go", imp)
	write(".git/bad.go", imp)
	write("other/ok.go", "package x\nimport _ \"fmt\"\n")
	if bad := offenders(t, dir); len(bad) != 1 || !strings.HasSuffix(bad[0], filepath.Join("prod", "prod.go")) {
		t.Fatal(bad)
	}
}

func TestScheduleMoveAndCancel(t *testing.T) {
	at := time.Unix(1000, 0)
	s := NewSchedule(c.Schedule{OccurrenceRevision: "r1", OpensAt: at, StartsAt: at, EndsAt: at})
	s.Move("r2", time.Hour)
	got := s.Get()
	if got.OccurrenceRevision != "r2" || !got.OpensAt.Equal(at.Add(time.Hour)) || !got.StartsAt.Equal(at.Add(time.Hour)) ||
		!got.EndsAt.Equal(at.Add(time.Hour)) || got.Cancelled {
		t.Fatalf("%+v", got)
	}
	s.Cancel()
	if !s.Get().Cancelled {
		t.Fatal("not cancelled")
	}
}

type failingRW struct{ dal.ReadwriteTransaction }

func (failingRW) GetMulti(context.Context, []record.Record) error { return errors.New("read failed") }

func TestLifecycleFake(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()
	f := NewLifecycle()
	sub := c.Subject{Product: "commitius", SpaceID: "s1", MeetingID: "m1"}
	rev := c.Revocation{Product: "commitius", SpaceID: "s1", MeetingID: "m1", UserID: "u1", Reason: c.ReasonRevokedMisconduct}
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		f.ReadThrough(record.NewKeyWithID("members", "u1"))
		if err := f.ScheduleChangedInTx(ctx, tx, c.ScheduleChange{Subject: sub, Revision: "r2"}); err != nil {
			return err
		}
		if err := f.RevokeInTx(ctx, tx, rev); err != nil {
			return err
		}
		if err := f.RevokeInTx(ctx, failingRW{tx}, rev); err == nil {
			t.Fatal("read error not returned")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.ScheduleChanged(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := f.Revoke(ctx, rev); err != nil {
		t.Fatal(err)
	}
	f.Fail(errors.New("down"))
	if err := f.Revoke(ctx, rev); err == nil {
		t.Fatal("no error")
	}
	if len(f.ScheduleChanges()) != 2 || len(f.Revocations()) != 2 || f.InTxCalls() != 2 || f.Revocations()[0] != rev {
		t.Fatal(f.ScheduleChanges(), f.Revocations(), f.InTxCalls())
	}
	var _ c.RoomLifecycle = (*Lifecycle)(nil)
}
