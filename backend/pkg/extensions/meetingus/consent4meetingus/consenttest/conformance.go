package consenttest

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sync"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// Conformance runs the consent4meetingus store contract (ReadWriter, Store,
// LoadStreams, Submit, the recording interlock) against the stores open
// returns: every call must return a fresh, empty store. ctx is the context
// the store's transactions run with (it may carry a database). A concurrent
// transaction inside an open one is started with ctx, never with the
// callback's context.
//
// It is the oracle every implementation is held to: the in-memory Memory
// and the Firestore store (over dalgo2memory's Firestore profile) both run
// it.
func Conformance(t *testing.T, ctx context.Context, open func(t *testing.T) c.Store) {
	t.Run("AppendRules", func(t *testing.T) { appendRules(t, ctx, open(t)) })
	t.Run("ReadsBeforeWrites", func(t *testing.T) { readsBeforeWrites(t, ctx, open(t)) })
	t.Run("RoundTrip", func(t *testing.T) { roundTrip(t, ctx, open(t)) })
	t.Run("Isolation", func(t *testing.T) { isolation(t, ctx, open(t)) })
	t.Run("Interlock", func(t *testing.T) { interlock(t, ctx, open(t)) })
	t.Run("SubmitOracle", func(t *testing.T) { submitOracle(t, ctx, open) })
	t.Run("BlockingUnderChaos", func(t *testing.T) { blockingUnderChaos(t, ctx, open) })
	t.Run("ConcurrentWithdrawals", func(t *testing.T) { concurrentWithdrawals(t, ctx, open(t)) })
}

var (
	confKey   = c.StreamKey{Space: "space1", Product: "prod1", Series: "series1", User: "u1"}
	confBase  = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	confStart = time.Date(2026, 11, 13, 19, 0, 0, 0, time.UTC)
	confOcc   = c.Occurrence{ID: "occ1", Start: confStart}
	confDisc  = c.Disclosure{Version: 1, Hash: "d1", Kind: c.KindGroup}
)

// TB is the part of testing.TB the suite's checks use.
type TB interface {
	Helper()
	Fatalf(format string, args ...any)
}

// must fails t unless ok.
func must(t TB, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}

// is reports whether err is want (nil: no error).
func is(err, want error) bool {
	if want == nil {
		return err == nil
	}
	return errors.Is(err, want)
}

// steps runs ops in order and returns the first error.
func steps(ops ...func() error) error {
	for _, op := range ops {
		if err := op(); err != nil {
			return err
		}
	}
	return nil
}

func plain(seq int) c.Event {
	return c.Event{Seq: seq, CommandID: fmt.Sprintf("c-%d", seq), Purpose: c.PurposeRecording, Type: c.EventWithdrawn, User: confKey.User,
		Scope: c.Scope{Kind: c.ScopeSeries}, At: confBase, ClaimedAt: confBase, Cause: c.Cause{Kind: c.CauseUser, By: confKey.User}}
}

// committed loads a stream in its own transaction.
func committed(t TB, ctx context.Context, s c.Store, k c.StreamKey) []c.Event {
	t.Helper()
	var evs []c.Event
	err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		var err error
		evs, err = rw.Load(ctx, k)
		return err
	})
	must(t, err == nil, "load %+v: %v", k, err)
	return evs
}

func appendTx(ctx context.Context, s c.Store, k c.StreamKey, exp int, evs ...c.Event) error {
	return s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error { return rw.Append(ctx, k, exp, evs) })
}

func head(ctx context.Context, rw c.ReadWriter, k c.StreamKey) func() error {
	return func() error { _, err := rw.Head(ctx, k); return err }
}

func load(ctx context.Context, rw c.ReadWriter, k c.StreamKey) func() error {
	return func() error { _, err := rw.Load(ctx, k); return err }
}

