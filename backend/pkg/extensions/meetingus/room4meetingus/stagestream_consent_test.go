package room4meetingus

import (
	"errors"
	"slices"
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func requireStreamConsent(e *env) {
	b := e.svc.cf.products[loc.Product]
	b.RequireBroadcastConsent = true
	e.svc.cf.products[loc.Product] = b
}

func TestAllStageConsentSnapshot(t *testing.T) {
	for _, strict := range []bool{false, true} {
		for _, mode := range []string{"yes", "withdrawn", "absent", "no-consents", "no-broadcast", "removed", "declined", "unknown", "zero-time", "bad-wording", "empty-wording"} {
			t.Run(map[bool]string{false: "legacy", true: "strict"}[strict]+"/"+mode, func(t *testing.T) {
				e, sessions, _ := twoConnected(t)
				if strict {
					requireStreamConsent(e)
				}
				e.setStage(stageChange(0, "u1", "u2")) // No caller turn: two ordinary selected participants.
				e.consent("u2", c.ConsentYes, "broadcast-v1")
				if mode != "absent" {
					e.consent("u1", c.ConsentYes, "broadcast-v1")
				}
				switch mode {
				case "withdrawn":
					e.consent("u1", c.ConsentWithdrawn, "broadcast-v1")
				case "no-consents":
					e.put(AttendeeKey(loc, "u1"), &c.Attendee{})
				case "no-broadcast":
					e.put(AttendeeKey(loc, "u1"), &c.Attendee{Consents: &c.AttendeeConsents{}})
				case "removed", "declined", "unknown", "zero-time", "bad-wording", "empty-wording":
					at := e.attendee("u1")
					switch mode {
					case "removed":
						at.Removed = &c.AttendeeRemoval{}
					case "declined":
						at.Consents.Broadcast.Answer = c.ConsentDeclined
					case "unknown":
						at.Consents.Broadcast.Answer = "unexpected"
					case "zero-time":
						at.Consents.Broadcast.At = c.Consent{}.At
					case "bad-wording":
						at.Consents.Broadcast.Wording = "bad/wording"
					case "empty-wording":
						at.Consents.Broadcast.Wording = ""
					}
					e.put(AttendeeKey(loc, "u1"), at)
				}
				before := e.db.writtenJSON()
				x, f := newStageStream(t, e)
				oa, err := x.Start(e.ctx, stageSubject, mark, target)
				if err != nil {
					t.Fatal(err)
				}
				want := []string{sessions[1]}
				allowed := mode == "yes" || !strict && (mode == "absent" || mode == "no-consents" || mode == "no-broadcast")
				if allowed {
					want = sessions[:]
				}
				if !slices.Equal(oa.Layout.OnAir, want) || len(f.started()) != 1 || !slices.Equal(f.started()[0].Layout.OnAir, want) {
					t.Fatalf("unsafe start: %+v, want %v", oa, want)
				}
				if !allowed && !slices.Equal(oa.Removed, []string{"u1"}) {
					t.Fatal(oa)
				}
				if before != e.db.writtenJSON() {
					t.Fatal("layout mutated storage")
				}
			})
		}
	}
}

func TestAllStageConsentWithdrawalSync(t *testing.T) {
	for _, cohost := range []bool{false, true} {
		for _, stopFails := range []bool{false, true} {
			t.Run(map[bool]string{false: "sole", true: "cohost"}[cohost]+map[bool]string{false: "/stop-ok", true: "/stop-fails"}[stopFails], func(t *testing.T) {
				e, sessions, _ := twoConnected(t)
				requireStreamConsent(e)
				onAir := []string{"u1"}
				if cohost {
					onAir = append(onAir, "u2")
				}
				e.setStage(stageChange(0, onAir...))
				e.consent("u1", c.ConsentYes, "broadcast-v1")
				e.consent("u2", c.ConsentYes, "broadcast-v1")
				x, f := newStageStream(t, e)
				oa, err := x.Start(e.ctx, stageSubject, mark, target)
				if err != nil {
					t.Fatal(err)
				}
				e.consent("u1", c.ConsentWithdrawn, "broadcast-v1") // Stage cleanup still pending; presence unchanged.
				if stopFails {
					f.stopErr = map[string]error{oa.Room: errors.New("provider unavailable")}
				}
				got, err := x.Sync(e.ctx, stageSubject, mark)
				if cohost {
					if err != nil || !slices.Equal(got.Layout.OnAir, []string{sessions[1]}) || len(f.sent()) != 1 || !slices.Equal(f.sent()[0].Layout.OnAir, []string{sessions[1]}) || len(f.stopped()) != 0 {
						t.Fatal(got, err)
					}
				} else {
					if !errors.Is(err, ErrNothingOnAir) || len(f.sent()) != 0 || len(f.stopped()) != 1 {
						t.Fatal(got, err)
					}
					if stopFails {
						if !errors.Is(err, ErrStreamNotCleared) || len(x.live[loc]) != 1 {
							t.Fatal("failed cleanup forgotten", err)
						}
						f.stopErr = nil
						_, err = x.Sync(e.ctx, stageSubject, mark)
						if !errors.Is(err, ErrStreamStopped) || len(f.stopped()) != 2 || len(x.live[loc]) != 0 {
							t.Fatal("cleanup retry", err)
						}
					} else if !errors.Is(err, ErrStreamStopped) {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

func TestAllStageConsentReadFailure(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.setStage(stageChange(0, "u1", "u2"))
	x, f := newStageStream(t, e)
	if _, err := x.Start(e.ctx, stageSubject, mark, target); err != nil {
		t.Fatal(err)
	}
	e.db.fault = failNth("read", "/attendees/u2$", 1)
	if _, err := x.Sync(e.ctx, stageSubject, mark); !errors.Is(err, ErrStreamStopped) {
		t.Fatal(err)
	}
	if len(f.sent()) != 0 || len(f.stopped()) != 1 {
		t.Fatal("partial snapshot sent")
	}
}
