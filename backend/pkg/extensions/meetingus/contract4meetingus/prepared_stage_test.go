// Copyright (c) 2026 Sneat.co
package contract4meetingus

import (
	"context"
	"errors"
	"testing"
)

func TestStageWriteApply(t *testing.T) {
	var zero StageWrite
	if err := zero.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := NewStageWrite(Stage{}, nil).Apply(context.Background()); err != nil {
		t.Fatal(err)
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
