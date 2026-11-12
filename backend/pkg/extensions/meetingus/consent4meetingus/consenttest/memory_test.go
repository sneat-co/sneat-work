package consenttest_test

import (
	"context"
	"errors"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus/consenttest"
)

func TestMemory(t *testing.T) {
	ctx := context.Background()
	m := consenttest.NewMemory()
	k := c.StreamKey{Product: "p", Series: "s", User: "u"}
	e1, e2 := c.Event{Seq: 1}, c.Event{Seq: 2}
	if got, err := m.Load(ctx, k); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	tests := []struct {
		name string
		exp  int
		evs  []c.Event
		want error
	}{
		{"empty batch", 0, nil, c.ErrInvalidAppend},
		{"negative expected", -1, []c.Event{e1}, c.ErrInvalidAppend},
		{"wrong expected", 1, []c.Event{e2}, c.ErrSequenceConflict},
		{"gap", 0, []c.Event{e2}, c.ErrSequenceGap},
		{"ok", 0, []c.Event{e1, e2}, nil},
		{"conflict after ok", 0, []c.Event{e1}, c.ErrSequenceConflict},
		{"ok again", 2, []c.Event{{Seq: 3}}, nil},
	}
	for _, tt := range tests {
		if err := m.Append(ctx, k, tt.exp, tt.evs); !errors.Is(err, tt.want) && err != tt.want {
			t.Errorf("%s: got %v want %v", tt.name, err, tt.want)
		}
	}
	got, _ := m.Load(ctx, k)
	if len(got) != 3 {
		t.Fatal(got)
	}
	got[0].Seq = 99 // Load returns a copy
	if again, _ := m.Load(ctx, k); again[0].Seq != 1 {
		t.Fatal("Load leaked internal slice")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Load(cancelled, k); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Append(cancelled, k, 3, []c.Event{{Seq: 4}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