func appendOp(ctx context.Context, rw c.ReadWriter, k c.StreamKey, exp int, evs ...c.Event) func() error {
	return func() error { return rw.Append(ctx, k, exp, evs) }
}

func appendRules(t *testing.T, ctx context.Context, s c.Store) {
	tests := []struct {
		name string
		exp  int
		evs  []c.Event
		want error
	}{
		{"empty batch", 0, nil, c.ErrInvalidAppend},
		{"negative expected", -1, []c.Event{plain(1)}, c.ErrInvalidAppend},
		{"wrong expected", 1, []c.Event{plain(2)}, c.ErrSequenceConflict},
		{"gap", 0, []c.Event{plain(2)}, c.ErrSequenceGap},
		{"gap inside", 0, []c.Event{plain(1), plain(3)}, c.ErrSequenceGap},
		{"ok", 0, []c.Event{plain(1), plain(2)}, nil},
		{"stale expected", 0, []c.Event{plain(1)}, c.ErrSequenceConflict},
		{"ok again", 2, []c.Event{plain(3)}, nil},
	}
	for _, tt := range tests {
		err := appendTx(ctx, s, confKey, tt.exp, tt.evs...)
		must(t, is(err, tt.want), "%s: got %v want %v", tt.name, err, tt.want)
	}
	evs := committed(t, ctx, s, confKey)
	must(t, len(evs) == 3 && evs[2].Seq == 3, "%+v", evs)
	// a second Append to the same stream in one transaction
	err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		return steps(head(ctx, rw, confKey), appendOp(ctx, rw, confKey, 3, plain(4)), appendOp(ctx, rw, confKey, 4, plain(5)))
	})
	must(t, is(err, c.ErrInvalidAppend), "second append: %v", err)
	must(t, len(committed(t, ctx, s, confKey)) == 3, "a failed transaction committed")
	// Head reports the committed head; an absent stream has head 0
	nobody := confKey
	nobody.User = "nobody"
	var h1, h2 int
	err = s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		var e1, e2 error
		h1, e1 = rw.Head(ctx, confKey)
		h2, e2 = rw.Head(ctx, nobody)
		return errors.Join(e1, e2)
	})
	must(t, err == nil && h1 == 3 && h2 == 0, "heads %d %d: %v", h1, h2, err)
}

func readsBeforeWrites(t *testing.T, ctx context.Context, s c.Store) {
	other := confKey
	other.User = "u2"
	cases := map[string]func(ctx context.Context, rw c.ReadWriter) func() error{
		"head of the written stream": func(ctx context.Context, rw c.ReadWriter) func() error { return head(ctx, rw, confKey) },
		"load of the written stream": func(ctx context.Context, rw c.ReadWriter) func() error { return load(ctx, rw, confKey) },
		"head of another stream":     func(ctx context.Context, rw c.ReadWriter) func() error { return head(ctx, rw, other) },
		"load of another stream":     func(ctx context.Context, rw c.ReadWriter) func() error { return load(ctx, rw, other) },
		"append to an unread stream": func(ctx context.Context, rw c.ReadWriter) func() error {
			return appendOp(ctx, rw, other, 0, plain(1))
		},
	}
	for name, after := range cases {
		err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
			return steps(appendOp(ctx, rw, confKey, 0, plain(1)), after(ctx, rw))
		})
		must(t, is(err, c.ErrReadAfterWrite), "%s: got %v", name, err)
	}
	must(t, len(committed(t, ctx, s, confKey)) == 0 && len(committed(t, ctx, s, other)) == 0, "a refused transaction committed")
	// reads of several streams, then appends to the streams read: fine
	ev := plain(1)
	ev.User, ev.Cause.By = "u2", "u2"
	err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		return steps(func() error { _, err := c.LoadStreams(ctx, rw, confKey, []c.UserID{"u1", "u2"}); return err },
			appendOp(ctx, rw, confKey, 0, plain(1)), appendOp(ctx, rw, other, 0, ev))
	})
	must(t, err == nil, "reads then writes: %v", err)
	must(t, len(committed(t, ctx, s, other)) == 1, "not committed")
}

