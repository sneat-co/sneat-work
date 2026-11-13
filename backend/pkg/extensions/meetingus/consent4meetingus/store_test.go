package consent4meetingus_test

import (
	"context"
	"errors"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus/consenttest"
)

var key = c.StreamKey{Space: "sp1", Product: "commitius", Series: "grp1", User: "u"}

// flaky wraps a store: the first `fail` RunTx calls return err (or, if hard
// is set, a non-conflict error) without running fn.
type flaky struct {
	*consenttest.Memory
	fail  int
	err   error
	calls int
}

func (f *flaky) RunTx(ctx context.Context, fn func(context.Context, c.ReadWriter) error) error {
	f.calls++
	if f.calls <= f.fail {
		return f.err
	}
	return f.Memory.RunTx(ctx, fn)
}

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
	out, err := c.Submit(ctx, s, key, steps[1])
	if err != nil || len(out) != 1 || out[0].Seq != 2 {
		t.Fatalf("%v %v", out, err)
	}
	evs := s.Events(key)
	if len(evs) != 2 || s.Head(key) != 2 {
		t.Fatalf("replay appended: %v", evs)
	}
	if d := c.Effective(evs, occA, disc("h1"), at(3)); !d.Consented {
		t.Fatal(d)
	}
	other := key
	other.Space = "sp2"
	if s.Head(other) != 0 {
		t.Fatal("spaces must be separate streams")
	}
}

func TestSubmit_NonBlockingErrors(t *testing.T) {
	ctx := context.Background()
	s := consenttest.NewMemory()
	if _, err := c.Submit(ctx, s, key, c.Command{User: "x", Type: c.CmdAsk}); !errors.Is(err, c.ErrUserMismatch) || errors.Is(err, c.ErrBlockingNotPersisted) {
		t.Fatalf("got %v", err)
	}
	if _, err := c.Submit(ctx, s, key, ansCmd("a", c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, "h1", 1)); !errors.Is(err, c.ErrNoPendingAsk) {
		t.Fatalf("got %v", err)
	}
	// A non-blocking command does not retry on conflict.
	f := &flaky{Memory: s, fail: 3, err: c.ErrSequenceConflict}
	if _, err := c.Submit(ctx, f, key, askCmd("a", c.ScopeSeries, callA, "h1", 1)); !errors.Is(err, c.ErrSequenceConflict) || errors.Is(err, c.ErrBlockingNotPersisted) || f.calls != 1 {
		t.Fatalf("got %v after %d calls", err, f.calls)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Submit(cancelled, s, key, askCmd("a", c.ScopeSeries, callA, "h1", 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestSubmit_BlockingRetriesAndNeverSilentlyFails(t *testing.T) {
	ctx := context.Background()
	wd := wdCmd("w1", c.Scope{Kind: c.ScopeSeries}, 5)
	// Up to 4 conflicts are absorbed.
	s := consenttest.NewMemory()
	f := &flaky{Memory: s, fail: c.MaxBlockingAttempts - 1, err: c.ErrSequenceConflict}
	if _, err := c.Submit(ctx, f, key, wd); err != nil || s.Head(key) != 1 || f.calls != c.MaxBlockingAttempts {
		t.Fatalf("err %v head %d calls %d", err, s.Head(key), f.calls)
	}
	// Persistent conflict: typed, bounded, nothing persisted.
	s = consenttest.NewMemory()
	f = &flaky{Memory: s, fail: 100, err: c.ErrSequenceConflict}
	_, err := c.Submit(ctx, f, key, wd)
	if !errors.Is(err, c.ErrBlockingNotPersisted) || !errors.Is(err, c.ErrSequenceConflict) || f.calls != c.MaxBlockingAttempts || s.Head(key) != 0 {
		t.Fatalf("got %v after %d calls", err, f.calls)
	}
	// Hard errors are not retried but are typed too, for a "no" as well.
	boom := errors.New("storage down")
	f = &flaky{Memory: s, fail: 100, err: boom}
	no := ansCmd("n1", c.Scope{Kind: c.ScopeNone}, c.AnswerNo, "h1", 5)
	if _, err = c.Submit(ctx, f, key, no); !errors.Is(err, c.ErrBlockingNotPersisted) || !errors.Is(err, boom) || f.calls != 1 {
		t.Fatalf("got %v after %d calls", err, f.calls)
	}
	// Even an invalid blocking command ends as "not persisted".
	if _, err = c.Submit(ctx, s, key, wdCmd("bad id", c.Scope{}, 5)); !errors.Is(err, c.ErrBlockingNotPersisted) || !errors.Is(err, c.ErrInvalidCommand) {
		t.Fatalf("got %v", err)
	}
	if _, err = c.Submit(ctx, s, key, c.Command{User: "x", Type: c.CmdWithdraw}); !errors.Is(err, c.ErrBlockingNotPersisted) || !errors.Is(err, c.ErrUserMismatch) {
		t.Fatalf("got %v", err)
	}
}

// A concurrent writer between load and append is retried for a withdrawal.
func TestSubmit_BlockingSurvivesConcurrentWriter(t *testing.T) {
	ctx := context.Background()
	s := consenttest.NewMemory()
	n := 0
	racing := racer{Memory: s, before: func() {
		n++
		if n == 1 { // another instance appends a system ask between our load and commit
			_, _ = c.Submit(ctx, s, key, askCmd("ask-race", c.ScopeSeries, callA, "h1", 1))
		}
	}}
	if _, err := c.Submit(ctx, racing, key, wdCmd("w1", c.Scope{Kind: c.ScopeSeries}, 2)); err != nil {
		t.Fatal(err)
	}
	evs := s.Events(key)
	if len(evs) != 2 || evs[1].Type != c.EventWithdrawn {
		t.Fatalf("%+v", evs)
	}
}

type racer struct {
	*consenttest.Memory
	before func()
}

func (r racer) RunTx(ctx context.Context, fn func(context.Context, c.ReadWriter) error) error {
	return r.Memory.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		err := fn(ctx, rw)
		r.before()
		return err
	})
}

// The recording interlock: a gate transaction that read a member's stream
// conflicts with a withdrawal committed before the gate commits.
func TestInterlock_WithdrawalConflictsWithGateTransaction(t *testing.T) {
	ctx := context.Background()
	s := consenttest.NewMemory()
	for _, cmd := range []c.Command{askCmd("a", c.ScopeSeries, callA, "h1", 1), ansCmd("y", c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, "h1", 2)} {
		if _, err := c.Submit(ctx, s, key, cmd); err != nil {
			t.Fatal(err)
		}
	}
	gateErr := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		streams, err := c.LoadStreams(ctx, rw, key, []c.UserID{"u"})
		if err != nil {
			return err
		}
		if ok, _ := c.MayRecord([]c.UserID{"u"}, streams, occA, disc("h1"), at(10)); !ok {
			t.Fatal("gate must see consent")
		}
		// concurrent withdrawal commits while the gate transaction is open
		if _, err := c.Submit(ctx, s, key, wdCmd("w", c.Scope{Kind: c.ScopeSeries}, 3)); err != nil {
			t.Fatal(err)
		}
		return nil // the gate would now write the recording command
	})
	if !errors.Is(gateErr, c.ErrSequenceConflict) {
		t.Fatalf("gate transaction must conflict, got %v", gateErr)
	}
	// Retried gate sees the withdrawal.
	_ = s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		streams, _ := c.LoadStreams(ctx, rw, key, []c.UserID{"u"})
		if ok, _ := c.MayRecord([]c.UserID{"u"}, streams, occA, disc("h1"), at(10)); ok {
			t.Fatal("withdrawn user recordable")
		}
		return nil
	})
}

