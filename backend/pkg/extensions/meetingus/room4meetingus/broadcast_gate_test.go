package room4meetingus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

type broadcastGateReads struct {
	dal.ReadTransaction
	calls  int
	failAt int
	fault  error
}

func (r *broadcastGateReads) GetMulti(ctx context.Context, recs []record.Record) error {
	r.calls++
	if r.calls == r.failAt {
		return r.fault
	}
	return r.ReadTransaction.GetMulti(ctx, recs)
}

func TestBroadcastGateInTx(t *testing.T) {
	for _, mode := range []string{"healthy", "opening-boundary", "closing-boundary", "before-open", "expired", "closed", "not-ready", "missing-room", "missing-gate", "missing-locator", "room-product", "room-space", "room-meeting", "room-key", "epoch-zero", "epoch-high", "gate-epoch", "gate-product", "gate-space", "gate-meeting", "gate-key", "provider-account", "provider-mode", "provider-name", "zero-open", "start-before-open", "end-at-start", "close-before-end", "revoked", "ejected", "missing-participant", "bad-contact", "bad-alias", "duplicate-self", "duplicate-alias", "locator-linkage", "historical-kind", "viewer"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, withRoomKind(RoomShow))
			e.mustAdmit("u1", 1)
			g := e.gate(1)
			var room RoomRecord
			e.get(RoomKey(loc), &room)
			lk := LocatorKey(g.Account, g.Mode, g.RoomName)
			var locator LocatorRecord
			e.get(lk, &locator)
			want := error(nil)
			var deleted *record.Key
			switch mode {
			case "opening-boundary":
				e.clk.Set(g.OpensAt)
			case "closing-boundary":
				e.clk.Set(g.ClosesAt)
				want = ErrRoomClosing
			case "before-open":
				e.clk.Set(g.OpensAt.Add(-time.Nanosecond))
				want = ErrRoomClosing
			case "expired":
				e.clk.Set(g.ClosesAt.Add(time.Nanosecond))
				want = ErrRoomClosing
			case "closed":
				g.State = GateClosed
				want = ErrRoomClosing
			case "not-ready":
				g.Provider.State = ProviderUnknown
				want = ErrRoomClosing
			case "missing-room":
				deleted = RoomKey(loc)
				want = c.ErrNoRoom
			case "missing-gate":
				deleted = EpochKey(loc, 1)
				want = c.ErrNoRoom
			case "missing-locator":
				deleted = lk
				want = c.ErrNoRoom
			case "room-product":
				room.Product = "other"
				want = ErrInvalidRequest
			case "room-space":
				room.SpaceID = "other"
				want = ErrInvalidRequest
			case "room-meeting":
				room.MeetingID = "other"
				want = ErrInvalidRequest
			case "room-key":
				room.MeetingKey = "other"
				want = ErrInvalidRequest
			case "epoch-zero":
				room.CurrentEpoch = 0
				want = ErrInvalidRequest
			case "epoch-high":
				room.CurrentEpoch = MaxEpochs + 1
				want = ErrInvalidRequest
			case "gate-epoch":
				g.Epoch = 2
				want = ErrInvalidRequest
			case "gate-product":
				g.Product = "other"
				want = ErrInvalidRequest
			case "gate-space":
				g.SpaceID = "other"
				want = ErrInvalidRequest
			case "gate-meeting":
				g.MeetingID = "other"
				want = ErrInvalidRequest
			case "gate-key":
				g.MeetingKey = "other"
				want = ErrInvalidRequest
			case "provider-account":
				g.Account = "other"
				want = errProvider
			case "provider-mode":
				g.Mode = "other"
				want = errProvider
			case "provider-name":
				g.RoomName = "malformed"
				want = errProvider
			case "zero-open":
				g.OpensAt = time.Time{}
				want = ErrInvalidRequest
			case "start-before-open":
				g.StartsAt = g.OpensAt.Add(-time.Second)
				want = ErrInvalidRequest
			case "end-at-start":
				g.EndsAt = g.StartsAt
				want = ErrInvalidRequest
			case "close-before-end":
				g.ClosesAt = g.EndsAt.Add(-time.Second)
				want = ErrInvalidRequest
			case "revoked":
				e.put(RevocationKey(loc, "u1"), &RevocationRecord{})
				want = c.ErrBroadcastGateDenied
			case "ejected":
				g.Ejections = []EjectionEntry{{UserID: "u1"}}
				want = c.ErrBroadcastGateDenied
			case "missing-participant":
				g.Participants = nil
				want = c.ErrBroadcastGateDenied
			case "bad-contact":
				g.Participants[0].ContactID = "bad/id"
				want = c.ErrBroadcastGateDenied
			case "bad-alias":
				g.Participants[0].Alias = "bad"
				want = c.ErrBroadcastGateDenied
			case "duplicate-self":
				g.Participants = append(g.Participants, g.Participants[0])
				want = c.ErrBroadcastGateDenied
			case "duplicate-alias":
				dup := g.Participants[0]
				dup.UserID = "u2"
				g.Participants = append(g.Participants, dup)
				want = c.ErrBroadcastGateDenied
			case "locator-linkage":
				locator.Epoch = 2
				want = ErrInvalidRequest
			case "historical-kind":
				g.Participants[0].Kind = "not-current-authority"
			case "viewer": // a view-only viewer never broadcasts
				g.Participants[0].Kind = string(c.KindViewer)
				want = c.ErrBroadcastGateDenied
			}
			e.put(RoomKey(loc), &room)
			e.put(EpochKey(loc, 1), &g)
			e.put(lk, &locator)
			if deleted != nil {
				if err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, deleted) }); err != nil {
					t.Fatal(err)
				}
			}
			e.svc.cf.transport = nil // Any external provider operation is a regression.
			before := e.db.writtenJSON()
			var got c.BroadcastGateState
			err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) (err error) {
				reads := &broadcastGateReads{ReadTransaction: tx}
				got, err = e.svc.BroadcastGateInTx(context.Background(), reads, subject, "u1")
				if err == nil && reads.calls != 3 {
					t.Fatalf("did not use supplied transaction: %d", reads.calls)
				}
				return err
			})
			if !errors.Is(err, want) {
				t.Fatalf("got %v want %v", err, want)
			}
			if err != nil && got != (c.BroadcastGateState{}) {
				t.Fatalf("refusal leaked state: %+v", got)
			}
			if err == nil && (got.Epoch != 1 || got.ContactID != g.Participants[0].ContactID) {
				t.Fatal(got)
			}
			if before != e.db.writtenJSON() {
				t.Fatal("read wrote storage")
			}
		})
	}
}

