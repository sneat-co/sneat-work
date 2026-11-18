// Copyright (c) 2026 Sneat.co
package contract4meetingus

import (
	"context"
	"errors"
	"testing"
)

func TestStageWriteApply(t *testing.T) {
	var zero StageWrite
	if zero.Apply != nil {
		t.Fatal("zero plan contains a callback")
	}
	if NewStageWrite(Stage{}, nil).Apply != nil {
		t.Fatal("missing callback was supplied")
	}
	boom := errors.New("write failed")
	calls := 0
	w := NewStageWrite(Stage{Rev: 7}, func(context.Context) error { calls++; return boom })
	if w.Stage.Rev != 7 || !errors.Is(w.Apply(context.Background()), boom) || calls != 1 {
		t.Fatal(w, calls)
	}
	copy := w
	if !errors.Is(copy.Apply(context.Background()), boom) || calls != 1 {
		t.Fatal("repeated write", calls)
	}
}

func TestStageWriteHasApplyDoesNotAttestEffects(t *testing.T) {
	var zero StageWrite
	if zero.HasApply() || zero.Apply != nil {
		t.Fatal("zero compatibility changed")
	}
	absent := NewStageWrite(Stage{Rev: 4}, nil)
	if absent.HasApply() {
		t.Fatal("snapshot is not a callback")
	}
	noop := NewStageWrite(Stage{}, func(context.Context) error { return nil })
	if !noop.HasApply() || noop.Apply(context.Background()) != nil {
		t.Fatal("callback presence does not attest effects")
	}
}
