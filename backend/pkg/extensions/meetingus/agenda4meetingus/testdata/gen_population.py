# Population vectors for agenda4meetingus (PresentAtStart, SpeakingOrder).
# Speaking-order expectations are computed HERE with Python's hashlib (an
# implementation independent of the Go code), so a TypeScript mirror can reuse
# the file. Present-at-start expectations are hand-computed from the rule in
# ../README.md ("Present at start"). Run: python3 testdata/gen_population.py testdata/population.json
import hashlib, json, sys
OUT = sys.argv[1]
def key(seed, i): return hashlib.sha256(("speaking-order\x00" + seed + "\x00" + i).encode()).hexdigest()
def order(present, saved, seed):
    out, used = [], set()
    for i in saved:
        if i in present and i not in used:
            used.add(i); out.append(i)
    rest = sorted((i for i in set(present) if i not in used), key=lambda i: key(seed, i))
    return out + rest
orders = []
def so(name, present, saved, seed):
    orders.append({"name": name, "present": present, "saved": saved, "seed": seed, "order": order(present, saved, seed)})
so("shuffle-by-session-id", ["A", "B", "C"], [], "sess-2026-11-12-1900")
so("same-members-other-session", ["A", "B", "C"], [], "sess-2026-11-19-1900")
so("one-member-more-keeps-relative-order", ["A", "B", "C", "D"], [], "sess-2026-11-12-1900")
so("saved-order-wins", ["A", "B", "C"], ["C", "A", "B"], "sess-2026-11-12-1900")
so("saved-order-filtered-and-rest-shuffled", ["A", "B", "C", "E"], ["Z", "C", "C", "A"], "sess-2026-11-12-1900")
so("nobody-present", [], ["A"], "sess-2026-11-12-1900")
so("contact-ids", ["c-anna", "c-ben", "c-dan", "c-ella"], [], "session-0001")
keys = [{"seed": "s", "id": "A", "key": key("s", "A")}, {"seed": "sess-2026-11-12-1900", "id": "c-anna", "key": key("sess-2026-11-12-1900", "c-anna")}]
# present at start: start 0, grace 30 (seconds from the vectors epoch); recv omitted = provider time
J = lambda s, e=None, **k: dict(startSec=s, endSec=e, **k)
pas = []
def pa(name, conns, present, start=0, grace=30):
    pas.append({"name": name, "startSec": start, "graceSec": grace, "connections": conns, "present": present})
pa("connected-before-start", {"A": [J(-60)]}, ["A"])
pa("join-exactly-at-start", {"A": [J(0)]}, ["A"])
pa("join-after-start-is-late", {"A": [J(1)]}, [])
pa("join-received-within-grace", {"A": [J(-5, None, startRecvSec=30)]}, ["A"])
pa("join-received-after-grace-is-late", {"A": [J(-5, None, startRecvSec=31)]}, [])
pa("left-before-start", {"A": [J(-60, -10)]}, [])
pa("left-exactly-at-start", {"A": [J(-60, 0)]}, [])
pa("left-after-start", {"A": [J(-60, 1)]}, ["A"])
pa("leave-received-after-grace-still-present", {"A": [J(-60, -10, endRecvSec=31)]}, ["A"])
pa("leave-received-within-grace", {"A": [J(-60, -10, endRecvSec=30)]}, [])
pa("rejoined-before-start", {"A": [J(-60, -30), J(-20)]}, ["A"])
pa("zero-length-and-reversed-ignored", {"A": [J(-10, -10)], "B": [J(-5, -20)]}, [])
pa("sorted-and-several", {"C": [J(-1)], "A": [J(-2)], "B": [J(5)]}, ["A", "C"])
pa("default-grace", {"A": [J(-5, None, startRecvSec=30)]}, ["A"], grace=0)
json.dump({"schema": "agenda4meetingus population vectors v1 (see ../README.md 'Present at start').",
           "epoch": "2026-11-12T19:00:00Z", "shuffleKeys": keys, "speakingOrder": orders, "presentAtStart": pas},
          open(OUT, "w"), indent=1)
