package room4meetingus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
)

func TestAgendaSeams(t *testing.T) {
	e := newEnv(t)
	if !loc.Valid() || (Location{}).Valid() || !ValidID("c-u1") || ValidID("a b") || !ValidRequestID("request-00000001") || ValidRequestID("short") {
		t.Fatal("validators")
	}
	if !e.svc.Now().Equal(e.clk.Now()) {
		t.Fatal("clock")
	}
	if b, ok := e.svc.Product(product); !ok || b.Authority != e.auth {
		t.Fatal("product")
	}
	if _, ok := e.svc.Product("other"); ok || e.svc.HasAgenda() || e.svc.HasConsentMembers() {
		t.Fatal("unknown product, or an agenda without a plan source, or member status by default")
	}
	members, err := New(WithClock(e.clk.Now), WithTransport("acct1", "test", e.tr), WithAliasKey(e.svc.cf.aliasKey), WithIntentRecovery(e.rec),
		WithProduct(ProductBinding{Product: product, Authority: e.auth, Schedule: e.sched, Meetings: meetingFactory{ext: product},
			Disclosure: roomtest.NewDisclosure(c.ConsentDisclosure{}), Roster: roomtest.NewRoster(), ConsentMemberStatusVisible: true}))
	if err != nil || !members.HasConsentMembers() {
		t.Fatal("member status", err)
	}
	for range DefaultRateLimits[OpAgenda].PerUser {
		if err := e.svc.LimitUser(e.ctx, OpAgenda, "u1"); err != nil {
			t.Fatal(err) // allowAll
		}
	}
	lim, _ := New(WithClock(e.clk.Now), WithTransport("acct1", "test", e.tr), WithAliasKey(e.svc.cf.aliasKey),
		WithProduct(e.svc.cf.products[product]), WithIntentRecovery(e.rec))
	for range DefaultRateLimits[OpAgendaAdjust].PerUser {
		if err := lim.LimitUser(e.ctx, OpAgendaAdjust, "u1"); err != nil {
			t.Fatal(err)
		}
	}
	withAgenda := e.svc.cf.products[product]
	withAgenda.Agenda = roomtest.NewAgendaPlan(c.AgendaPlan{})
	if ag, _ := New(WithClock(e.clk.Now), WithTransport("acct1", "test", e.tr), WithAliasKey(e.svc.cf.aliasKey),
		WithProduct(withAgenda), WithIntentRecovery(e.rec)); !ag.HasAgenda() {
		t.Fatal("HasAgenda")
	}
	if e.svc.HasConsent() {
		t.Fatal("consent without a disclosure source")
	}
	withConsent := e.svc.cf.products[product]
	withConsent.Disclosure = roomtest.NewDisclosure(c.ConsentDisclosure{})
	if cs, _ := New(WithClock(e.clk.Now), WithTransport("acct1", "test", e.tr), WithAliasKey(e.svc.cf.aliasKey),
		WithProduct(withConsent), WithIntentRecovery(e.rec)); !cs.HasConsent() {
		t.Fatal("HasConsent")
	}
	var rl *RateLimitedError
	if err := lim.LimitUser(e.ctx, OpAgendaAdjust, "u1"); !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatal("adjust budget not enforced", err)
	}

	b, _ := e.svc.Product(product)
	now := e.clk.Now()
	check := func(dec c.EntryDecision, derr error) (Member, bool, error) {
		e.auth.Set(dec, derr)
		var m Member
		var ok bool
		var err error
		if terr := e.svc.ro(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			if _, isRO := ReadOnly(tx).(readOnly); !isRO {
				t.Fatal("ReadOnly view")
			}
			m, ok, err = e.svc.AuthorizeMember(ctx, tx, b, "u1", loc, now)
			return nil
		}); terr != nil {
			t.Fatal(terr)
		}
		return m, ok, err
	}
	if m, ok, err := check(allow("u1", now), nil); err != nil || !ok || m.ContactID != "c-u1" || m.Kind != c.KindMember {
		t.Fatal(m, ok, err)
	}
	other := allow("u1", now)
	other.SpaceID = "space2"
	removed := c.EntryDecision{Reason: c.ReasonNotFound}
	for _, dec := range []c.EntryDecision{other, removed} {
		if m, ok, err := check(dec, nil); err != nil || ok || m != (Member{}) {
			t.Fatal(dec, m, ok, err)
		}
	}
	expired := allow("u1", now)
	expired.ValidUntil = now
	for _, tc := range []struct {
		dec c.EntryDecision
		err error
	}{{expired, nil}, {c.EntryDecision{}, errors.New("down")}} {
		if _, ok, err := check(tc.dec, tc.err); ok || !errors.Is(err, ErrServiceUnavailable) {
			t.Fatal(tc, ok, err)
		}
	}
}
