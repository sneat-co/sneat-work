// Copyright (c) 2026 Sneat.co
package room4meetingus

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func promptEnv(t *testing.T) (*env, c.Stage, c.PromptExtension) {
	e := newEnv(t)
	e.put(RoomKey(loc), &RoomRecord{Product: string(product), SpaceID: string(space), MeetingID: meetingID})
	ch := stageChange(0, "host01")
	ch.Prompt = &c.StagePrompt{UserID: "user1", QuestionID: "question1", PromptID: "prompt1"}
	st := e.setStage(ch)
	return e, st, c.PromptExtension{Subject: subject, Rev: st.Rev, UserID: "user1", QuestionID: "question1", PromptID: "prompt1", By: "user1"}
}
func extendInTx(e *env, ch c.PromptExtension) (st c.Stage, err error) {
	err = e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		st, err = e.svc.ExtendPromptInTx(ctx, tx, ch)
		return err
	})
	return
}
func TestPromptExtensionOnceAndDeadlineBoundary(t *testing.T) {
	for _, elapsed := range []time.Duration{0, 15 * time.Second, 30 * time.Second, 30*time.Second + time.Nanosecond} {
		t.Run(elapsed.String(), func(t *testing.T) {
			e, original, ch := promptEnv(t)
			e.clk.Add(elapsed)
			before := e.db.writtenJSON()
			st, err := extendInTx(e, ch)
			if elapsed > c.PromptTTL {
				if !errors.Is(err, c.ErrStageTransition) || before != e.db.writtenJSON() {
					t.Fatal(st, err)
				}
				return
			}
			if err != nil || st.Rev != original.Rev+1 || st.Prompt.ExtendedAt == nil || !st.Prompt.ExtendedAt.Equal(e.clk.Now()) || !st.Prompt.ExpiresAt.Equal(original.Prompt.ExpiresAt.Add(30*time.Second)) || !reflect.DeepEqual(st.OnAir, original.OnAir) || st.Turn != nil {
				t.Fatal(st, err)
			}
			e.clk.Add(time.Hour)
			before = e.db.writtenJSON()
			again, err := extendInTx(e, ch)
			if err != nil || !reflect.DeepEqual(st, again) || before != e.db.writtenJSON() {
				t.Fatal("replay renewed", again, err)
			}
		})
	}
}
func TestPromptExtensionRejectsIdentityRevisionAndMissingRoom(t *testing.T) {
	for _, mode := range []string{"bad-rev", "bad-user", "wrong-by", "wrong-prompt", "wrong-question", "wrong-subject", "unbound", "stale-rev", "no-prompt", "no-stage", "absent-room", "read-error", "write-error"} {
		t.Run(mode, func(t *testing.T) {
			e, _, ch := promptEnv(t)
			switch mode {
			case "bad-rev":
				ch.Rev = -1
			case "bad-user":
				ch.UserID = "bad/user"
			case "wrong-by":
				ch.By = "host01"
			case "wrong-prompt":
				ch.PromptID = "old"
			case "wrong-question":
				ch.QuestionID = "other"
			case "wrong-subject":
				ch.Subject = c.Subject{}
			case "unbound":
				ch.Product = "other"
			case "stale-rev":
				ch.Rev = 0
			case "no-prompt":
				e.put(RoomKey(loc), &RoomRecord{Stage: &c.Stage{}})
			case "no-stage":
				e.put(RoomKey(loc), &RoomRecord{})
			case "absent-room":
				ch.MeetingID = "missing"
			case "read-error":
				e.db.fault = failNth("read", "/rooms/", 1)
			case "write-error":
				e.db.fault = failNth("write", "/rooms/", 1)
			}
			before := e.db.writtenJSON()
			_, err := extendInTx(e, ch)
			if err == nil || before != e.db.writtenJSON() {
				t.Fatal(mode, err)
			}
		})
	}
}
func TestStageInTxReadAndValidation(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.StageInTx(e.ctx, nil, subject); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	for _, mode := range []string{"absent", "empty", "prompt"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			if mode != "absent" {
				e.put(RoomKey(loc), &RoomRecord{})
			}
			if mode == "prompt" {
				ch := stageChange(0)
				ch.Prompt = &c.StagePrompt{UserID: "u1", QuestionID: "q1", PromptID: "p1"}
				e.setStage(ch)
			}
			before := e.db.writtenJSON()
			err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
				st, err := e.svc.StageInTx(ctx, tx, subject)
				if mode == "absent" {
					if !errors.Is(err, c.ErrNoRoom) {
						t.Fatal(err)
					}
				} else if err != nil || (st != nil) != (mode == "prompt") {
					t.Fatal(st, err)
				}
				return nil
			})
			if err != nil || before != e.db.writtenJSON() {
				t.Fatal(err)
			}
		})
	}
}
func TestGenericStageCannotForgeOrResetExtension(t *testing.T) {
	e, original, ext := promptEnv(t)
	forged := e.clk.Now().Add(-time.Hour)
	ch := stageChange(original.Rev, "host01")
	ch.Prompt = &c.StagePrompt{UserID: ext.UserID, QuestionID: ext.QuestionID, PromptID: ext.PromptID, ExpiresAt: forged, ExtendedAt: &forged}
	st := e.setStage(ch)
	if st.Prompt.ExtendedAt != nil || !st.Prompt.ExpiresAt.Equal(original.Prompt.ExpiresAt) {
		t.Fatal(st)
	}
	b, _ := json.Marshal(st.Prompt)
	if strings.Contains(string(b), "extendedAt") {
		t.Fatal(string(b))
	}
	ext.Rev = st.Rev
	st, err := extendInTx(e, ext)
	if err != nil {
		t.Fatal(err)
	}
	extended := *st.Prompt.ExtendedAt
	expiry := st.Prompt.ExpiresAt
	ch.Rev = st.Rev
	ch.Prompt.ExtendedAt = nil
	st = e.setStage(ch)
	if !st.Prompt.ExtendedAt.Equal(extended) || !st.Prompt.ExpiresAt.Equal(expiry) {
		t.Fatal(st)
	}
	ch.Rev = st.Rev
	ch.Prompt.PromptID = "second"
	ch.Prompt.ExtendedAt = &forged
	st = e.setStage(ch)
	if st.Prompt.ExtendedAt != nil || !st.Prompt.ExpiresAt.Equal(e.clk.Now().Add(c.PromptTTL)) {
		t.Fatal(st)
	}
}