func TestBroadcastGateInTxValidationAndFailure(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow))
	for _, tc := range []struct {
		sub c.Subject
		uid string
	}{{c.Subject{}, "u1"}, {c.Subject{Product: "unbound", SpaceID: space, MeetingID: meetingID}, "u1"}, {subject, ""}, {subject, "bad/id"}} {
		if _, err := e.svc.BroadcastGateInTx(e.ctx, &broadcastGateReads{failAt: 1, fault: errors.New("invalid request read")}, tc.sub, tc.uid); !errors.Is(err, ErrInvalidRequest) {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.BroadcastGateInTx(e.ctx, nil, subject, "u1"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	e.mustAdmit("u1", 1)
	fault := errors.New("supplied transaction failure")
	for nth := 1; nth <= 3; nth++ {
		err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			got, err := e.svc.BroadcastGateInTx(ctx, &broadcastGateReads{ReadTransaction: tx, failAt: nth, fault: fault}, subject, "u1")
			if got != (c.BroadcastGateState{}) {
				t.Fatal(got)
			}
			return err
		})
		if !errors.Is(err, fault) {
			t.Fatal(err)
		}
	}
}

// The schedule read must retain this caller's transaction while hiding writes.
type broadcastGateSchedule struct {
	c.ScheduleSource
	t *testing.T
}

