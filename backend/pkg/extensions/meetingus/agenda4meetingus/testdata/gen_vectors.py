import json,sys
OUT=sys.argv[1]
def ms(x): return int(round(x*1000))
def sl(id,status=None,start="-",end="-",attempt=None,**kw):
    d={"id":id}
    if status: d["status"]=status
    if start!="-": d["startSec"]=start
    if end!="-": d["endSec"]=end
    if attempt: d["attempt"]=attempt
    d.update(kw); return d
def turn(id,owner,dur): return {"id":id,"kind":"turn","durationSec":dur,"owner":owner}
def op(dur): return {"id":"open","kind":"opening","durationSec":dur}
def cl(dur): return {"id":"close","kind":"closing","durationSec":dur}
P1={"slots":[op(60),turn("tA","A",255),turn("tB","B",255),turn("tC","C",255),turn("tD","D",255),cl(120)],"lateTurnDurationSec":100}
def plan3(): return {"lateTurnDurationSec":100,"slots":[op(60),turn("tA","A",200),turn("tB","B",200),turn("tC","C",200),cl(120)]}
def plan3s(): return {"lateTurnDurationSec":100,"slots":[op(60),turn("tA","A",300),turn("tB","B",300),turn("tC","C",300),cl(120)]}
def inp(plan=None,ref=None,allc=None,frm=-60,conns=None,adj=None,start=0,end=1200,ext=0,**kw):
    d={"startSec":start,"endSec":end,"extensionSec":ext}
    if ref: d["planRef"]=ref
    else: d["plan"]=plan
    if allc: d["allConnected"]=allc; d["allConnectedFromSec"]=frm
    if conns: d["connections"]=conns
    if adj: d["adjustments"]=adj
    d.update(kw)
    owners={x["owner"] for x in (P1 if ref else plan)["slots"] if x["kind"]=="turn"}
    if "expected" not in d:
        ex=sorted(({*(allc or []),*(conns or {})})-owners)
        if ex: d["expected"]=ex
    return d
def ad(kind,at,by,**kw): 
    d={"kind":kind,"atSec":at,"by":by}; d.update(kw); return d
def cp(now,**e): return {"nowSec":now,"expect":e}
J=lambda s,e=None,**k: dict(startSec=s,endSec=e,**k)
V=[]
def vec(name,input,checkpoints,covers=None):
    d={"name":name}
    if covers: d["covers"]=covers
    d["input"]=input; d["checkpoints"]=checkpoints; V.append(d)

ALL4=["A","B","C","D"]
vec("pg-agenda-turns-and-reload",inp(ref="P1",allc=ALL4,ext=600),[
 cp(0,phase="structured",currentSlot="open#1",speaker="",slotElapsedMs=0,slotRemainingMs=60000,meetingElapsedMs=0,meetingRemainingMs=1200000,paused=False,informal=False,provisional=True,needsReview=False,pendingIds=["tA","tB","tC","tD"],
    slots=[sl("open","current",0,60),sl("tA","pending",60,315),sl("tB","pending",315,570),sl("tC","pending",570,825),sl("tD","pending",825,1080),sl("close","pending",1080,1200)]),
 cp(59.5,currentSlot="open#1",slotRemainingMs=500),
 cp(60,currentSlot="tA#1",speaker="A",slotElapsedMs=0,slotRemainingMs=255000,pendingIds=["tB","tC","tD"],provisional=True),
 cp(89,provisional=True),cp(90,provisional=False),
 cp(100,currentSlot="tA#1",speaker="A",slotElapsedMs=40000,slotRemainingMs=215000,provisional=False),
 cp(100.5,currentSlot="tA#1",speaker="A",slotElapsedMs=40500,slotRemainingMs=214500),
 cp(1079,currentSlot="tD#1",speaker="D",slotRemainingMs=1000),
 cp(1080,currentSlot="close#1",speaker="",slotRemainingMs=120000,pendingIds=[]),
 cp(1199,phase="structured",informal=False,slotRemainingMs=1000,meetingRemainingMs=1000),
 cp(1200,phase="extension",informal=True,currentSlot="",structuredEndedBy="scheduled_end",structuredEndSec=1200,meetingRemainingMs=0),
 cp(1799,phase="extension",informal=True),cp(1800,phase="closed",informal=False)],
 "peer-groups pg-agenda-turns, pg-agenda-no-job (reload within 1 s), AC:shared-agenda; provisional = decision younger than Grace")
sixplan={"slots":[op(60)]+[turn("t"+c,c,70) for c in "ABCDEF"]+[cl(120)]}
vec("pg-agenda-short-session",inp(plan=sixplan,allc=list("ABCDEF")),[
 cp(130,currentSlot="tB#1",speaker="B",slotElapsedMs=0,slotRemainingMs=70000),
 cp(479,currentSlot="tF#1",slotRemainingMs=1000),cp(599,currentSlot="close#1",slotRemainingMs=1000)],
 "peer-groups pg-agenda-short-session")
# fix window 600 for short session
V[-1]["input"]["endSec"]=600
vec("pg-agenda-short-session-end",dict(V[-1]["input"]),[cp(600,phase="closed",currentSlot="")])
vec("late-joiner-appended-after-last-turn",inp(plan=plan3(),allc=list("ABC"),conns={"D":[J(240)]}),[
 cp(100,pendingIds=["tB","tC"],slots=[sl("open"),sl("tA"),sl("tB"),sl("tC"),sl("close","pending",660,780)]),
 cp(300,pendingIds=["tC","late-D"],slots=[sl("open","done",0,60),sl("tA","done",60,260),sl("tB","current",260,460),sl("tC","pending",460,660),sl("late-D","pending",660,760,late=True),sl("close","pending",760,880)]),
 cp(700,currentSlot="late-D#1",speaker="D",slotElapsedMs=40000,slotRemainingMs=60000),
 cp(1000,phase="informal",informal=True,structuredEndedBy="plan",structuredEndSec=880,currentSlot="")],
 "peer-groups pg-speaking-order-stable (late joiner last); closing starts early only when every turn is done and nobody is pending")
vec("delayed-first-read-late-evidence",inp(plan=plan3(),allc=list("ABC"),conns={"D":[J(240,None,startRecvSec=500)]}),[
 cp(300,pendingIds=["tC"],slotsPartial=[sl("close","pending",660,780)]),
 cp(520,currentSlot="tC#1",pendingIds=["late-D"],slotsPartial=[sl("tC","current",460,660),sl("late-D","pending",660,760)]),
 cp(700,currentSlot="late-D#1",slotsPartial=[sl("tC","done",460,660),sl("late-D","current",660,760),sl("close","pending",760,880)])],
 "F16a delayed first read: D joined at 240 (provider) but the join was received at 500; boundary 460 was decided without D (evidence after 460+Grace never rewrites it), boundary 660 sees D")
