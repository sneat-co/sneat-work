package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

var attendanceSubject = c.Subject{Product: product, SpaceID: space, MeetingID: meetingID}

// attendance reads the port in one read-only transaction of the recorded
// database (read faults apply); the port gets no write methods.
func (e *env) attendance(sub c.Subject) (c.MeetingAttendance, error) {
	e.t.Helper()
	var out c.MeetingAttendance
	err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		out, err = e.svc.Attendance(ctx, tx, sub)
		return err
	})
	return out, err
}

func (e *env) mustAttendance() c.MeetingAttendance {
	e.t.Helper()
	a, err := e.attendance(attendanceSubject)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := a.Validate(); err != nil {
		e.t.Fatal(err)
	}
	return a
}

func tp(t time.Time) *time.Time { return &t }

// closedSession is one attributed provider session joined at join and left d later.
func closedSession(id string, slot int, join time.Time, d time.Duration) SessionFact {
	leave := join.Add(d)
	return SessionFact{SessionID: id, Slot: slot, SlotMax: slot, JoinAt: tp(join), JoinAtMax: tp(join), JoinReceivedAt: tp(join),
		LeaveAt: tp(leave), LeaveAtMin: tp(leave), LeaveReceivedAt: tp(leave), Joins: 1, Leaves: 1}
}

func openSession(id string, slot int, join time.Time) SessionFact {
	return SessionFact{SessionID: id, Slot: slot, SlotMax: slot, JoinAt: tp(join), JoinAtMax: tp(join),
		JoinReceivedAt: tp(join.Add(time.Second)), Joins: 1}
}

// attFixture is a stored room: per epoch a gate and the connections
// documents of its participants (fixtures, written straight to storage).
type attFixture struct {
	room  RoomRecord
	gates []GateRecord
	docs  map[int][]ConnectionsRecord // by epoch
}

// cleanFixture: one closed epoch of a 1:1 call, a customer (member) and a
// mentor, each connected for 45 minutes on one device.
func cleanFixture() *attFixture {
	closed := tStart.Add(50 * time.Minute)
	g := GateRecord{Epoch: 1, Product: string(product), SpaceID: string(space), MeetingID: meetingID,
		Account: "acct1", Mode: string(p.ModeTest), Seq: 9, ClosedAt: &closed,
		State: GateClosed, Participants: []ParticipantEntry{
			{UserID: "cust1", Alias: "aliasC", ContactID: "c-cust1", Kind: string(c.KindMember)},
			{UserID: "ment1", Alias: "aliasM", ContactID: "c-ment1", Kind: string(c.KindMentor)},
		}}
	return &attFixture{
		room:  RoomRecord{Product: string(product), SpaceID: string(space), MeetingID: meetingID, CurrentEpoch: 1},
		gates: []GateRecord{g},
		docs: map[int][]ConnectionsRecord{1: {
			{Epoch: 1, Alias: "aliasC", Sessions: []SessionFact{closedSession("sC1", 1, tStart, 45*time.Minute)}},
			{Epoch: 1, Alias: "aliasM", Sessions: []SessionFact{closedSession("sM1", 1, tStart.Add(time.Second), 45*time.Minute)}},
		}},
	}
}

func openedFixture() *attFixture {
	f := cleanFixture()
	g := &f.gates[0]
	g.State, g.ClosedAt = GateOpen, nil
	return f
}

func (f *attFixture) store(e *env) {
	e.put(RoomKey(loc), &f.room)
	for i := range f.gates {
		g := &f.gates[i]
		g.RoomName = fmt.Sprintf("grpt-%040d", i+1)
		e.put(EpochKey(loc, i+1), g)
		e.put(LocatorKey(g.Account, g.Mode, g.RoomName), &LocatorRecord{
			Account: g.Account, Mode: g.Mode, RoomName: g.RoomName,
			Product: g.Product, SpaceID: g.SpaceID, MeetingID: g.MeetingID, Epoch: g.Epoch,
		})
	}
	for epoch, docs := range f.docs {
		for i := range docs {
			e.put(ConnectionsKey(loc, epoch, docs[i].Alias), &docs[i])
		}
	}
}

func TestAttendanceSourceImplemented(t *testing.T) {
	var _ c.AttendanceSource = (*Service)(nil)
}