func roundTrip(t *testing.T, ctx context.Context, s c.Store) {
	zone := time.FixedZone("UTC+3", 3*60*60)
	e1 := c.Event{Seq: 1, CommandID: "a:0123456789abcdef", Purpose: c.PurposeRecording, Type: c.EventAsked, User: confKey.User,
		Scope: c.Scope{Kind: c.ScopeCall, Occurrence: "occ1"}, Disclosure: c.Disclosure{Version: 7, Hash: "abc", Kind: c.KindOneToOne},
		OccurrenceStart: confStart.In(zone).Add(123456789 * time.Nanosecond), At: confBase.In(zone).Add(987654321),
		ClaimedAt: confBase.Add(-time.Second + 1), Cause: c.Cause{Kind: c.CauseUser, By: "asker"}}
	e2 := c.Event{Seq: 2, CommandID: "w", Purpose: c.PurposeRecording, Type: c.EventWithdrawn, User: confKey.User,
		Scope: c.Scope{Kind: c.ScopeSeries}, At: confBase.Add(time.Minute), ClaimedAt: confBase.Add(time.Minute),
		Cause: c.Cause{Kind: c.CauseSystem, Code: c.CodeMembershipEnded}}
	e3 := c.Event{Seq: 3, CommandID: "y", Purpose: c.PurposeRecording, Type: c.EventAnswered, User: confKey.User, Answer: c.AnswerYes,
		Scope: c.Scope{Kind: c.ScopeSeries}, Disclosure: confDisc, At: confBase.Add(2 * time.Minute), ClaimedAt: confBase.Add(2 * time.Minute),
		Cause: c.Cause{Kind: c.CauseUser, By: confKey.User}}
	err := appendTx(ctx, s, confKey, 0, e1, e2, e3)
	must(t, err == nil, "append: %v", err)
	want := []c.Event{normalized(e1), normalized(e2), normalized(e3)}
	must(t, want[0].At.Location() == time.UTC && want[0].At.Nanosecond()%1000 == 0, "normalized")
	got := committed(t, ctx, s, confKey)
	must(t, reflect.DeepEqual(got, want), "round trip\n got %+v\nwant %+v", got, want)
	// streams are separate per space, product, series and user
	for _, k := range []c.StreamKey{
		{Space: "space2", Product: confKey.Product, Series: confKey.Series, User: confKey.User},
		{Space: confKey.Space, Product: "prod2", Series: confKey.Series, User: confKey.User},
		{Space: confKey.Space, Product: confKey.Product, Series: "series2", User: confKey.User},
		{Space: confKey.Space, Product: confKey.Product, Series: confKey.Series, User: "u9"},
	} {
		must(t, len(committed(t, ctx, s, k)) == 0, "%+v shares a stream", k)
	}
}

func isolation(t *testing.T, ctx context.Context, s c.Store) {
	abort := errors.New("abort")
	err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
		return steps(appendOp(ctx, rw, confKey, 0, plain(1)), func() error { return abort })
	})
	must(t, is(err, abort), "aborted: %v", err)
	must(t, len(committed(t, ctx, s, confKey)) == 0, "an aborted transaction committed")
	must(t, appendTx(ctx, s, confKey, 0, plain(1)) == nil, "append")
	n := 1
	concurrent := func() error {
		err := appendTx(ctx, s, confKey, n, plain(n+1))
		must(t, err == nil, "concurrent append: %v", err)
		n++
		return nil
	}
	reads := map[string]func(ctx context.Context, rw c.ReadWriter) func() error{
		"head": func(ctx context.Context, rw c.ReadWriter) func() error { return head(ctx, rw, confKey) },
		"load": func(ctx context.Context, rw c.ReadWriter) func() error { return load(ctx, rw, confKey) },
	}
	for name, read := range reads {
		// a read-only transaction whose stream moved before commit
		err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error { return steps(read(ctx, rw), concurrent) })
		must(t, is(err, c.ErrSequenceConflict), "%s, read only: got %v", name, err)
		// a writing transaction whose stream moved between its read and its append
		h := n
		err = s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
			return steps(read(ctx, rw), concurrent, appendOp(ctx, rw, confKey, h, plain(h+1)))
		})
		must(t, is(err, c.ErrSequenceConflict), "%s, appending: got %v", name, err)
	}
	evs := committed(t, ctx, s, confKey)
	must(t, len(evs) == n, "lost or duplicated events: %d want %d", len(evs), n)
}