vec("reordered-and-duplicate-evidence",inp(plan=plan3(),allc=list("ABC"),conns={"D":[J(240,None,startRecvSec=240),J(100,150),J(240)]}),[
 cp(300,pendingIds=["tC","late-D"],slotsPartial=[sl("tB","current",260,460),sl("late-D","pending",660,760),sl("close","pending",760,880)])],
 "F16a reordered events: unsorted and duplicated evidence gives the same agenda")
vec("late-joiners-ordered-by-first-join",inp(plan=plan3(),allc=list("ABC"),conns={"D":[J(150,None,startRecvSec=200)],"E":[J(120,None,startRecvSec=200)]}),[
 cp(400,pendingIds=["tC","late-E","late-D"],slotsPartial=[sl("tC","pending",460,660),sl("late-E","pending",660,760,late=True),sl("late-D","pending",760,860,late=True),sl("close","pending",860,980)])],
 "appended in order of first join, not by ID")
vec("plan-owner-with-late-evidence-speaks-in-order",inp(ref="P1",allc=list("ABC"),conns={"D":[J(-20,None,startRecvSec=100)]},ext=600),[
 cp(400,needsReview=False,pendingIds=["tC","tD"],slotsPartial=[sl("tB","current",315,570),sl("tC","pending",570,825),sl("tD","pending",825,1080)])],
 "R3 B1 (revised): a plan owner whose join is received late is no late joiner: their turn is evaluated at their own boundary (825), when the evidence is long known")
vec("zero-connections-waiting-then-closing",inp(ref="P1",conns={},ext=600,minTurnSec=60),[
 cp(100,phase="waiting",currentSlot="",speaker="",needsReview=True,reviewReasons=["no_connection_evidence"],waitingFor=["B"],waitingReason="grace",waitingUntilSec=120,provisional=True,
    slotsPartial=[sl("open","done",0,60),sl("tA","skipped",90,90,attempt=1,skipReason="absent"),sl("close","pending",1080,1200)]),
 cp(300,phase="waiting",waitingFor=["A","B","C","D"],waitingReason="absent",waitingUntilSec=1080,provisional=False,
    expected=[{"id":"A","state":"absent"},{"id":"B","state":"absent"},{"id":"C","state":"absent"},{"id":"D","state":"absent"}],
    slotsPartial=[sl("tD","skipped",180,180,attempt=1,skipReason="absent")]),
 cp(1100,phase="structured",currentSlot="close#1",slotElapsedMs=20000,waitingFor=[],waitingUntilSec=None,slotsPartial=[sl("tA","dropped",1080,1080,attempt=2,skipReason="no_time")])],
 "R3 ruling 2026-11-13: the room never waits for an expected member who has not connected: each absent owner is skipped after Grace; the waiting phase starts when every remaining owner is absent and nothing blocks the closing anchored to the scheduled end")
vec("zero-connections-then-arrival-gets-turn",inp(ref="P1",conns={"A":[J(300)]},minTurnSec=60),[
 cp(290,phase="waiting",needsReview=True),
 cp(400,phase="structured",currentSlot="tA#2",speaker="A",slotElapsedMs=100000,slotRemainingMs=155000,needsReview=False,slotsPartial=[sl("tA","skipped",90,90,attempt=1,skipReason="absent"),sl("tA","current",300,555,attempt=2),sl("close","pending",1080,1200)]),
 cp(700,phase="waiting",currentSlot="",waitingFor=["B","C","D"],waitingReason="absent")],
 "M3: an owner who was skipped as absent and connects during the waiting phase gets the re-queued turn if the minimum turn fits")
vec("pg-facilitator-alone",inp(plan={"slots":[op(60),turn("tA","A",300),turn("tB","B",300),cl(120)]},allc=["A"],conns={"B":[]}),[
 cp(30,currentSlot="open#1",slotElapsedMs=30000),cp(100,currentSlot="tA#1",speaker="A",needsReview=False),
 cp(500,phase="waiting",currentSlot="",waitingFor=["B"],waitingReason="absent",waitingUntilSec=1080,slotsPartial=[sl("open","done",0,60),sl("tA","done",60,360),sl("tB","skipped",390,390,attempt=1,skipReason="absent"),sl("close","pending",1080,1200)]),
 cp(1100,currentSlot="close#1")],
 "peer-groups pg-facilitator-alone: opening starts at S with one member; B has not arrived so the agenda waits")
bconn=lambda extra=None:{"A":[J(-60)],"C":[J(-60)],"D":[J(240)],"B":[J(-60,100)]+(extra or [])}
vec("skip-once-absent-then-waiting-then-no-time",inp(plan=plan3s(),conns=bconn()),[
 cp(370,phase="waiting",currentSlot="",speaker="",provisional=True,slotsPartial=[sl("tA","done",60,360)]),
 cp(400,currentSlot="tC#1",slotElapsedMs=10000,slotRemainingMs=290000,pendingIds=["late-D"],slotsPartial=[sl("tB","skipped",390,390,attempt=1,skipReason="absent"),sl("tC","current",390,690),sl("late-D","pending",690,790),sl("tB","dropped",1080,1080,attempt=2,skipReason="no_time")]),
 cp(1000,phase="waiting",currentSlot="",speaker="",pendingIds=[],slotsPartial=[sl("late-D","done",690,790),sl("tB","dropped",1080,1080,attempt=2,skipReason="no_time"),sl("close","pending",1080,1200)]),
 cp(1100,phase="structured",currentSlot="close#1",slotsPartial=[sl("tB","dropped",1080,1080,attempt=2,skipReason="no_time")])],
 "M3: a re-queued turn is never dropped at the instant it was re-queued; it waits and is dropped (no_time) when the closing starts")
vec("skip-once-reconnects-before-the-turn",inp(plan=plan3s(),conns=bconn([J(500)])),[
 cp(1000,phase="structured",currentSlot="tB#2",speaker="B",slotElapsedMs=210000,slotRemainingMs=80000,slotsPartial=[sl("tB","current",790,1080,attempt=2,truncated=True),sl("close","pending",1080,1200)])],
 "re-queued turn runs when the owner is connected again")
mt=dict(minTurnSec=60)
vec("returns-during-waiting-and-fits",inp(plan=plan3s(),conns=bconn([J(900)]),**mt),[
 cp(1000,currentSlot="tB#2",speaker="B",slotElapsedMs=100000,slotRemainingMs=80000,slotsPartial=[sl("tB","current",900,1080,attempt=2,truncated=True),sl("close","pending",1080,1200)])],
 "M3: owner returns at 900; 180 s remain before the closing, minimum turn 60 s: the turn runs and is truncated at the closing")
vec("returns-during-waiting-too-late-to-fit",inp(plan=plan3s(),conns=bconn([J(1050)]),**mt),[
 cp(1100,currentSlot="close#1",slotsPartial=[sl("tB","dropped",1080,1080,attempt=2,skipReason="no_time")])],
 "M3: 30 s remain before the closing < minimum turn 60 s: dropped no_time")
vec("grace-delays-the-turn-start",inp(plan=plan3s(),conns=bconn([J(900,None,startRecvSec=950)]),**mt),[
 cp(1000,currentSlot="tB#2",slotsPartial=[sl("tB","current",950,1080,attempt=2)])],
 "join at 900 received at 950: the turn starts at 950, the instant the evidence was received; never backdated to 920")