func TestAttendanceNoRoom(t *testing.T) {
	e := newEnv(t)
	a := e.mustAttendance()
	if a.Entered || a.Final || len(a.Intervals) != 0 || a.Revision != 0 || a.Subject != attendanceSubject {
		t.Fatalf("%+v", a)
	}
}

func TestAttendanceRefusesUnboundOrMalformed(t *testing.T) {
	e := newEnv(t)
	cleanFixture().store(e)
	for name, sub := range map[string]c.Subject{
		"unbound product":  {Product: "otherprod", SpaceID: space, MeetingID: meetingID},
		"bad product":      {Product: "X", SpaceID: space, MeetingID: meetingID},
		"bad space":        {Product: product, SpaceID: "a-b", MeetingID: meetingID},
		"empty meeting id": {Product: product, SpaceID: space},
		"bad meeting id":   {Product: product, SpaceID: space, MeetingID: "a/b"},
	} {
		if a, err := e.attendance(sub); !errors.Is(err, ErrInvalidRequest) || a.Entered || len(a.Intervals) != 0 {
			t.Error(name, a, err)
		}
	}
}

func TestAttendanceClosedOneToOne(t *testing.T) {
	e := newEnv(t)
	cleanFixture().store(e)
	a := e.mustAttendance()
	want := []c.ConnectionInterval{
		{Epoch: 1, UserID: "cust1", ContactID: "c-cust1", Kind: c.KindMember, SessionID: "sC1", Start: tStart, End: tStart.Add(45 * time.Minute)},
		{Epoch: 1, UserID: "ment1", ContactID: "c-ment1", Kind: c.KindMentor, SessionID: "sM1", Start: tStart.Add(time.Second),
			End: tStart.Add(time.Second + 45*time.Minute)},
	}
	if !a.Entered || !a.Final || a.Subject != attendanceSubject || !slices.EqualFunc(a.Intervals, want, sameInterval) {
		t.Fatalf("%+v", a)
	}
	if a.Revision != 9+2+2 { // gate seq + (joins + leaves) of both sessions
		t.Fatal(a.Revision)
	}
	for _, iv := range a.Intervals {
		if iv.End.Sub(iv.Start) != 45*time.Minute {
			t.Fatal(iv)
		}
	}
	// the port writes nothing: a second read sees the same evidence
	if b := e.mustAttendance(); b.Revision != a.Revision || !slices.EqualFunc(a.Intervals, b.Intervals, sameInterval) {
		t.Fatalf("%+v", b)
	}
}

func TestAttendanceOpenConnectionsAndReconnect(t *testing.T) {
	e := newEnv(t)
	f := openedFixture()
	f.store(e)
	if a := e.mustAttendance(); !a.OpenConnectionsKnown || len(a.OpenConnections) != 0 || len(a.Intervals) != 2 {
		t.Fatalf("closed sessions are not open observations: %+v", a)
	}

	rejoined := tStart.Add(46 * time.Minute)
	f.docs[1][0].Sessions = append(f.docs[1][0].Sessions, openSession("sZ", 1, rejoined))
	f.docs[1][1].Sessions = append(f.docs[1][1].Sessions, openSession("sA", 2, rejoined.Add(time.Second)))
	f.store(e)
	a := e.mustAttendance()
	if !a.OpenConnectionsKnown || a.Final || len(a.OpenConnections) != 2 || len(a.Intervals) != 2 {
		t.Fatalf("open observations stay separate from closed intervals: %+v", a)
	}
	cn := a.OpenConnections[1]
	if a.OpenConnections[0].SessionID != "sA" || cn.SessionID != "sZ" || cn.Epoch != 1 || cn.UserID != "cust1" ||
		cn.ContactID != "c-cust1" || cn.Kind != c.KindMember || !cn.JoinedAt.Equal(rejoined) ||
		!cn.JoinReceivedAt.Equal(rejoined.Add(time.Second)) {
		t.Fatalf("unexpected open connection evidence: %+v", a.OpenConnections)
	}

	f.docs[1][0].Sessions[1] = closedSession("sZ", 1, rejoined, time.Minute)
	f.store(e)
	if a := e.mustAttendance(); !a.OpenConnectionsKnown || len(a.OpenConnections) != 1 ||
		a.OpenConnections[0].SessionID != "sA" || len(a.Intervals) != 3 {
		t.Fatalf("only provider leave evidence moves a session to intervals: %+v", a)
	}
}