func (s broadcastGateSchedule) Schedule(ctx context.Context, tx c.ReadTx, sub c.Subject) (c.Schedule, error) {
	if _, ok := tx.(dal.ReadwriteTransaction); ok {
		s.t.Fatal("schedule received write capability")
	}
	rr := record.NewRecordWithData(RoomKey(subjectLocation(sub)), &RoomRecord{})
	if err := tx.GetMulti(ctx, []record.Record{rr}); err != nil {
		return c.Schedule{}, err
	}
	if !rr.Exists() {
		s.t.Fatal("schedule missed caller snapshot")
	}
	return s.ScheduleSource.Schedule(ctx, tx, sub)
}

func TestBroadcastGateCurrentSchedule(t *testing.T) {
	for _, mode := range []string{"healthy", "cancelled", "moved-future", "expired", "revision", "opening", "start", "end", "extension", "malformed", "read-error", "source-error", "fractional-end", "within-extension"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, withRoomKind(RoomShow))
			e.mustAdmit("u1", 1)
			sched := baseSchedule()
			want := error(nil)
			fault := errors.New("schedule read failed")
			switch mode {
			case "fractional-end":
				sched.EndsAt = sched.EndsAt.Add(time.Microsecond)
				g := e.gate(1)
				g.EndsAt = sched.EndsAt
				g.ClosesAt = closesAt(sched)
				e.put(EpochKey(loc, 1), &g)
			case "within-extension":
				sched.ExtensionMinutes = 5
				g := e.gate(1)
				g.ClosesAt = closesAt(sched)
				e.put(EpochKey(loc, 1), &g)
				e.clk.Set(sched.EndsAt.Add(time.Minute))
			case "cancelled":
				sched.Cancelled = true
				want = ErrRoomClosing
			case "moved-future":
				sched.OpensAt = sched.OpensAt.Add(time.Hour)
				sched.StartsAt = sched.StartsAt.Add(time.Hour)
				sched.EndsAt = sched.EndsAt.Add(time.Hour)
				want = ErrRoomClosing
			case "expired":
				sched.OpensAt = sched.OpensAt.Add(-time.Hour)
				sched.StartsAt = sched.StartsAt.Add(-time.Hour)
				sched.EndsAt = sched.EndsAt.Add(-time.Hour)
				want = ErrRoomClosing
			case "revision":
				sched.OccurrenceRevision = "new"
				want = ErrRoomClosing
			case "opening":
				sched.OpensAt = sched.OpensAt.Add(-time.Minute)
				want = ErrRoomClosing
			case "start":
				sched.StartsAt = sched.StartsAt.Add(time.Minute)
				want = ErrRoomClosing
			case "end":
				sched.EndsAt = sched.EndsAt.Add(time.Minute)
				want = ErrRoomClosing
			case "extension":
				sched.ExtensionMinutes++
				want = ErrRoomClosing
			case "malformed":
				sched.MeetingID = "other"
				want = ErrInvalidRequest
			case "read-error", "source-error":
				want = fault
			}
			e.sched.Set(sched, nil)
			if mode == "source-error" {
				e.sched.Set(sched, fault)
			}
			b := e.svc.cf.products[loc.Product]
			b.Schedule = broadcastGateSchedule{ScheduleSource: b.Schedule, t: t}
			e.svc.cf.products[loc.Product] = b
			e.svc.cf.transport = nil
			before := e.db.writtenJSON()
			err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				r := &broadcastGateReads{ReadTransaction: tx, fault: fault}
				if mode == "read-error" {
					r.failAt = 3
				}
				got, err := e.svc.BroadcastGateInTx(context.Background(), r, subject, "u1")
				if err == nil && (got.Epoch != 1 || r.calls != 4) {
					t.Fatal(got, r.calls)
				}
				if err != nil && got != (c.BroadcastGateState{}) {
					t.Fatal(got)
				}
				return err
			})
			if !errors.Is(err, want) {
				t.Fatalf("got %v want %v", err, want)
			}
			if e.db.writtenJSON() != before {
				t.Fatal("gate read wrote storage")
			}
		})
	}
}