# Grace finality: a decision takes effect when it becomes final (B+Grace) and is never backdated.
fin=lambda leave_recv: {"A":[J(-60)],"B":[J(-60,200,endRecvSec=leave_recv)],"C":[J(-60)],"D":[J(-60)]}
vec("delayed-leave-evidence-replaces-the-speaker-at-grace-without-backdating",inp(ref="P1",conns=fin(330)),[
 cp(300,currentSlot="tA#1",speaker="A"),
 cp(320,currentSlot="tB#1",speaker="B",slotElapsedMs=5000,slotRemainingMs=250000,provisional=True,slotsPartial=[sl("tB","current",315,570,provisional=True,final=False,provisionalUntilSec=345)]),
 cp(335,currentSlot="tB#1",speaker="B",provisional=True),
 cp(346,currentSlot="tC#1",speaker="C",slotElapsedMs=1000,slotRemainingMs=254000,provisional=True,pendingIds=["tD"],
    slotsPartial=[sl("tB","skipped",345,345,attempt=1,skipReason="absent"),sl("tC","current",345,600),sl("tD","pending",600,855),sl("tB","dropped",1080,1080,attempt=2,skipReason="no_time")]),
 cp(400,currentSlot="tC#1",speaker="C",provisional=False,slotsPartial=[sl("tC","current",345,600,provisional=False,final=True,provisionalUntilSec=None),sl("tD","pending",600,855,final=False)])],
 "B left at 200 but the leave was received at 330: at 315 B is announced (provisional), at 345 (B+Grace) the final decision is absent and C starts then, not at 315; B is re-queued")
vec("owner-arrives-within-grace-starts-at-receipt",inp(ref="P1",conns={"A":[J(-60)],"B":[J(-60,100),J(310,None,startRecvSec=330)],"C":[J(-60)],"D":[J(-60)]}),[
 cp(320,phase="waiting",currentSlot="",speaker="",slotsPartial=[sl("tA","done",60,315)]),
 cp(335,currentSlot="tB#1",speaker="B",slotElapsedMs=5000,slotRemainingMs=250000,provisional=True,slotsPartial=[sl("tB","current",330,585,attempt=1)])],
 "B is away at the boundary 315 (the slot waits), and the join evidence arrives at 330 within Grace: B speaks from 330, the instant it was received")
vec("observer-never-gets-a-turn",inp(ref="P1",allc=ALL4,conns={"mentor":[J(-60)]},expected=[],ext=600),[
 cp(100,observers=["mentor"],pendingIds=["tB","tC","tD"],expected=[{"id":"A","state":"connected"},{"id":"B","state":"connected"},{"id":"C","state":"connected"},{"id":"D","state":"connected"}]),
 cp(1100,currentSlot="close#1",observers=["mentor"],unscheduled=[])],
 "R3 minor: evidence for anyone outside the plan's roster never creates a turn and never fails the agenda: the mentor is an observer")
vec("pg-meeting-master-extend-and-pause",inp(ref="P1",allc=ALL4,adj=[ad("master_set",70,"B"),ad("extend",100,"B"),ad("extend",110,"B"),ad("pause",120,"B"),ad("resume",300,"B")]),[
 cp(65,master="",notYetEffective=[0,1,2,3,4],slotRemainingMs=250000),
 cp(100,master="B",currentSlot="tA#1",slotElapsedMs=40000,slotRemainingMs=275000,notYetEffective=[2,3,4],slotsPartial=[sl("tA",extended=True)]),
 cp(130,paused=True,pausedAtSec=120,slotElapsedMs=60000,slotRemainingMs=255000,rejected=[{"index":2,"err":"already_extended"}],notYetEffective=[4],
    slots=[sl("open","done",0,60),sl("tA","current",60,375),sl("tB","pending",375,630),sl("tC","pending",630,885),sl("tD","pending",885,1080,truncated=True),sl("close","pending",1080,1200)]),
 cp(200,paused=True,speaker="A",slotElapsedMs=60000,slotRemainingMs=255000,meetingElapsedMs=200000,meetingRemainingMs=1000000,slotsPartial=[sl("tA","current",60,375),sl("tB","pending",375,630)]),
 cp(310,paused=False,slotElapsedMs=70000,slotRemainingMs=245000,rejected=[{"index":2,"err":"already_extended"}],notYetEffective=[]),
 cp(1199,currentSlot="close#1",slotElapsedMs=119000,slotRemainingMs=1000,pendingIds=[],slotsPartial=[sl("tD","done",1065,1080,truncated=True)])],
 "peer-groups pg-meeting-master-extend; times are frozen while paused and shift once on resume")
vec("extension-does-not-carry-to-requeued-turn",inp(ref="P1",allc=ALL4,adj=[ad("master_set",10,"B"),ad("extend",70,"B"),ad("skip",80,"B"),ad("extend",850,"B")]),[
 cp(900,currentSlot="tA#2",slotElapsedMs=55000,slotRemainingMs=180000,rejected=[{"index":3,"err":"already_extended"}],
    slotsPartial=[sl("tA","skipped",60,80,attempt=1,extended=True,skipReason="master"),sl("tA","current",845,1080,attempt=2,extended=False,plannedMs=255000,truncated=True)])],
 "M1: the +60 s is not carried to the re-queued turn and cannot be given again")
vec("master-skip-moves-to-end-once",inp(ref="P1",allc=ALL4,adj=[ad("master_set",10,"B"),ad("skip",100,"B"),ad("skip",880,"B")]),[
 cp(120,currentSlot="tB#1",speaker="B",slotElapsedMs=20000,slotRemainingMs=235000,pendingIds=["tC","tD","tA"],notYetEffective=[2],
    slots=[sl("open","done"),sl("tA","skipped",60,100,attempt=1,skipReason="master"),sl("tB","current",100,355),sl("tC","pending",355,610),sl("tD","pending",610,865),sl("tA","pending",865,1080,attempt=2,truncated=True),sl("close","pending",1080,1200)]),
 cp(900,currentSlot="close#1",slotElapsedMs=20000,slotRemainingMs=100000,pendingIds=[],notYetEffective=[],slotsPartial=[sl("tA","dropped",865,880,attempt=2,skipReason="master"),sl("close","current",880,1000)])],
 "master skip stays re-queue-once (pending product ruling)")
vec("skip-while-paused-pause-stays-with-the-meeting",inp(ref="P1",allc=ALL4,adj=[ad("master_set",10,"B"),ad("pause",100,"B"),ad("skip",120,"B")]),[
 cp(150,paused=True,pausedAtSec=120,currentSlot="tB#1",slotElapsedMs=0,slotRemainingMs=255000,pendingIds=["tC","tD","tA"],
    slotsPartial=[sl("tA","skipped",60,120,attempt=1),sl("tB","current",120,375),sl("tA","pending",885,1080,attempt=2,truncated=True),sl("close","pending",1080,1200)])],
 "the pause stays with the meeting: the next speaker starts paused")
