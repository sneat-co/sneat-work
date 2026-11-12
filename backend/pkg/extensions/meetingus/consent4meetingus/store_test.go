package consent4meetingus_test

import (
	"context"
	"errors"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus/consenttest"
)

var key = c.StreamKey{Product: "commitius", Series: "grp1", User: "u"}

func TestSubmit_FlowAndReplay(t *testing.T) {
	ctx := context.Background()
	s := consenttest.NewMemory()
	steps := []c.Command{
		askCmd("ask1", c.ScopeSeries, callA, "h1", 1),
		ansCmd("ans1", c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, "h1", 2),
	}
	for _, cmd := range steps {
		if _, err := c.Submit(ctx, s, key, cmd); err != nil {
			t.Fatal(err)
		}
	}
	// Replay appends nothing and returns the original.
	out, err := c.Submit(ctx, s, key, steps[1])
	if err != nil || len(out) != 1 || out[0].Seq != 2 {
		t.Fatalf("%v %v", out, err)
	}
	evs, _ := s.Load(ctx, key)
	if len(evs) != 2 {
		t.Fatalf("replay appended: %v", evs)
	}
	if d := c.Effective(evs, callA, disc("h1"), at(3)); !d.Consented {
		t.Fatal(d)
	}
	// Other keys are separate streams.
	if other, _ := s.Load(ctx, c.StreamKey{Product: "commitius", Series: "grp2", User: "u"}); len(other) != 0 {
		t.Fatal(other)
	}
}

func TestSubmit_Errors(t *testing.T) {
	ctx := context.Background()
	s := consenttest.NewMemory()
	if _, err := c.Submit(ctx, s, key, c.Command{User: "x"}); !errors.Is(err, c.ErrUserMismatch) {
		t.Fatalf("got %v", err)
	}
	if _, err := c.Submit(ctx, s, key, ansCmd("a", c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, "h1", 1)); !errors.Is(err, c.ErrNoPendingAsk) {
		t.Fatalf("got %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Submit(cancelled, s, key, askCmd("a", c.ScopeSeries, callA, "h1", 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("load err: %v", err)
	}
	// Append failure surfaces.
	if _, err := c.Submit(ctx, failAppend{s}, key, askCmd("a", c.ScopeSeries, callA, "h1", 1)); !errors.Is(err, c.ErrSequenceConflict) {
		t.Fatalf("append err: %v", err)
	}
}

type failAppend struct{ *consenttest.Memory }

func (failAppend) Append(context.Context, c.StreamKey, int, []c.Event) error {
	return c.ErrSequenceConflict
}

// staleLoad simulates a concurrent writer: Load returns an empty stream
// after the real store already holds events.
type staleLoad struct{ *consenttest.Memory }

func (staleLoad) Load(context.Context, c.StreamKey) ([]c.Event, error) { return nil, nil }

func TestSubmit_ConcurrentWriterConflict(t *testing.T) {
	ctx := context.Background()
	s := consenttest.NewMemory()
	if _, err := c.Submit(ctx, s, key, askCmd("a", c.ScopeSeries, callA, "h1", 1)); err != nil {
		t.Fatal(err)
	}
	_, err := c.Submit(ctx, staleLoad{s}, key, askCmd("b", c.ScopeSeries, callB, "h1", 2))
	if !errors.Is(err, c.ErrSequenceConflict) {
		t.Fatalf("got %v", err)
	}
}
