// Copyright 2026 Sneat.app
package room4meetingus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func fixedFence(since time.Time) EntryFence {
	return func(context.Context, dal.ReadTransaction) (time.Time, error) { return since, nil }
}

func TestConfirmDepartureWaitsThroughCredentialReuseAndReadsAllDevices(t *testing.T) {
	e := newPromptEnv(t)
	a := e.mustAdmit("caller", 1)
	b := e.mustAdmit("other", 2)
	name := e.gate(1).RoomName
	join := func(pass EnterResult) string {
		sid, err := e.fake.Join(name, pass.Credential.Reveal())
		if err != nil {
			t.Fatal(err)
		}
		return sid
	}
	join(a)
	other := join(b)
	second := e.mustAdmit("caller", 3)
	join(second)
	start := e.clk.Now()
	check := func(want error) {
		t.Helper()
		if err := e.svc.ConfirmDeparture(e.ctx, loc, "caller", fixedFence(start)); !errors.Is(err, want) {
			t.Fatalf("departure = %v, want %v", err, want)
		}
	}
	check(ErrMediaPresent)
	presence, err := e.tr.Presence(e.ctx, name)
	if err != nil || len(presence) != 1 || presence[0].SessionID != other {
		t.Fatalf("other participant lost or a caller device remained: %v %v", presence, err)
	}
	join(a) // removing a device did not invalidate its unexpired token
	check(ErrMediaPresent)
	check(ErrMediaPresent)
	e.clk.Set(e.gate(1).usableUntil("caller").Add(e.svc.cf.freshness - time.Second))
	e.tr.presenceHook = func() { e.clk.Add(2 * time.Second) }
	check(ErrMediaPresent) // crossing the cutoff during a presence call requires one more fresh read
	e.tr.presenceHook = nil
	check(nil)
	if _, err = e.fake.Join(name, a.Credential.Reveal()); err == nil {
		t.Fatal("old token rejoined after departure confirmation")
	}
	e.tr.presenceErr.Store(p.NewError(p.KindTruncated, "presence", 0))
	if err = e.svc.ConfirmDeparture(e.ctx, loc, "caller", fixedFence(start)); err == nil {
		t.Fatal("accepted incomplete read")
	}
}

func TestConfirmDepartureRequiresSameProductFenceAndEpochIdentity(t *testing.T) {
	e := newEnv(t)
	at := e.clk.Now().Add(-4 * time.Minute)
	for _, bad := range []EntryFence{nil, fixedFence(time.Time{}), fixedFence(e.clk.Now().Add(time.Second))} {
		if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", bad); err == nil {
			t.Fatal("missing admission fence")
		}
	}
	if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(at)); err != nil {
		t.Fatal(err)
	} // never entered
	e.mustAdmit("u1", 1)
	if err := e.svc.ConfirmDeparture(e.ctx, loc, "never", fixedFence(at)); err != nil {
		t.Fatal(err)
	}
	reads := 0
	if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", func(context.Context, dal.ReadTransaction) (time.Time, error) {
		reads++
		return at.Add(time.Duration(reads) * time.Second), nil
	}); !errors.Is(err, ErrMediaPresent) {
		t.Fatalf("superseded fence: %v", err)
	}
	e.setStage(stageChange(0, "u1"))
	if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(at)); !errors.Is(err, ErrMediaPresent) {
		t.Fatalf("on air: %v", err)
	}
	e.setStage(stageChange(1))
	g := e.gate(1)
	reverseKey := LocatorKey(g.Account, g.Mode, g.RoomName)
	var reverse LocatorRecord
	if !e.get(reverseKey, &reverse) {
		t.Fatal("missing original locator")
	}
	reverse.MeetingID = "another"
	e.put(reverseKey, &reverse)
	if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(at)); !errors.Is(err, errStorage) {
		t.Fatalf("other room locator: %v", err)
	}
}