vec("master-reorder-pending-turns",inp(ref="P1",allc=ALL4,adj=[ad("master_set",10,"B"),ad("reorder",70,"B",order=["D","C","B"]),ad("reorder",80,"B",order=["D","C"]),ad("pause",90,"C"),ad("reorder",95,"B",order=["A","B","C"])]),[
 cp(100,currentSlot="tA#1",pendingIds=["tD","tC","tB"],rejected=[{"index":2,"err":"reorder_mismatch"},{"index":3,"err":"not_master"},{"index":4,"err":"reorder_mismatch"}],
    slots=[sl("open"),sl("tA",None,60,315),sl("tD",None,315,570),sl("tC",None,570,825),sl("tB",None,825,1080),sl("close",None,1080,1200)])])
vec("master-absent-loses-the-seat-and-the-pause-resumes",inp(ref="P1",conns={"A":[J(-60)],"C":[J(-60)],"D":[J(-60)],"B":[J(-60,150)]},adj=[ad("master_set",10,"B"),ad("pause",100,"B"),ad("resume",170,"B"),ad("master_set",200,"C")]),[
 cp(170,paused=True,master="B",pausedAtSec=100),
 cp(210,master="C",paused=False,currentSlot="tA#1",slotElapsedMs=70000,slotRemainingMs=185000,rejected=[{"index":2,"err":"not_connected"}])],
 "M2: master disconnected longer than Grace (leave 150, vacancy 180) loses the seat; the pause resumes at 180; anyone connected may take the seat")
vec("master-quick-reconnect-keeps-the-seat",inp(ref="P1",conns={"A":[J(-60)],"C":[J(-60)],"D":[J(-60)],"B":[J(-60,150),J(170)]},adj=[ad("master_set",10,"B"),ad("pause",100,"B"),ad("resume",190,"B")]),[
 cp(150,paused=True,master="B"),
 cp(200,master="B",paused=False,slotElapsedMs=50000,slotRemainingMs=205000,rejected=[])],
 "a reconnect within Grace keeps the seat")
vec("master-release-while-paused-resumes",inp(ref="P1",allc=ALL4,adj=[ad("master_set",10,"B"),ad("pause",100,"B"),ad("master_release",200,"B"),ad("master_set",210,"C")]),[
 cp(150,paused=True,master="B"),cp(300,paused=False,master="C",slotElapsedMs=140000,slotRemainingMs=115000)])
vec("pause-auto-resumes-after-max-pause",inp(ref="P1",allc=ALL4,adj=[ad("master_set",10,"B"),ad("pause",100,"B")]),[
 cp(350,paused=True,pausedAtSec=100,effectiveNowSec=100,serverNowSec=350,speaker="A",slotElapsedMs=40000,slotRemainingMs=215000),
 cp(410,paused=False,effectiveNowSec=410,speaker="A",slotElapsedMs=50000,slotRemainingMs=205000,slotsPartial=[sl("tA","current",60,615),sl("tB","pending",615,870)]),
 cp(700,currentSlot="tB#1",master="B")],
 "R3 ruling 2026-11-13: a pause held by a present master resumes by itself after MaxPause (default 5 min): pause at 100, resume at 400, the 215 s that remained run 400-615")
vec("pause-never-resumed-closing-still-runs-at-the-anchor",inp(ref="P1",allc=ALL4,ext=600,maxPauseSec=100000,adj=[ad("master_set",10,"B"),ad("pause",100,"B")]),[
 cp(200,paused=True,pausedAtSec=100,speaker="A",slotElapsedMs=40000,slotRemainingMs=215000,slotsPartial=[sl("tA","current",60,315),sl("tB","pending",315,570),sl("close","pending",1080,1200)]),
 cp(1100,phase="structured",paused=False,currentSlot="close#1",slotElapsedMs=20000,slotRemainingMs=100000,pendingIds=[],slotsPartial=[sl("tA","done",60,1080,truncated=True),sl("tB","dropped",1080,1080,skipReason="no_time"),sl("tD","dropped",1080,1080,skipReason="no_time")]),
 cp(1250,phase="extension",currentSlot="")])
c3=lambda: {"A":[J(-60)],"B":[J(-60)],"C":[J(-60)]}
vec("pg-early-end-lapses",inp(ref="P1",conns=c3(),adj=[ad("end_early_request",240,"A"),ad("end_early_approve",250,"B"),ad("end_early_approve",305,"C")]),[
 cp(245,phase="structured",earlyEnds=[{"outcome":"pending","voters":["A","B","C"],"approvals":["A"],"lapsesAtSec":300}]),
 cp(255,earlyEnds=[{"outcome":"pending","approvals":["A","B"]}],notYetEffective=[2]),
 cp(320,phase="structured",currentSlot="tB#1",earlyEnds=[{"outcome":"lapsed","approvals":["A","B"]}],rejected=[{"index":2,"err":"end_early_lapsed"}],notYetEffective=[])],
 "peer-groups pg-early-end-unanimous: C connected but silent, the request lapses")
vec("pg-early-end-approved",inp(ref="P1",conns=c3(),ext=600,adj=[ad("end_early_request",240,"A"),ad("end_early_approve",250,"B"),ad("end_early_approve",255,"D"),ad("end_early_approve",260,"C"),ad("end_early_approve",270,"C")]),[
 cp(275,phase="structured",provisional=True,earlyEnds=[{"outcome":"pending","approvedAtSec":260,"effectiveAtSec":None}]),
 cp(300,phase="informal",informal=True,structuredEndedBy="early_end",structuredEndSec=290,currentSlot="",speaker="",meetingRemainingMs=900000,
    earlyEnds=[{"outcome":"approved","approvedAtSec":260,"effectiveAtSec":290,"approvals":["A","B","C"],"voters":["A","B","C"]}],
    rejected=[{"index":2,"err":"not_connected"},{"index":4,"err":"already_approved"}],
    slots=[sl("open","done"),sl("tA","done",60,290,truncated=True),sl("tB","cut",None,None),sl("tC","cut"),sl("tD","cut"),sl("close","cut")]),
 cp(1250,phase="extension",informal=True)],
 "peer-groups pg-early-end-marks-present: absent D does not vote")
vec("early-end-sole-connected-member",inp(plan={"slots":[op(60),turn("tA","A",300),turn("tB","B",300),cl(120)]},allc=["A"],conns={"B":[]},adj=[ad("end_early_request",100,"A")]),[
 cp(110,phase="structured",provisional=True,earlyEnds=[{"outcome":"pending","approvedAtSec":100}]),
 cp(150,phase="informal",structuredEndedBy="early_end",structuredEndSec=130,earlyEnds=[{"outcome":"approved","approvedAtSec":100,"effectiveAtSec":130,"voters":["A"],"approvals":["A"]}])],
 "R3 ruling 2026-11-13: an approved early end takes effect at approval + Grace, never backdated")