func submitAll(t TB, ctx context.Context, s c.Store, k c.StreamKey, cmds ...c.Command) {
	t.Helper()
	for _, cmd := range cmds {
		_, err := c.Submit(ctx, s, k, cmd)
		must(t, err == nil, "%s: %v", cmd.ID, err)
	}
}

func askYes(u c.UserID, id string) []c.Command {
	return []c.Command{
		{ID: id + "-ask", Type: c.CmdAsk, User: u, Scope: c.Scope{Kind: c.ScopeSeries, Occurrence: confOcc.ID}, Disclosure: confDisc,
			OccurrenceStart: confStart, At: confBase, Cause: c.Cause{Kind: c.CauseSystem}},
		{ID: id + "-yes", Type: c.CmdAnswer, User: u, Scope: c.Scope{Kind: c.ScopeSeries}, Answer: c.AnswerYes, Disclosure: confDisc,
			At: confBase.Add(time.Minute), Cause: c.Cause{Kind: c.CauseUser, By: u}},
	}
}

func withdraw(u c.UserID, id string, at time.Time) c.Command {
	return c.Command{ID: id, Type: c.CmdWithdraw, User: u, Scope: c.Scope{Kind: c.ScopeSeries}, At: at, Cause: c.Cause{Kind: c.CauseUser, By: u}}
}

func refuseCall(u c.UserID, id string, at time.Time) c.Command {
	return c.Command{ID: id, Type: c.CmdAnswer, User: u, Answer: c.AnswerNo, Scope: c.Scope{Kind: c.ScopeCall, Occurrence: confOcc.ID},
		OccurrenceStart: confStart, Disclosure: confDisc, At: at, Cause: c.Cause{Kind: c.CauseUser, By: u}}
}

func interlock(t *testing.T, ctx context.Context, s c.Store) {
	users := []c.UserID{"u1", "u2"}
	for _, u := range users {
		k := confKey
		k.User = u
		submitAll(t, ctx, s, k, askYes(u, string(u))...)
	}
	at := confBase.Add(10 * time.Minute)
	gate := func(during func()) (bool, error) {
		var ok bool
		err := s.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
			streams, err := c.LoadStreams(ctx, rw, confKey, users)
			ok, _ = c.MayRecord(users, streams, confOcc, confDisc, at)
			during()
			return err // the gate would now write the recording command
		})
		return ok, err
	}
	ok, err := gate(func() {})
	must(t, ok && err == nil, "both consented: %v %v", ok, err)
	k2 := confKey
	k2.User = "u2"
	ok, err = gate(func() { submitAll(t, ctx, s, k2, withdraw("u2", "u2-w", at)) })
	must(t, ok && is(err, c.ErrSequenceConflict), "the gate must conflict with a concurrent withdrawal: ok=%v err=%v", ok, err)
	ok, err = gate(func() {})
	must(t, !ok && err == nil, "the retried gate must see the withdrawal: %v %v", ok, err)
}