func TestPrivateConversationRequiresOriginalProductSubjectAndIsNeverStreamed(t *testing.T) {
	e := newPromptEnv(t)
	key := record.NewKeyWithID("privateSubjects", "original")
	b := e.svc.cf.products[loc.Product]
	b.Meetings = nil
	b.Room = RoomPrivateConversation
	b.InProcessOnly = true
	b.ExistingSubject = func(Location) (*record.Key, error) { return key, nil }
	e.svc.cf.products[loc.Product] = b
	if !b.validSubject() || e.svc.ServesHTTP(loc.Product) {
		t.Fatal("private room route exposed")
	}
	if got := e.enter("caller", 1); got.Outcome == OutcomeAdmitted || e.tr.tokens.Load() != 0 {
		t.Fatal("absent canonical room admitted")
	}
	original := struct{ Name string }{Name: "private details"}
	e.put(key, &original)
	a := e.mustAdmit("caller", 2)
	bPass := e.mustAdmit("other", 3)
	g := e.gate(1)
	if g.MeetingKey != key.String() {
		t.Fatal(g.MeetingKey)
	}
	var reread struct{ Name string }
	if !e.get(key, &reread) || reread != original {
		t.Fatal("original product record changed")
	}
	for _, pass := range []EnterResult{a, bPass} {
		if _, err := e.fake.Join(g.RoomName, pass.Credential.Reveal()); err != nil {
			t.Fatal(err)
		}
	}
	physical, err := e.tr.GetRoom(e.ctx, g.RoomName)
	if err != nil || !physical.Profile.Private || physical.Profile.RecordingEnabled {
		t.Fatalf("private physical room: %v %v", physical.Profile, err)
	}
	if _, err = e.svc.SetStage(e.ctx, stageChange(0, "caller")); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err = e.svc.OnAirLayout(e.ctx, c.Subject(loc), ""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	b.InProcessOnly = false
	if b.validSubject() {
		t.Fatal("publicly mountable binding")
	}
}

func TestDelayedDepartureCannotEjectReplacementMembership(t *testing.T) {
	for _, kind := range []RoomKind{RoomShow, RoomPrivateConversation} {
		t.Run(string(kind), func(t *testing.T) {
			e := newPromptEnv(t)
			first := e.mustAdmit("u1", 1)
			g := e.gate(1)
			sid, err := e.fake.Join(g.RoomName, first.Credential.Reveal())
			if err != nil {
				t.Fatal(err)
			}
			b := e.svc.cf.products[loc.Product]
			b.Room = kind
			e.svc.cf.products[loc.Product] = b
			at := e.clk.Now()
			changed := false
			e.tr.presenceHook = func() {
				if changed {
					return
				}
				changed = true
				if err := e.fake.Leave(sid); err != nil {
					t.Fatal(err)
				}
				if _, err := e.fake.Join(g.RoomName, first.Credential.Reveal()); err != nil {
					t.Fatal(err)
				}
			}
			err = e.svc.ConfirmDeparture(e.ctx, loc, "u1", func(context.Context, dal.ReadTransaction) (time.Time, error) {
				if changed {
					return at.Add(-time.Minute), nil
				}
				return at, nil
			})
			if !errors.Is(err, ErrMediaPresent) || e.tr.ejects.Load() != 0 {
				t.Fatalf("stale departure ejected replacement: %v, %d", err, e.tr.ejects.Load())
			}
		})
	}
}

func TestDepartureRefusesDamagedOwnershipOrUnconfirmedProviderResult(t *testing.T) {
	for name, damage := range map[string]func(*env, *GateRecord){
		"room identity": func(e *env, g *GateRecord) { e.put(RoomKey(loc), &RoomRecord{CurrentEpoch: 1}) },
		"missing epoch": func(e *env, g *GateRecord) {
			var room RoomRecord
			e.get(RoomKey(loc), &room)
			room.CurrentEpoch = 2
			e.put(RoomKey(loc), &room)
		},
		"account":          func(e *env, g *GateRecord) { g.Account = "other"; e.put(EpochKey(loc, 1), g) },
		"credential owner": func(e *env, g *GateRecord) { g.Participants = nil; e.put(EpochKey(loc, 1), g) },
		"alias collision": func(e *env, g *GateRecord) {
			g.Participants = append(g.Participants, ParticipantEntry{UserID: "other", Alias: g.Participants[0].Alias})
			e.put(EpochKey(loc, 1), g)
		},
		"room name": func(e *env, g *GateRecord) { g.RoomName = "invalid"; e.put(EpochKey(loc, 1), g) },
		"unreadable locator": func(e *env, g *GateRecord) {
			e.db.fault = failNth("read", LocatorKey(g.Account, g.Mode, g.RoomName).String(), 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.mustAdmit("u1", 1)
			g := e.gate(1)
			damage(e, &g)
			if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(e.clk.Now())); err == nil || e.tr.ejects.Load() != 0 {
				t.Fatalf("invalid authority allowed ejection: %v", err)
			}
		})
	}
	t.Run("fence read fails on recheck", func(t *testing.T) {
		e := newEnv(t)
		reads := 0
		err := e.svc.ConfirmDeparture(e.ctx, loc, "never", func(context.Context, dal.ReadTransaction) (time.Time, error) {
			reads++
			if reads == 2 {
				return time.Time{}, errHarness
			}
			return e.clk.Now(), nil
		})
		if !errors.Is(err, errHarness) {
			t.Fatal(err)
		}
	})
	t.Run("absent physical room", func(t *testing.T) {
		e := newEnv(t)
		e.mustAdmit("u1", 1)
		at := e.clk.Now()
		e.clk.Add(4 * time.Minute)
		e.tr.presenceErr.Store(p.NewError(p.KindNotFound, "presence", 404))
		if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(at)); !errors.Is(err, p.ErrNotFound) {
			t.Fatal("absence of a call was accepted as deletion", err)
		}
		e.tr.getErr.Store(p.NewError(p.KindNotFound, "get_room", 404))
		if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(at)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("failed ejection", func(t *testing.T) {
		e := newPromptEnv(t)
		pass := e.mustAdmit("u1", 1)
		g := e.gate(1)
		if _, err := e.fake.Join(g.RoomName, pass.Credential.Reveal()); err != nil {
			t.Fatal(err)
		}
		providerFailure := p.NewError(p.KindUnknownOutcome, "eject", 500)
		e.tr.ejectErr.Store(providerFailure)
		if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(e.clk.Now())); !errors.Is(err, providerFailure) {
			t.Fatal(err)
		}
	})
	t.Run("malformed provider participant", func(t *testing.T) {
		e := newPromptEnv(t)
		e.mustAdmit("u1", 1)
		e.svc.cf.transport = invalidDeparturePresence{Transport: e.tr}
		if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(e.clk.Now())); !errors.Is(err, errProvider) {
			t.Fatal(err)
		}
	})
	t.Run("missing subject key", func(t *testing.T) {
		e := newEnv(t)
		b := e.svc.cf.products[loc.Product]
		b.Room = RoomPrivateConversation
		b.Meetings = nil
		b.InProcessOnly = true
		b.ExistingSubject = func(Location) (*record.Key, error) { return nil, errHarness }
		e.svc.cf.products[loc.Product] = b
		if pass := e.enter("u1", 1); pass.Outcome == OutcomeAdmitted || e.tr.tokens.Load() != 0 {
			t.Fatal("admitted without product key")
		}
	})
}