vec("early-end-changing-voter-set-newcomer-must-approve",inp(ref="P1",conns={"A":[J(-60)],"B":[J(-60)],"C":[J(-60,245)],"E":[J(246)]},adj=[ad("end_early_request",240,"A"),ad("end_early_approve",250,"B"),ad("end_early_approve",255,"E")]),[
 cp(252,earlyEnds=[{"outcome":"pending","approvals":["A","B"],"voters":["A","B","C","E"]}]),
 cp(290,phase="structured",earlyEnds=[{"outcome":"pending","approvedAtSec":275}]),
 cp(310,phase="informal",structuredEndSec=305,earlyEnds=[{"outcome":"approved","approvedAtSec":275,"effectiveAtSec":305,"approvals":["A","B","E"],"voters":["A","B","E"]}],rejected=[])],
 "D-155 (a), ruling 2026-11-13: C disconnects at 245 and is dropped only after Grace (275), E connects at 246 and must approve too; the pass is at 275 and effective at 305")
vec("early-end-voter-disconnects-and-stops-blocking",inp(ref="P1",conns={"A":[J(-60)],"B":[J(-60)],"C":[J(-60,245)]},adj=[ad("end_early_request",240,"A"),ad("end_early_approve",250,"B")]),[
 cp(260,phase="structured",earlyEnds=[{"outcome":"pending","approvals":["A","B"],"voters":["A","B","C"]}]),
 cp(310,phase="informal",structuredEndSec=305,earlyEnds=[{"outcome":"approved","approvedAtSec":275,"effectiveAtSec":305,"approvals":["A","B"],"voters":["A","B"]}])],
 "a voter who disconnects stops blocking only after Grace: C left at 245, dropped at 275, effective 305")
vec("early-end-passes-when-the-last-silent-voter-leaves",inp(plan={"slots":[op(60),turn("tA","A",300),turn("tB","B",300),cl(120)]},conns={"A":[J(-60)],"B":[J(-60,250)]},adj=[ad("end_early_request",240,"A")]),[
 cp(260,earlyEnds=[{"outcome":"pending","voters":["A","B"]}],phase="structured"),
 cp(290,phase="structured",earlyEnds=[{"outcome":"pending","approvedAtSec":280}]),
 cp(320,phase="informal",structuredEndSec=310,earlyEnds=[{"outcome":"approved","approvedAtSec":280,"effectiveAtSec":310,"voters":["A"],"approvals":["A"]}])])
vec("end-early-rejections",inp(plan={"slots":[op(60)]+[turn("t"+c,c,200) for c in "ABCDE"]+[cl(140)]},conns={"A":[J(-60)],"B":[J(-60)],"C":[J(-60)],"E":[J(108)]},adj=[ad("end_early_request",100,"D"),ad("end_early_request",100,"A"),ad("end_early_request",105,"B"),ad("end_early_approve",110,"A"),ad("end_early_approve",110,"E"),ad("end_early_approve",120,"B"),ad("end_early_approve",130,"C"),ad("end_early_request",140,"A")]),[
 cp(150,phase="structured",earlyEnds=[{"outcome":"pending","approvedAtSec":130}]),
 cp(170,phase="informal",structuredEndSec=160,earlyEnds=[{"outcome":"approved","approvedAtSec":130,"effectiveAtSec":160,"voters":["A","B","C","E"],"approvals":["A","E","B","C"]}],
    rejected=[{"index":0,"err":"not_connected"},{"index":2,"err":"end_early_in_progress"},{"index":3,"err":"already_approved"},{"index":7,"err":"end_early_in_progress"}])],
 "a newcomer (E at 108) is a voter and approves; everyone connected approved at 130")
vec("adjustment-rejection-catalogue",inp(ref="P1",allc=ALL4,ext=600,adj=[ad("master_set",10,"B"),ad("master_set",20,"C"),ad("pause",30,"A"),ad("resume",40,"B"),ad("extend",50,"B"),ad("skip",55,"B"),ad("pause",70,"B"),ad("pause",80,"B"),ad("master_release",85,"A"),ad("master_set",90,"Q"),ad("end_early_approve",95,"C"),ad("dance",96,"C"),ad("pause",-100,"B"),ad("pause",1200,"B")]),[
 cp(1250,phase="extension",rejected=[{"index":1,"err":"master_already_set"},{"index":2,"err":"not_master"},{"index":3,"err":"not_paused"},{"index":4,"err":"not_a_turn"},{"index":5,"err":"not_a_turn"},{"index":7,"err":"already_paused"},{"index":8,"err":"not_master"},{"index":9,"err":"unknown_participant"},{"index":10,"err":"no_end_early_request"},{"index":11,"err":"unknown_adjustment"},{"index":12,"err":"adjustment_before_start"},{"index":13,"err":"adjustment_after_end"}])])
vec("equal-timestamps-are-ordered-by-seq",inp(ref="P1",allc=ALL4,adj=[ad("pause",100,"B",seq=2),ad("master_set",100,"B",seq=1)]),[
 cp(110,master="B",paused=True,rejected=[])],
 "m1: (At, Seq) ordering; list order is irrelevant")
vec("equal-timestamps-wrong-seq-rejects",inp(ref="P1",allc=ALL4,adj=[ad("master_set",100,"B",seq=2),ad("pause",100,"B",seq=1)]),[
 cp(110,master="B",paused=False,rejected=[{"index":1,"err":"not_master"}])])
vec("late-arrival-after-closing-has-no-turn",inp(ref="P1",allc=ALL4,ext=600,conns={"E":[J(1100)],"F":[J(1250)]}),[
 cp(1050,unscheduled=[]),
 cp(1300,phase="extension",unscheduled=["E","F"],slots=[sl("open"),sl("tA"),sl("tB"),sl("tC"),sl("tD"),sl("close")])])
vec("plan-shorter-than-window-then-informal",inp(plan={"slots":[op(60),turn("tA","A",60),cl(60)]},allc=["A"],ext=600),[
 cp(179,phase="structured",informal=False),
 cp(300,phase="informal",informal=True,structuredEndedBy="plan",structuredEndSec=180,meetingRemainingMs=900000),
 cp(1200,phase="extension",informal=True),cp(1800,phase="closed")])
vec("before-start-only-master-adjustments",inp(ref="P1",allc=ALL4,frm=-200,adj=[ad("master_set",-60,"B"),ad("pause",-10,"B")]),[
 cp(-100,phase="not_started",currentSlot="",meetingElapsedMs=0,meetingRemainingMs=1200000,master="",notYetEffective=[0,1],needsReview=False,pendingIds=["tA","tB","tC","tD"],
    slotsPartial=[sl("open","pending",0,60),sl("tA","pending",60,315)]),
 cp(-30,master="B",notYetEffective=[1],rejected=[]),
 cp(-5,rejected=[{"index":1,"err":"adjustment_before_start"}])])
vec("blip-by-the-last-speaker-is-not-a-permanent-skip",inp(ref="P1",conns={"A":[J(-60)],"B":[J(-60)],"C":[J(-60)],"D":[J(-60,800),J(830)]}),[
 cp(827,phase="waiting",currentSlot="",speaker=""),
 cp(900,currentSlot="tD#1",speaker="D",slotElapsedMs=70000,slotRemainingMs=180000,slotsPartial=[sl("tD","current",830,1080,attempt=1,truncated=True),sl("close","pending",1080,1200)])],
 "owner arriving within Grace: D has dropped out at 800 and is back at 830; at the boundary 825 the slot waits, then D speaks from 830 (the instant the evidence was received), no skip")