// genCommands is a random command sequence for user u: asks, answers,
// withdrawals, refusals, disclosure changes, retries with new instants
// (replays). Instants carry nanoseconds (normalised on the way in).
func genCommands(r *rand.Rand, u c.UserID, n int) []c.Command {
	disc := confDisc
	out := make([]c.Command, 0, n)
	for i := 0; i < n; i++ {
		at := confBase.Add(time.Duration(r.Intn(600)) * time.Second).Add(time.Duration(r.Intn(1000)) * time.Nanosecond)
		cmd := c.Command{ID: fmt.Sprintf("%s-%d", u, i), User: u, At: at, Disclosure: disc, Cause: c.Cause{Kind: c.CauseUser, By: u}}
		call := r.Intn(2) == 0
		switch k := r.Intn(8); {
		case k < 2:
			cmd.Type, cmd.Cause, cmd.OccurrenceStart = c.CmdAsk, c.Cause{Kind: c.CauseSystem}, confStart
			cmd.Scope = c.Scope{Kind: c.ScopeSeries, Occurrence: confOcc.ID}
			if call {
				cmd.Scope.Kind = c.ScopeCall
			}
		case k < 4:
			cmd.Type, cmd.Answer, cmd.Scope = c.CmdAnswer, c.AnswerYes, c.Scope{Kind: c.ScopeSeries}
			if call {
				cmd.Scope, cmd.OccurrenceStart = c.Scope{Kind: c.ScopeCall, Occurrence: confOcc.ID}, confStart
			}
		case k < 5:
			cmd.Type, cmd.Answer, cmd.Scope = c.CmdAnswer, c.AnswerNo, c.Scope{Kind: c.ScopeNone}
			if call {
				cmd = refuseCall(u, cmd.ID, at)
			}
		case k < 6:
			cmd = withdraw(u, cmd.ID, at)
			if call {
				cmd.Scope = c.Scope{Kind: c.ScopeCall, Occurrence: confOcc.ID}
			}
		case k < 7:
			disc = c.Disclosure{Version: disc.Version + 1, Hash: fmt.Sprintf("d%d", disc.Version+1), Kind: c.KindGroup}
			cmd.Type, cmd.Cause, cmd.Disclosure = c.CmdSupersede, c.Cause{Kind: c.CauseDisclosureChange}, disc
		case len(out) > 0: // a retry of an earlier command with a new instant
			cmd = out[r.Intn(len(out))]
			cmd.At = at
		}
		out = append(out, cmd) // an empty command (no type) is refused by both
	}
	return out
}

// submitOracle: Submit through the store gives the same stream, event for
// event, as Apply on a plain slice, and so the same decisions.
func submitOracle(t *testing.T, ctx context.Context, open func(t *testing.T) c.Store) {
	r := rand.New(rand.NewSource(7))
	checked, appended := 0, 0
	for iter := 0; iter < 60; iter++ {
		s := open(t)
		var ref []c.Event
		for _, cmd := range genCommands(r, confKey.User, 4+r.Intn(10)) {
			out, aerr := c.Apply(ref, cmd)
			fresh := aerr == nil && !c.Replayed(ref, out)
			ref = append(ref, map[bool][]c.Event{true: out}[fresh]...)
			got, err := c.Submit(ctx, s, confKey, cmd)
			must(t, (err == nil) == (aerr == nil) && reflect.DeepEqual(got, map[bool][]c.Event{true: out}[err == nil]),
				"submit %+v: store %v %v, oracle %v %v", cmd, got, err, out, aerr)
		}
		evs := committed(t, ctx, s, confKey)
		appended += len(evs)
		must(t, len(evs) == len(ref) && (len(ref) == 0 || reflect.DeepEqual(evs, ref)), "stream\n got %+v\nwant %+v", evs, ref)
		for _, cur := range []c.Disclosure{confDisc, {Version: 2, Hash: "d2", Kind: c.KindGroup}} {
			for _, at := range []time.Time{confBase.Add(5 * time.Minute), confBase.Add(time.Hour)} {
				a, b := c.EffectiveFor(evs, confKey.User, confOcc, cur, at), c.EffectiveFor(ref, confKey.User, confOcc, cur, at)
				must(t, a == b, "decisions differ: %+v %+v", a, b)
				checked++
			}
		}
	}
	must(t, checked > 0 && appended > 0, "vacuous")
}