func TestAttendanceOpenConnectionsUnknown(t *testing.T) {
	for name, mutate := range map[string]func(*attFixture, *ConnectionsRecord, *SessionFact){
		"closing epoch": func(f *attFixture, _ *ConnectionsRecord, _ *SessionFact) { f.gates[0].State = GateClosing },
		"other account": func(f *attFixture, _ *ConnectionsRecord, _ *SessionFact) { f.gates[0].Account = "acct2" },
		"unresolved marker": func(f *attFixture, _ *ConnectionsRecord, _ *SessionFact) {
			f.gates[0].Connections = []ConnectionEntry{{Alias: "aliasM", Unresolved: true}}
		},
		"marker without a document": func(f *attFixture, _ *ConnectionsRecord, _ *SessionFact) {
			f.gates[0].Connections = []ConnectionEntry{{Alias: "missing"}}
		},
		"live supersession": func(f *attFixture, _ *ConnectionsRecord, _ *SessionFact) {
			f.gates[0].LiveSuperseded = []string{"aliasM"}
		},
		"recorded ejection": func(f *attFixture, _ *ConnectionsRecord, _ *SessionFact) {
			f.gates[0].Ejections = []EjectionEntry{{UserID: "ment1"}}
		},
		"unattributed": func(_ *attFixture, _ *ConnectionsRecord, sf *SessionFact) { sf.Unattributed = true },
		"conflict":     func(_ *attFixture, _ *ConnectionsRecord, sf *SessionFact) { sf.SlotMax = 2 },
		"missing receipt": func(_ *attFixture, _ *ConnectionsRecord, sf *SessionFact) {
			sf.JoinReceivedAt = nil
		},
		"observed leave without timestamp": func(_ *attFixture, _ *ConnectionsRecord, sf *SessionFact) {
			sf.Leaves = 1
		},
		"readback confirmed absence": func(_ *attFixture, d *ConnectionsRecord, sf *SessionFact) {
			d.Absent = []SlotTime{{Slot: sf.Slot, At: *sf.JoinAt}}
		},
		"superseded session": func(_ *attFixture, d *ConnectionsRecord, sf *SessionFact) {
			// The old join was already known when slot 2 was superseded and
			// no later receipt proves a contradiction. Check the window even
			// when Gaps has no reason to reject the evidence.
			sf.Slot, sf.SlotMax = 2, 2
			d.Supersessions = []Supersession{{Slot: sf.Slot, At: sf.JoinReceivedAt.Add(time.Second), Through: *sf.JoinAt}}
		},
		"overflowed join": func(_ *attFixture, d *ConnectionsRecord, sf *SessionFact) {
			d.OverflowJoins = []SlotTime{{Slot: 2, At: *sf.JoinAt}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			f := openedFixture()
			f.docs[1][0].Sessions = append(f.docs[1][0].Sessions, openSession("openC", 2, tStart.Add(time.Minute)))
			d := &f.docs[1][1]
			d.Sessions = append(d.Sessions, openSession("openM", 1, tStart.Add(time.Minute)))
			mutate(f, d, &d.Sessions[1])
			f.store(e)
			if a := e.mustAttendance(); a.OpenConnectionsKnown || len(a.OpenConnections) != 0 || len(a.Intervals) != 2 {
				t.Fatalf("ambiguous open evidence must not change closed intervals: %+v", a)
			}
		})
	}
}

func TestAttendanceOpenEvidenceUsesOnlyCurrentEpoch(t *testing.T) {
	e := newEnv(t)
	f := openedFixture()
	current := f.gates[0]
	current.Epoch = 2
	f.room.CurrentEpoch = 2
	f.gates[0].State = GateClosing
	f.gates = append(f.gates, current)
	f.docs[1][0].Sessions = append(f.docs[1][0].Sessions, openSession("old", 2, tStart))
	f.docs[2] = []ConnectionsRecord{
		{Epoch: 2, Alias: "aliasC", Sessions: []SessionFact{openSession("current", 1, tStart.Add(time.Hour))}},
	}
	f.store(e)
	a := e.mustAttendance()
	if !a.OpenConnectionsKnown || len(a.OpenConnections) != 1 || a.OpenConnections[0].Epoch != 2 ||
		a.OpenConnections[0].SessionID != "current" || len(a.Intervals) != 2 {
		t.Fatalf("only the current epoch's open observations are included: %+v", a)
	}
}