vec("input-in-another-time-zone-is-the-same-agenda",inp(ref="P1",allc=ALL4,tzOffsetHours=3),[cp(100,currentSlot="tA#1")],"M4: instants are normalised to UTC")
# F16b (ruling 2026-11-13, pending founder confirmation; review MA-2): voters and the master seat restricted to listed ids
OBS={"A":[J(-60)],"B":[J(-60)],"C":[J(-60)],"D":[J(-60)],"M":[J(-60)]}
vec("observer-never-votes-or-holds-master",inp(ref="P1",conns=OBS,expected=[],voters=ALL4,masterEligible=ALL4,adj=[ad("master_set",10,"M"),ad("end_early_request",100,"M"),ad("end_early_request",110,"A"),ad("end_early_approve",115,"B"),ad("end_early_approve",116,"C"),ad("end_early_approve",117,"D"),ad("end_early_approve",118,"M")]),[
 cp(150,phase="informal",master="",observers=["M"],structuredEndSec=147,structuredEndedBy="early_end",
    earlyEnds=[{"outcome":"approved","requestedBy":"A","approvedAtSec":117,"effectiveAtSec":147,"voters":["A","B","C","D"],"approvals":["A","B","C","D"]}],
    rejected=[{"index":0,"err":"not_eligible"},{"index":1,"err":"not_voter"},{"index":6,"err":"not_voter"}])],
 "MA-2: M (an observer, e.g. a mentor) is connected but not listed: no master seat, no vote, and does not block the unanimous early end of A-D (pass 117, effective 147)")
vec("listed-observer-may-take-the-master-seat",inp(ref="P1",conns=OBS,expected=[],masterEligible=["A","M"],adj=[ad("master_set",10,"M"),ad("pause",70,"M")]),[
 cp(80,master="M",paused=True,pausedAtSec=70,pauseEndsAtSec=370,currentSlot="tA#1",rejected=[]),
 cp(400,paused=False,pauseEndsAtSec=None)],
 "the plan lists M as master-eligible; the pause (70) can last until 70 + MaxPause (5 min) = 370")
vec("pause-ends-at-the-closing-anchor",inp(ref="P1",allc=ALL4,adj=[ad("master_set",10,"B"),ad("pause",1000,"B")]),[
 cp(1010,paused=True,pausedAtSec=1000,pauseEndsAtSec=1080),cp(1081,paused=False,currentSlot="close#1")],
 "the closing (anchored at 1080) lifts a pause, so it ends at 1080 rather than 1000 + 300")
vec("speaker-done-ends-own-turn",inp(ref="P1",allc=ALL4,adj=[ad("done",30,"A"),ad("done",100,"B"),ad("done",100,"A")]),[
 cp(110,currentSlot="tB#1",speaker="B",slotsPartial=[sl("tA","done",60,100,truncated=True),sl("tB","current",100,355)],
    rejected=[{"index":0,"err":"not_a_turn"},{"index":1,"err":"not_speaker"}])],
 "only the current speaker can say done; the turn is done (not re-queued) and the next one starts at once")
vec("decline-ends-the-request",inp(ref="P1",allc=ALL4,adj=[ad("end_early_request",100,"A"),ad("end_early_approve",105,"B"),ad("end_early_decline",110,"C"),ad("end_early_approve",112,"D"),ad("end_early_request",120,"B")]),[
 cp(125,phase="structured",earlyEnds=[{"outcome":"declined","declinedBy":"C","declinedAtSec":110,"approvals":["A","B"]},{"outcome":"pending","requestedBy":"B","approvals":["B"]}],
    rejected=[{"index":3,"err":"no_end_early_request"}])],
 "a decline ends the request at once (it can no longer be unanimous); a new request may follow")
# ---- T1 (2026-11-13): topics (KindTopic: a timeboxed item, optional owner, title) -----------------
# Rulings pending founder confirmation: a topic never waits for or skips an absent owner; skip / extend
# (once) by the master as for turns; done by the owner, or by the master when the topic has no owner
# or the owner is not connected; MinTurn / no_time as for turns; pending = turns only, next = turns and
# topics; late joiners and re-queued turns go after every plan turn and topic.
def topic(id,dur,owner=None,title=None):
    d={"id":id,"kind":"topic","durationSec":dur}
    if owner: d["owner"]=owner
    if title: d["title"]=title
    return d
def nx(id,owner="",title=None,kind="topic"):
    d={"slotId":id,"ownerId":owner}
    if kind: d["kind"]=kind
    if title: d["title"]=title
    return d
TP=lambda: {"slots":[op(60),topic("k1",300,"M","Budget"),topic("k2",240,None,"Hiring"),topic("k3",200,"N","AOB"),cl(120)]}
vec("topics-only-plan-runs-at-cumulative-offsets",inp(plan=TP(),allc=["M","N","P"],expected=[]),[
 cp(0,phase="structured",currentSlot="open#1",pendingIds=[],next=nx("k1","M","Budget"),observers=["M","N","P"],
    slots=[sl("open","current",0,60),sl("k1","pending",60,360,kind="topic",title="Budget",ownerId="M"),sl("k2","pending",360,600,kind="topic",title="Hiring",ownerId=""),
           sl("k3","pending",600,800,kind="topic",title="AOB"),sl("close","pending",800,920)]),
 cp(100,currentSlot="k1#1",speaker="M",slotElapsedMs=40000,slotRemainingMs=260000,provisional=False,pendingIds=[],next=nx("k2","","Hiring")),
 cp(700,currentSlot="k3#1",speaker="N",slotElapsedMs=100000,slotRemainingMs=100000,next=None),
 cp(850,currentSlot="close#1",speaker="",next=None),
 cp(1000,phase="informal",currentSlot="",structuredEndedBy="plan",structuredEndSec=920,next=None,
    slots=[sl("open","done",0,60),sl("k1","done",60,360),sl("k2","done",360,600),sl("k3","done",600,800),sl("close","done",800,920)])],
 "T1: a plan with zero turns; topics start exactly at the cumulative planned offsets; the closing starts early when nothing is left; pending lists turns only, next lists topics")
MX=lambda: {"slots":[op(60),turn("tA","A",200),topic("k1",150,"A","Roadmap"),turn("tB","B",200),topic("k2",100,None,"Wrap"),cl(120)]}
vec("mixed-turns-and-topics-run-in-plan-order",inp(plan=MX(),allc=["A","B"]),[
 cp(100,currentSlot="tA#1",speaker="A",pendingIds=["tB"],next=nx("k1","A","Roadmap"),
    slots=[sl("open","done",0,60),sl("tA","current",60,260),sl("k1","pending",260,410,kind="topic"),sl("tB","pending",410,610),sl("k2","pending",610,710,kind="topic"),sl("close","pending",710,830)]),
 cp(300,currentSlot="k1#1",speaker="A",pendingIds=["tB"],next={"slotId":"tB","ownerId":"B"}),
 cp(650,currentSlot="k2#1",speaker="",pendingIds=[],next=None),
 cp(750,currentSlot="close#1")],
 "T1: mixed plans run strictly in plan order")
