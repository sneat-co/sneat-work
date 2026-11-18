// Copyright (c) 2026 Sneat.co
package room4meetingus

import (
	"context"
	"errors"
	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPreparedStageReadOrderAndRollback(t *testing.T) {
	for _, fail := range []string{"none", "room", "attendee", "callback"} {
		t.Run(fail, func(t *testing.T) {
			e, old, _ := promptEnv(t)
			before := e.db.writtenJSON()
			boom := errors.New("synthetic prepared transaction failure")
			e.db.fault = func(op, key string) error {
				if op == "write" && ((fail == "room" && strings.Contains(key, "/rooms/")) || (fail == "attendee" && strings.HasSuffix(key, "/attendees/user1"))) {
					return boom
				}
				return nil
			}
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				sw, err := e.svc.PrepareStageInTx(ctx, tx, stageChange(old.Rev, "host01"))
				if err != nil {
					return err
				}
				// A real second owning preparation reads after stage preparation. The
				// harness rejects any read after a write, so eager stage writes fail here.
				cw, err := e.svc.PrepareConsentInTx(ctx, tx, consentOf("user1", c.ConsentYes, "synthetic-v1"))
				if err != nil {
					return err
				}
				if err = sw.Apply(ctx); err != nil {
					return err
				}
				if err = cw.Apply(ctx, tx); err != nil {
					return err
				}
				if fail == "callback" {
					return boom
				}
				return nil
			})
			e.db.fault = nil
			if fail != "none" {
				if !errors.Is(err, boom) || before != e.db.writtenJSON() {
					t.Fatal("partial write", err)
				}
				return
			}
			st, readErr := e.svc.Stage(e.ctx, subject)
			if err != nil || readErr != nil || st.Rev != old.Rev+1 || st.Prompt != nil || e.attendee("user1") == nil {
				t.Fatal(st, err, readErr)
			}
		})
	}
}

func TestPreparedStageDoesNotWriteUntilApplied(t *testing.T) {
	e, old, _ := promptEnv(t)
	before := e.db.writtenJSON()
	err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		w, err := e.svc.PrepareStageInTx(ctx, tx, stageChange(old.Rev, "host01"))
		if err == nil && w.Stage.Rev != old.Rev+1 {
			t.Fatal(w.Stage)
		}
		return err
	})
	if err != nil || before != e.db.writtenJSON() {
		t.Fatal("prepare wrote", err)
	}
}

func TestPreparedStageSnapshotCannotBeMutated(t *testing.T) {
	for _, kind := range []string{"prompt", "extended", "turn"} {
		t.Run(kind, func(t *testing.T) {
			e, old, ext := promptEnv(t)
			if kind == "extended" {
				var err error
				old, err = extendInTx(e, ext)
				if err != nil {
					t.Fatal(err)
				}
			}
			ch := stageChange(old.Rev, "host01")
			ch.Prompt = old.Prompt
			if kind == "turn" {
				ch.Prompt = nil
				ch.OnAir = append(ch.OnAir, "user1")
				ch.Turn = &c.StageTurn{UserID: "user1", PromptID: "prompt1", EndsAt: e.clk.Now().Add(time.Minute)}
			}
			var want c.Stage
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				w, err := e.svc.PrepareStageInTx(ctx, tx, ch)
				if err != nil {
					return err
				}
				// Capture expected value independently before mutating every exposed alias.
				want = w.Stage
				want.OnAir = append([]string{}, w.Stage.OnAir...)
				if w.Stage.Prompt != nil {
					v := *w.Stage.Prompt
					v.ExtendedAt = clonePromptTime(v.ExtendedAt)
					want.Prompt = &v
				}
				if w.Stage.Turn != nil {
					v := *w.Stage.Turn
					want.Turn = &v
				}
				ch.OnAir[0] = "forged-input"
				w.Stage.OnAir[0] = "forged-result"
				w.Stage.Rev = 999
				if ch.Prompt != nil {
					ch.Prompt.QuestionID = "forged-input"
					w.Stage.Prompt.UserID = "forged-result"
					if w.Stage.Prompt.ExtendedAt != nil {
						*w.Stage.Prompt.ExtendedAt = time.Time{}
					}
				}
				if ch.Turn != nil {
					ch.Turn.UserID = "forged-input"
					w.Stage.Turn.EndsAt = time.Time{}
				}
				if err = w.Apply(context.WithValue(ctx, preparedContextKey{}, "different-context")); err != nil {
					return err
				}
				// Repeated Apply returns the same result without a second room write.
				return w.Apply(ctx)
			})
			got, readErr := e.svc.Stage(e.ctx, subject)
			if err != nil || readErr != nil || !reflect.DeepEqual(got, &want) {
				t.Fatal(got, want, err, readErr)
			}
		})
	}
}

type preparedContextKey struct{}