func sameInterval(a, b c.ConnectionInterval) bool {
	return a.Epoch == b.Epoch && a.UserID == b.UserID && a.ContactID == b.ContactID && a.Kind == b.Kind &&
		a.SessionID == b.SessionID && a.Start.Equal(b.Start) && a.End.Equal(b.End)
}

// A participant who never connected has no connections document: no
// intervals, and the evidence can still be final.
func TestAttendanceParticipantWithoutConnections(t *testing.T) {
	e := newEnv(t)
	f := cleanFixture()
	f.docs[1] = f.docs[1][:1]
	f.store(e)
	a := e.mustAttendance()
	if !a.Final || len(a.Intervals) != 1 || a.Intervals[0].UserID != "cust1" {
		t.Fatalf("%+v", a)
	}
	// an epoch without participants reads no connections at all
	f = cleanFixture()
	f.gates[0].Participants, f.docs = nil, nil
	e2 := newEnv(t)
	f.store(e2)
	if a := e2.mustAttendance(); !a.Entered || !a.Final || len(a.Intervals) != 0 || a.Revision != 9 {
		t.Fatalf("%+v", a)
	}
}

func TestAttendanceRejectsMismatchedStoredIdentity(t *testing.T) {
	for name, mutate := range map[string]func(*attFixture){
		"room subject":       func(f *attFixture) { f.room.MeetingID = "other" },
		"historical subject": func(f *attFixture) { f.gates[0].MeetingID = "other" },
		"historical account": func(f *attFixture) { f.gates[0].Account = "acct2" },
		"historical mode":    func(f *attFixture) { f.gates[0].Mode = string(p.ModeLive) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			f := cleanFixture()
			f.room.CurrentEpoch = 2
			g := f.gates[0]
			g.Epoch = 2
			f.gates = append(f.gates, g)
			f.store(e)
			mutate(f)
			e.put(RoomKey(loc), &f.room)
			e.put(EpochKey(loc, 1), &f.gates[0])
			a, err := e.attendance(attendanceSubject)
			if !errors.Is(err, errStorage) || a.Final || len(a.Intervals) != 0 {
				t.Fatalf("final=%v, intervals=%d, err=%v", a.Final, len(a.Intervals), err)
			}
		})
	}
}

func TestAttendanceMarkerWithoutMatchingFact(t *testing.T) {
	for name, tc := range map[string]struct {
		fixture   func() *attFixture
		mutate    func(*attFixture)
		intervals int
	}{
		"closed epoch, no alias document": {cleanFixture, func(f *attFixture) {
			f.docs[1] = f.docs[1][:1]
		}, 1},
		"open epoch, alias document lacks session": {openedFixture, func(*attFixture) {}, 2},
		"open epoch, referenced session already left": {openedFixture, func(f *attFixture) {
			f.gates[0].Connections[0].SessionID = "sM1"
			f.gates[0].Connections[0].JoinedAt = *f.docs[1][1].Sessions[0].JoinAt
		}, 2},
		"open epoch, referenced session disagrees on slot": {openedFixture, func(f *attFixture) {
			f.docs[1][1].Sessions = append(f.docs[1][1].Sessions, openSession("missing", 2, tStart))
		}, 2},
		"open epoch, referenced session disagrees on join": {openedFixture, func(f *attFixture) {
			f.docs[1][1].Sessions = append(f.docs[1][1].Sessions, openSession("missing", 1, tStart.Add(time.Second)))
		}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			f := tc.fixture()
			f.gates[0].Connections = []ConnectionEntry{{Alias: "aliasM", Slot: 1, SessionID: "missing", JoinedAt: tStart}}
			tc.mutate(f)
			f.store(e)
			a := e.mustAttendance()
			if a.Final || a.OpenConnectionsKnown || len(a.OpenConnections) != 0 || len(a.Intervals) != tc.intervals {
				t.Fatalf("final=%v, open known=%v, open=%d, intervals=%d", a.Final, a.OpenConnectionsKnown, len(a.OpenConnections), len(a.Intervals))
			}
		})
	}
}