vec("reorder-permutes-turns-and-keeps-topics-in-place",inp(plan={"slots":[op(60),turn("tA","A",100),turn("tB","B",100),topic("k1",100,None,"Mid"),turn("tC","C",100),cl(120)]},allc=["A","B","C"],
     adj=[ad("master_set",10,"B"),ad("reorder",70,"B",order=["C","B"]),ad("reorder",80,"B",order=["C","B","k1"])]),[
 cp(100,currentSlot="tA#1",pendingIds=["tC","tB"],next={"slotId":"tC","ownerId":"C"},rejected=[{"index":2,"err":"reorder_mismatch"}],
    slots=[sl("open"),sl("tA",None,60,160),sl("tC",None,160,260),sl("k1",None,260,360),sl("tB",None,360,460),sl("close",None,460,580)])],
 "T1: reorder is a permutation of the pending turn owners only; the topic keeps its plan position")
vec("topic-owner-absent-runs-anyway",inp(plan={"slots":[op(60),topic("k1",300,"M","Budget"),topic("k2",300,"N","Ops"),cl(120)]},conns={"N":[J(-60,300,endRecvSec=370)]},expected=["M","N"]),[
 cp(60,phase="structured",currentSlot="k1#1",speaker="M",waitingFor=[],waitingReason="",provisional=True,
    expected=[{"id":"M","state":"absent"},{"id":"N","state":"connected"}],slotsPartial=[sl("k1","current",60,360,provisional=True,provisionalUntilSec=90)]),
 cp(100,currentSlot="k1#1",slotElapsedMs=40000,slotRemainingMs=260000,provisional=False,slotsPartial=[sl("k1","current",60,360,final=True)]),
 cp(395,currentSlot="k2#1",speaker="N",expected=[{"id":"M","state":"absent"},{"id":"N","state":"left"}],slotsPartial=[sl("k1","done",60,360,truncated=False),sl("k2","current",360,660,attempt=1)]),
 cp(420,currentSlot="k2#1",speaker="N",slotElapsedMs=60000,provisional=False,slotsPartial=[sl("k2","current",360,660,final=True,skipReason="")]),
 cp(700,currentSlot="close#1",slotsPartial=[sl("k2","done",360,660),sl("close","current",660,780)])],
 "T1 ruling: the owner presents, they are not a gate: M never connected; N left at 300 and the leave is received at 370, within Grace of the boundary 360 (a turn would be replaced at 390); neither topic waits, skips or is replaced")
vec("topics-run-without-any-evidence",inp(plan={"slots":[op(60),topic("k1",300,"M"),cl(120)]},conns={}),[
 cp(100,phase="structured",currentSlot="k1#1",speaker="M",needsReview=True,reviewReasons=["no_connection_evidence"],next=None)],
 "T1: nobody connected never blocks a topic (the evidence is still flagged for review)")
vec("master-extends-a-topic-once",inp(plan={"slots":[op(60),topic("k1",300,"M","Budget"),topic("k2",200),cl(120)]},allc=["M","N"],expected=[],
     adj=[ad("master_set",10,"N"),ad("extend",100,"N"),ad("extend",110,"N"),ad("extend",115,"M")]),[
 cp(120,currentSlot="k1#1",slotElapsedMs=60000,slotRemainingMs=300000,rejected=[{"index":2,"err":"already_extended"},{"index":3,"err":"not_master"}],
    slots=[sl("open","done",0,60),sl("k1","current",60,420,extended=True,plannedMs=300000),sl("k2","pending",420,620,extended=False),sl("close","pending",620,740)])],
 "T1: extend_60 once per topic by the master")
vec("master-skips-a-topic-to-the-end-once",inp(plan={"slots":[op(60),topic("k1",200,"M","A1"),topic("k2",200,None,"A2"),cl(120)]},allc=["M","N"],expected=[],
     adj=[ad("master_set",10,"N"),ad("skip",100,"N"),ad("skip",350,"N")]),[
 cp(120,currentSlot="k2#1",pendingIds=[],next=nx("k1","M","A1"),notYetEffective=[2],
    slots=[sl("open","done",0,60),sl("k1","skipped",60,100,attempt=1,skipReason="master"),sl("k2","current",100,300),sl("k1","pending",300,500,attempt=2,title="A1"),sl("close","pending",500,620)]),
 cp(400,currentSlot="close#1",next=None,slotsPartial=[sl("k1","dropped",300,350,attempt=2,skipReason="master"),sl("close","current",350,470)])],
 "T1: a master skip moves the topic to the end once (attempt 2); a second skip drops it")
vec("topic-owner-done",inp(plan={"slots":[op(60),topic("k1",300,"M"),topic("k2",300,"N"),cl(120)]},allc=["M","N","P"],expected=[],
     adj=[ad("done",100,"N"),ad("done",120,"M"),ad("master_set",130,"P"),ad("done",140,"P")]),[
 cp(150,currentSlot="k2#1",speaker="N",rejected=[{"index":0,"err":"not_speaker"},{"index":3,"err":"not_speaker"}],
    slotsPartial=[sl("k1","done",60,120,truncated=True),sl("k2","current",120,420),sl("close","pending",420,540)])],
 "T1: a connected owner closes their own topic; nobody else may, not even the master")
vec("master-done-on-ownerless-or-absent-owner-topic",inp(plan={"slots":[op(60),topic("k1",300,None,"Ops"),topic("k2",300,"M","Budget"),topic("k3",200),cl(120)]},
     conns={"P":[J(-60)],"Q":[J(-60)],"M":[J(-60,150)]},expected=[],
     adj=[ad("done",100,"Q"),ad("master_set",110,"P"),ad("done",120,"P"),ad("done",200,"Q"),ad("done",210,"P")]),[
 cp(220,currentSlot="k3#1",speaker="",rejected=[{"index":0,"err":"not_master"},{"index":3,"err":"not_master"}],
    slotsPartial=[sl("k1","done",60,120,truncated=True),sl("k2","done",120,210,truncated=True),sl("k3","current",210,410),sl("close","pending",410,530)])],
 "T1: a topic without an owner, or whose owner is not connected (M left at 150), is closed by the master only")
vec("topic-truncated-at-the-closing-and-next-dropped-no-time",inp(plan={"slots":[op(60),topic("k1",600),topic("k2",450),topic("k3",300,None,"Carry"),cl(120)]},allc=["M"],expected=[]),[
 cp(1000,currentSlot="k2#1",slotElapsedMs=340000,slotRemainingMs=80000,next=None,
    slotsPartial=[sl("k2","current",660,1080,truncated=True),sl("k3","dropped",1080,1080,skipReason="no_time",title="Carry")]),
 cp(1100,currentSlot="close#1",slotsPartial=[sl("k2","done",660,1080,truncated=True),sl("k3","dropped",1080,1080,skipReason="no_time"),sl("close","current",1080,1200)])],
 "T1: a running topic is truncated at the closing anchor; a pending one is dropped no_time (a product can carry it over)")