type invalidDeparturePresence struct{ p.Transport }

func (invalidDeparturePresence) Presence(context.Context, string) ([]p.PresentParticipant, error) {
	return []p.PresentParticipant{{SessionID: "foreign"}}, nil
}

type contradictorySessions struct{ p.Transport }

func (c contradictorySessions) Presence(ctx context.Context, name string) ([]p.PresentParticipant, error) {
	rows, err := c.Transport.Presence(ctx, name)
	if len(rows) == 2 {
		rows[0].SessionID = rows[1].SessionID
	}
	return rows, err
}
func TestDepartureNeverEjectsAmbiguousSession(t *testing.T) {
	e := newPromptEnv(t)
	a := e.mustAdmit("u1", 1)
	b := e.mustAdmit("u2", 2)
	room := e.gate(1).RoomName
	for _, pass := range []EnterResult{a, b} {
		if _, err := e.fake.Join(room, pass.Credential.Reveal()); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.cf.transport = contradictorySessions{e.tr}
	if err := e.svc.ConfirmDeparture(e.ctx, loc, "u1", fixedFence(e.clk.Now())); !errors.Is(err, errProvider) || e.tr.ejects.Load() != 0 {
		t.Fatalf("ambiguous participant session: %v, %d ejections", err, e.tr.ejects.Load())
	}
}