// chaos fails RunTx at random: a conflict, a hard error, or fn run and the
// transaction aborted before its commit.
type chaos struct {
	c.Store
	r *rand.Rand
}

func (k *chaos) RunTx(ctx context.Context, fn func(context.Context, c.ReadWriter) error) error {
	switch k.r.Intn(4) {
	case 0:
		return c.ErrSequenceConflict
	case 1:
		return errors.New("transient")
	case 2:
		_ = k.Store.RunTx(ctx, func(ctx context.Context, rw c.ReadWriter) error {
			_ = fn(ctx, rw)
			return errors.New("abort before commit")
		})
		return c.ErrSequenceConflict
	}
	return k.Store.RunTx(ctx, fn)
}

// blockingUnderChaos: a blocking command ends persisted, or returns
// ErrBlockingNotPersisted with nothing persisted.
func blockingUnderChaos(t *testing.T, ctx context.Context, open func(t *testing.T) c.Store) {
	r := rand.New(rand.NewSource(11))
	persisted, typed := 0, 0
	for iter := 0; iter < 80; iter++ {
		s := open(t)
		submitAll(t, ctx, s, confKey, askYes(confKey.User, "s")...)
		cmd := []c.Command{withdraw(confKey.User, "blk", confBase.Add(2*time.Minute)), refuseCall(confKey.User, "blk", confBase.Add(2*time.Minute))}[r.Intn(2)]
		_, err := c.Submit(ctx, &chaos{Store: s, r: r}, confKey, cmd)
		evs := committed(t, ctx, s, confKey)
		ok := err == nil && len(evs) == 3 && evs[2].CommandID == "blk"
		notPersisted := errors.Is(err, c.ErrBlockingNotPersisted) && len(evs) == 2
		must(t, ok || notPersisted, "neither persisted nor typed: %v %+v", err, evs)
		persisted += len(evs) - 2
		typed += 3 - len(evs)
	}
	must(t, persisted > 0 && typed > 0, "vacuous: persisted=%d typed=%d", persisted, typed)
}

// concurrentWithdrawals: refusals and withdrawals racing on one stream
// (every caller retries ErrBlockingNotPersisted with the same id). Each one
// reported persisted is in the stream exactly once, the stream has no gap,
// and the consent does not survive.
func concurrentWithdrawals(t *testing.T, ctx context.Context, s c.Store) {
	submitAll(t, ctx, s, confKey, askYes(confKey.User, "s")...)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := map[string]bool{}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			at := confBase.Add(time.Duration(2+i) * time.Minute)
			cmd := []c.Command{withdraw(confKey.User, fmt.Sprintf("w%d", i), at), refuseCall(confKey.User, fmt.Sprintf("n%d", i), at)}[i%2]
			var err error = c.ErrBlockingNotPersisted
			for attempt := 0; attempt < 20 && err != nil; attempt++ {
				_, err = c.Submit(ctx, s, confKey, cmd)
			}
			mu.Lock()
			done[cmd.ID] = err == nil
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	evs := committed(t, ctx, s, confKey)
	seen := map[string]int{}
	gap := false
	for i, e := range evs {
		gap = gap || e.Seq != i+1
		seen[e.CommandID]++
	}
	must(t, !gap, "gap: %+v", evs)
	n := 0
	for id, ok := range done {
		must(t, !ok || seen[id] == 1, "%s reported persisted, stored %d times", id, seen[id])
		n += seen[id]
	}
	must(t, n > 0, "vacuous")
	d := c.EffectiveFor(evs, confKey.User, confOcc, confDisc, confBase.Add(time.Hour))
	must(t, !d.Consented, "consent survived a withdrawal: %+v", d)
}