func TestAttendanceRejectsDuplicateEpochSession(t *testing.T) {
	for name, fixture := range map[string]func() *attFixture{
		"two closed sessions": func() *attFixture {
			f := cleanFixture()
			// The starts differ, so the interval sort keys alone cannot detect this.
			f.docs[1][1].Sessions[0].SessionID = "sC1"
			return f
		},
		"closed and open session": func() *attFixture {
			f := openedFixture()
			f.docs[1][1].Sessions = append(f.docs[1][1].Sessions, openSession("sC1", 2, tStart))
			return f
		},
		"two open sessions": func() *attFixture {
			f := openedFixture()
			for i := range f.docs[1] {
				f.docs[1][i].Sessions = append(f.docs[1][i].Sessions, openSession("open", 2, tStart))
			}
			return f
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			fixture().store(e)
			a, err := e.attendance(attendanceSubject)
			if !errors.Is(err, errStorage) || a.Entered || a.Final || a.OpenConnectionsKnown || len(a.Intervals) != 0 || len(a.OpenConnections) != 0 {
				t.Fatalf("%+v %v", a, err)
			}
		})
	}
}

func TestAttendanceNotFinal(t *testing.T) {
	cust := func(f *attFixture) *ConnectionsRecord { return &f.docs[1][0] }
	for name, tc := range map[string]struct {
		mut       func(*attFixture)
		intervals int // closed attributed intervals still reported
	}{
		"epoch open":        {func(f *attFixture) { f.gates[0].ClosedAt, f.gates[0].State = nil, GateOpen }, 2},
		"open session":      {func(f *attFixture) { cust(f).Sessions[0].LeaveAt, cust(f).Sessions[0].LeaveAtMin = nil, nil }, 1},
		"conflicting slots": {func(f *attFixture) { cust(f).Sessions[0].SlotMax = 2 }, 2},
		"conflicting join": {func(f *attFixture) {
			cust(f).Sessions[0].JoinAtMax = tp(cust(f).Sessions[0].JoinAt.Add(5 * time.Second))
		}, 2},
		"duration unknown": {func(f *attFixture) { cust(f).Sessions[0].DurationUnknown = true }, 2},
		"unattributed session": {func(f *attFixture) {
			s := closedSession("sX9", 2, tStart, time.Minute)
			s.Unattributed = true
			cust(f).Sessions = append(cust(f).Sessions, s)
		}, 2},
		"anomaly":         {func(f *attFixture) { cust(f).Anomalies = []string{AnomalyJoinAfterClose} }, 2},
		"overflow events": {func(f *attFixture) { cust(f).OverflowEvents = 1 }, 2},
		"overflow joins":  {func(f *attFixture) { cust(f).OverflowJoins = []SlotTime{{Slot: 1, At: tStart}} }, 2},
		"join unknown": {func(f *attFixture) {
			s := closedSession("sZ1", 1, tStart, time.Minute)
			s.JoinAt, s.JoinAtMax = nil, nil
			cust(f).Sessions = append(cust(f).Sessions, s)
		}, 2},
		"unresolved marker on the gate": {func(f *attFixture) {
			f.gates[0].Connections = []ConnectionEntry{{Alias: "aliasC", Slot: 1, JoinedAt: tStart, Unresolved: true}}
		}, 2},
		"live superseded on the gate": {func(f *attFixture) { f.gates[0].LiveSuperseded = []string{"aliasC"} }, 2},
		"later epoch open": {func(f *attFixture) {
			f.room.CurrentEpoch = 2
			g := f.gates[0]
			g.Epoch, g.ClosedAt, g.State, g.Seq = 2, nil, GateOpen, 1
			f.gates = append(f.gates, g)
		}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			f := cleanFixture()
			tc.mut(f)
			f.store(e)
			a := e.mustAttendance()
			if !a.Entered || a.Final || len(a.Intervals) != tc.intervals {
				t.Fatalf("%+v", a)
			}
			for _, iv := range a.Intervals {
				if iv.SessionID == "sX9" || iv.SessionID == "sZ1" {
					t.Fatal("unattributed or join-unknown session reported:", iv)
				}
			}
		})
	}
}