type failRW struct {
	c.ReadWriter
	failHead, failLoad bool
}

func (f failRW) Head(ctx context.Context, k c.StreamKey) (int, error) {
	if f.failHead {
		return 0, errors.New("head")
	}
	return f.ReadWriter.Head(ctx, k)
}

func (f failRW) Load(ctx context.Context, k c.StreamKey) ([]c.Event, error) {
	if f.failLoad {
		return nil, errors.New("load")
	}
	return f.ReadWriter.Load(ctx, k)
}

func TestLoadStreams_Errors(t *testing.T) {
	ctx := context.Background()
	s := consenttest.NewMemory()
	for _, tc := range []failRW{{failHead: true}, {failLoad: true}} {
		err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
			tc.ReadWriter = rw
			_, err := c.LoadStreams(ctx, tc, key, []c.UserID{"u"})
			return err
		})
		if err == nil {
			t.Fatalf("%+v: expected error", tc)
		}
	}
}

type loadFails struct{ *consenttest.Memory }

func (l loadFails) RunTx(ctx context.Context, fn func(context.Context, c.ReadWriter) error) error {
	return l.Memory.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		return fn(ctx, failRW{ReadWriter: rw, failLoad: true})
	})
}

func TestSubmit_LoadFailure(t *testing.T) {
	s := loadFails{consenttest.NewMemory()}
	if _, err := c.Submit(context.Background(), s, key, wdCmd("w", c.Scope{Kind: c.ScopeSeries}, 1)); !errors.Is(err, c.ErrBlockingNotPersisted) {
		t.Fatalf("got %v", err)
	}
	if _, err := c.Submit(context.Background(), s, key, askCmd("a", c.ScopeSeries, callA, "h1", 1)); err == nil || errors.Is(err, c.ErrBlockingNotPersisted) {
		t.Fatalf("got %v", err)
	}
}