vec("topic-without-min-turn-waits-no-fit-then-dropped",inp(plan={"slots":[op(60),topic("k1",600),topic("k2",400),topic("k3",300,None,"Carry"),cl(120)]},allc=["M"],expected=[],minTurnSec=60),[
 cp(1070,phase="waiting",currentSlot="",waitingReason="no_fit",waitingFor=[],waitingUntilSec=1080,next=None,
    slotsPartial=[sl("k2","done",660,1060,truncated=False),sl("k3","dropped",1080,1080,skipReason="no_time"),sl("close","pending",1080,1200)]),
 cp(1100,currentSlot="close#1",slotsPartial=[sl("k3","dropped",1080,1080,skipReason="no_time")])],
 "T1: 20 s remain before the closing < MinTurn 60 s: the topic does not start, the room waits (no_fit, for nobody) and drops it no_time at the anchor")
vec("late-joiner-after-all-turns-and-topics",inp(plan={"lateTurnDurationSec":100,"slots":[op(60),turn("tA","A",200),turn("tB","B",100),topic("k1",100,None,"Item"),topic("k2",100),cl(120)]},allc=["A","B"],conns={"D":[J(100)]}),[
 cp(300,currentSlot="tB#1",pendingIds=["late-D"],next=nx("k1","","Item"),
    slots=[sl("open","done",0,60),sl("tA","done",60,260),sl("tB","current",260,360),sl("k1","pending",360,460),sl("k2","pending",460,560),sl("late-D","pending",560,660,late=True),sl("close","pending",660,780)]),
 cp(600,currentSlot="late-D#1",speaker="D",next=None)],
 "T1: D joins at 100 and is discovered at the boundary 260 while tB, k1 and k2 are queued; the late turn is placed after every plan turn and topic, before the closing")
vec("requeued-turn-goes-after-the-topics",inp(plan={"slots":[op(60),turn("tA","A",100),turn("tB","B",100),topic("k1",100,None,"Item"),cl(120)]},allc=["A","B","C"],adj=[ad("master_set",10,"C"),ad("skip",70,"C")]),[
 cp(100,currentSlot="tB#1",pendingIds=["tA"],next=nx("k1","","Item"),
    slots=[sl("open","done",0,60),sl("tA","skipped",60,70,attempt=1,skipReason="master"),sl("tB","current",70,170),sl("k1","pending",170,270),sl("tA","pending",270,370,attempt=2),sl("close","pending",370,490)])],
 "T1: skip-once moves the turn to the end of the speaking order, after the topics still queued (strict plan order otherwise)")
PZ=lambda adj: inp(plan={"slots":[op(60),topic("k1",200,"M"),topic("k2",200,"N"),cl(120)]},allc=["M","N","P"],expected=[],adj=adj)
vec("pause-across-a-topic-boundary",PZ([ad("master_set",10,"P"),ad("pause",200,"P"),ad("resume",300,"P")]),[
 cp(250,paused=True,pausedAtSec=200,effectiveNowSec=200,currentSlot="k1#1",slotElapsedMs=140000,slotRemainingMs=60000,
    slotsPartial=[sl("k1","current",60,260),sl("k2","pending",260,460),sl("close","pending",460,580)]),
 cp(280,paused=True,currentSlot="k1#1",slotsPartial=[sl("k1","current",60,260),sl("k2","pending",260,460)]),
 cp(310,paused=False,currentSlot="k1#1",slotElapsedMs=150000,slotRemainingMs=50000,slotsPartial=[sl("k1","current",60,360),sl("k2","pending",360,560),sl("close","pending",560,680)]),
 cp(400,currentSlot="k2#1",speaker="N",slotsPartial=[sl("k1","done",60,360)])],
 "T1: the planned boundary 260 passes while paused; projections stay frozen and shift once on resume (300): k1 ends 360")
vec("done-while-paused-next-topic-starts-paused",PZ([ad("master_set",10,"P"),ad("pause",100,"P"),ad("done",120,"M")]),[
 cp(150,paused=True,pausedAtSec=120,currentSlot="k2#1",speaker="N",slotElapsedMs=0,slotRemainingMs=200000,
    slotsPartial=[sl("k1","done",60,120,truncated=True),sl("k2","current",120,320)])],
 "T1: the pause stays with the meeting: the next topic starts paused")
# ---- PR 80 minors (2026-11-13) ------------------------------------------------------------------
vec("short-topic-fits-whole-under-min-turn",inp(plan={"slots":[op(60),topic("k1",975,None,"Main"),turn("tB","B",30),topic("k2",300,None,"Long"),topic("k3",30,None,"Short"),cl(120)]},
     allc=["B"],expected=[],minTurnSec=90),[
 cp(1050,currentSlot="k3#1",speaker="",slotElapsedMs=15000,slotRemainingMs=15000,
    slotsPartial=[sl("k1","done",60,1035,truncated=False),sl("k3","current",1035,1065,truncated=False)]),
 cp(1070,phase="waiting",currentSlot="",waitingReason="no_fit",waitingFor=["B"],waitingUntilSec=1080,
    slotsPartial=[sl("k3","done",1035,1065),sl("tB","dropped",1080,1080,skipReason="no_time"),sl("k2","dropped",1080,1080,skipReason="no_time")]),
 cp(1100,currentSlot="close#1",slotsPartial=[sl("close","current",1080,1200)])],
 "PR 80 m1: a topic needs min(MinTurn, its planned duration) before C: at 1035, 45 s remain; the 30 s topic k3 runs whole, while the 30 s turn tB still needs MinTurn 90 s and the 300 s topic k2 needs 90 s: both wait (no_fit) and are dropped no_time at C; a later item that fits uses the time an earlier one cannot")
vec("master-done-waits-for-the-owner-gone-longer-than-grace",inp(plan={"slots":[op(60),topic("k1",300,"M","Budget"),topic("k2",200),cl(120)]},
     conns={"P":[J(-60)],"M":[J(-60,100)]},expected=[],
     adj=[ad("master_set",10,"P"),ad("done",115,"P"),ad("done",140,"P")]),[
 cp(150,currentSlot="k2#1",speaker="",rejected=[{"index":1,"err":"not_speaker"}],
    slotsPartial=[sl("k1","done",60,140,truncated=True),sl("k2","current",140,340),sl("close","pending",340,460)])],
 "PR 80 m2: M left at 100; at 115 (gone 15 s, within Grace 30 s) the topic is still M's: the master's done is not_speaker; at 140 (gone 40 s) the master closes it")
json.dump({"schema":"agenda4meetingus golden vectors v2 (see ../README.md 'Golden vectors').","epoch":"2026-11-12T19:00:00Z","plans":{"P1":P1},"vectors":V},open(OUT,"w"),indent=1)
