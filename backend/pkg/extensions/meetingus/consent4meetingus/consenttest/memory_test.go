package consenttest_test

import (
	"context"
	"errors"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus/consenttest"
)

var k = c.StreamKey{Space: "s", Product: "p", Series: "g", User: "u"}

func TestMemory_Append(t *testing.T) {
	ctx := context.Background()
	m := consenttest.NewMemory()
	e1, e2 := c.Event{Seq: 1}, c.Event{Seq: 2}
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
		err := m.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error { return rw.Append(ctx, k, tt.exp, tt.evs) })
		if tt.want == nil && err != nil || tt.want != nil && !errors.Is(err, tt.want) {
			t.Errorf("%s: got %v want %v", tt.name, err, tt.want)
		}
	}
	if m.Head(k) != 3 || len(m.Events(k)) != 3 {
		t.Fatal(m.Events(k))
	}
	got := m.Events(k)
	got[0].Seq = 99 // a copy
	if m.Events(k)[0].Seq != 1 {
		t.Fatal("Events leaked internal slice")
	}
}

func TestMemory_TransactionSemantics(t *testing.T) {
	ctx := context.Background()
	m := consenttest.NewMemory()
	// Buffered until commit; a failing fn discards writes; no read after a write.
	err := m.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		if err := rw.Append(ctx, k, 0, []c.Event{{Seq: 1}}); err != nil {
			return err
		}
		if _, err := rw.Head(ctx, k); !errors.Is(err, c.ErrReadAfterWrite) || m.Head(k) != 0 {
			t.Fatal("read after write / buffering broken", err)
		}
		return errors.New("abort")
	})
	if err == nil || m.Head(k) != 0 {
		t.Fatal("aborted tx must not commit")
	}
	if err := m.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error { return rw.Append(ctx, k, 0, []c.Event{{Seq: 1}}) }); err != nil {
		t.Fatal(err)
	}
	// A head that moved between two reads aborts early.
	err = m.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		if _, err := rw.Head(ctx, k); err != nil {
			return err
		}
		_ = m.RunTx(ctx, func(ctx context.Context, rw2 c.ReadWriter) error { return rw2.Append(ctx, k, 1, []c.Event{{Seq: 2}}) })
		_, err := rw.Load(ctx, k)
		return err
	})
	if !errors.Is(err, c.ErrSequenceConflict) {
		t.Fatalf("got %v", err)
	}
	// Head after the stream moved aborts early as well.
	err = m.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		_, _ = rw.Load(ctx, k)
		_ = m.RunTx(ctx, func(ctx context.Context, rw2 c.ReadWriter) error { return rw2.Append(ctx, k, 2, []c.Event{{Seq: 3}}) })
		_, err := rw.Head(ctx, k)
		return err
	})
	if !errors.Is(err, c.ErrSequenceConflict) {
		t.Fatalf("got %v", err)
	}
	// A read-only transaction conflicts at commit when a read stream changed.
	err = m.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		_, _ = rw.Load(ctx, k)
		return m.RunTx(ctx, func(ctx context.Context, rw2 c.ReadWriter) error { return rw2.Append(ctx, k, 3, []c.Event{{Seq: 4}}) })
	})
	if !errors.Is(err, c.ErrSequenceConflict) {
		t.Fatalf("got %v", err)
	}
	// An append to a stream another tx changed after first touch conflicts early.
	err = m.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		_, _ = rw.Head(ctx, k)
		_ = m.RunTx(ctx, func(ctx context.Context, rw2 c.ReadWriter) error { return rw2.Append(ctx, k, 4, []c.Event{{Seq: 5}}) })
		return rw.Append(ctx, k, 3, []c.Event{{Seq: 4}})
	})
	if !errors.Is(err, c.ErrSequenceConflict) {
		t.Fatalf("got %v", err)
	}
}

func TestMemory_Conformance(t *testing.T) {
	consenttest.Conformance(t, context.Background(), func(*testing.T) c.Store { return consenttest.NewMemory() })
}

func TestMemory_Cancelled(t *testing.T) {
	m := consenttest.NewMemory()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.RunTx(cancelled, func(context.Context, c.ReadWriter) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	err := m.RunTx(context.Background(), func(_ context.Context, rw c.ReadWriter) error {
		if _, err := rw.Head(cancelled, k); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err := rw.Load(cancelled, k); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := rw.Append(cancelled, k, 0, []c.Event{{Seq: 1}}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type fakeTB struct{ failed []string }

func (f *fakeTB) Helper() {}
func (f *fakeTB) Fatalf(format string, args ...any) {
	f.failed = append(f.failed, format)
}

// The suite's own checks fail when they must.
func TestConformanceChecksFail(t *testing.T) {
	f := &fakeTB{}
	consenttest.Must(f, true, "no")
	consenttest.Must(f, false, "yes")
	if len(f.failed) != 1 || f.failed[0] != "yes" {
		t.Fatal(f.failed)
	}
}