// An unattributed session (a join no credential explains) is never an
// interval, also when it is the person's only session.
func TestAttendanceUnattributedExcluded(t *testing.T) {
	e := newEnv(t)
	f := cleanFixture()
	f.docs[1][0].Sessions[0].Unattributed = true
	f.docs[1][0].Anomalies = []string{AnomalyJoinUnattributed}
	f.store(e)
	a := e.mustAttendance()
	if a.Final || len(a.Intervals) != 1 || a.Intervals[0].UserID != "ment1" {
		t.Fatalf("%+v", a)
	}
}

func TestAttendanceMultiEpoch(t *testing.T) {
	e := newEnv(t)
	f := cleanFixture()
	f.room.CurrentEpoch = 2
	// Both epochs have intact locators from the same provider account, which
	// differs from the service's current configuration.
	f.gates[0].Account = "past-account"
	g := f.gates[0]
	g.Epoch, g.Seq = 2, 4
	g.Participants = slices.Clone(g.Participants)
	g.Participants[0].Alias, g.Participants[1].Alias = "aliasCX", "aliasMX"
	f.gates = append(f.gates, g)
	later := tStart.Add(2 * time.Hour)
	f.docs[2] = []ConnectionsRecord{{Epoch: 2, Alias: "aliasCX", Sessions: []SessionFact{
		closedSession("sC1", 1, later, 5*time.Minute),
		closedSession("sC3", 1, later.Add(10*time.Minute), 5*time.Minute),
	}}}
	f.store(e)
	a := e.mustAttendance()
	if !a.Final || len(a.Intervals) != 4 {
		t.Fatalf("%+v", a)
	}
	var got []string
	for _, iv := range a.Intervals {
		got = append(got, iv.SessionID)
	}
	if strings.Join(got, ",") != "sC1,sM1,sC1,sC3" || a.Intervals[2].Epoch != 2 || a.Intervals[2].UserID != "cust1" {
		t.Fatal(got, a.Intervals)
	}
	if a.Revision != 9+4+2*4 {
		t.Fatal(a.Revision)
	}
}

// Revision never decreases as evidence grows: a new event (joins/leaves)
// or a gate write raises it.
func TestAttendanceRevisionGrows(t *testing.T) {
	e := newEnv(t)
	f := cleanFixture()
	f.store(e)
	r0 := e.mustAttendance().Revision
	f.docs[1][0].Sessions[0].Leaves++ // a replayed leave delivery
	f.store(e)
	r1 := e.mustAttendance().Revision
	f.gates[0].Seq++
	f.store(e)
	r2 := e.mustAttendance().Revision
	f.docs[1][0].OverflowEvents = 1
	f.store(e)
	r3 := e.mustAttendance().Revision
	if r0 >= r1 || r1 >= r2 || r2 >= r3 {
		t.Fatal(r0, r1, r2, r3)
	}
}

func TestAttendanceFailsClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		mut   func(*attFixture)
		after func(*env)
		fault func(string, string) error
	}{
		"room read fault":        {fault: failNth("read", "rooms/commitius~sess1$", 1)},
		"gate read fault":        {fault: failNth("read", "/epochs/1$", 1)},
		"connections read fault": {fault: failNth("read", "/connections/", 1)},
		"epoch 0":                {mut: func(f *attFixture) { f.room.CurrentEpoch = 0 }},
		"beyond MaxEpochs":       {mut: func(f *attFixture) { f.room.CurrentEpoch = MaxEpochs + 1 }},
		"missing gate":           {mut: func(f *attFixture) { f.room.CurrentEpoch = 2 }},
		"gate of another epoch":  {mut: func(f *attFixture) { f.gates[0].Epoch = 3 }},
		"provider locator of another epoch": {after: func(e *env) {
			g := e.gate(1)
			e.put(LocatorKey(g.Account, g.Mode, g.RoomName), &LocatorRecord{
				Account: g.Account, Mode: g.Mode, RoomName: g.RoomName,
				Product: g.Product, SpaceID: g.SpaceID, MeetingID: g.MeetingID, Epoch: 2,
			})
		}},
		"connections of another alias": {after: func(e *env) {
			e.put(ConnectionsKey(loc, 1, "aliasC"), &ConnectionsRecord{Epoch: 1, Alias: "aliasM"})
		}},
		"connections of another epoch": {mut: func(f *attFixture) { f.docs[1][0].Epoch = 2 }},
		"participant without kind":     {mut: func(f *attFixture) { f.gates[0].Participants[0].Kind = "" }},
		"leave before join": {mut: func(f *attFixture) {
			s := &f.docs[1][0].Sessions[0]
			s.LeaveAt = tp(s.JoinAt.Add(-time.Minute))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			f := cleanFixture()
			if tc.mut != nil {
				tc.mut(f)
			}
			f.store(e)
			if tc.after != nil {
				tc.after(e)
			}
			e.db.fault = tc.fault
			a, err := e.attendance(attendanceSubject)
			t.Log(err)
			if err == nil || errors.Is(err, ErrInvalidRequest) || a.Entered || a.Final || len(a.Intervals) != 0 {
				t.Fatalf("%+v %v", a, err)
			}
		})
	}
}

// End to end through the real entry and connection feed: a customer and a
// mentor enter a 1:1 room, each connects for 45 minutes; the evidence is
// partial while the epoch is open and final once it is closed.
func TestAttendanceOneToOneThroughFeed(t *testing.T) {
	e := newEnv(t)
	sched := baseSchedule()
	sched.Kind, sched.EndsAt, sched.RosterContactIDs = c.SessionOneToOne, tStart.Add(50*time.Minute), []string{"c-cust1"}
	e.sched.Set(sched, nil)
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		if q.UserID == "ment1" {
			d.Kind = c.KindMentor
		}
		return d, nil
	})
	e.clk.Set(tStart.Add(-30 * time.Second))
	e.mustAdmit("cust1", 1)
	e.mustAdmit("ment1", 2)
	g := e.gate(1)
	alias := map[string]string{}
	for _, pe := range g.Participants {
		alias[pe.UserID] = pe.Alias
	}
	in := func(user, session string, left bool) ConnectionInput {
		x := ConnectionInput{Account: "acct1", Mode: string(p.ModeTest), RoomName: g.RoomName, ProviderUserID: alias[user] + "-1",
			SessionID: session, JoinedAt: tStart, ReceivedAt: e.clk.Now()}
		if left {
			x.Left, x.LeftAt, x.DurationKnown = true, tStart.Add(45*time.Minute), true
		}
		return x
	}
	e.clk.Set(tStart)
	e.mustApply(in("cust1", "sessCust", false))
	e.mustApply(in("ment1", "sessMent", false))
	if a := e.mustAttendance(); !a.Entered || a.Final || len(a.Intervals) != 0 || !a.OpenConnectionsKnown || len(a.OpenConnections) != 2 {
		t.Fatalf("open sessions: %+v", a)
	}
	e.clk.Set(tStart.Add(45 * time.Minute))
	e.mustApply(in("cust1", "sessCust", true))
	e.mustApply(in("ment1", "sessMent", true))
	open := e.mustAttendance()
	if open.Final || len(open.Intervals) != 2 {
		t.Fatalf("epoch open: %+v", open)
	}
	g = e.gate(1)
	g.ClosedAt, g.State, g.Seq = tp(tStart.Add(50*time.Minute)), GateClosed, g.Seq+1
	e.put(EpochKey(loc, 1), &g)
	a := e.mustAttendance()
	if !a.Final || a.Revision <= open.Revision || len(a.Intervals) != 2 {
		t.Fatalf("closed: %+v", a)
	}
	kinds := map[string]c.ParticipantKind{}
	for _, iv := range a.Intervals {
		if !iv.Start.Equal(tStart) || iv.End.Sub(iv.Start) != 45*time.Minute || iv.ContactID != "c-"+iv.UserID {
			t.Fatal(iv)
		}
		kinds[iv.UserID] = iv.Kind
	}
	if kinds["cust1"] != c.KindMember || kinds["ment1"] != c.KindMentor {
		t.Fatal(kinds)
	}
}
