# agenda4meetingus

Pure, standard-library-only agenda scheduler for the reusable group video room
(spec `reusable-group-video-room`: `REQ:meeting-experience`, ACs `shared-agenda`,
`late-join-recording-wait`; peer-groups `meeting.md`: `REQ:automated-facilitation`,
`REQ:speaking-order`, `REQ:facilitator-state-on-read`, `REQ:meeting-master-optional`,
`REQ:early-ending`, `REQ:informal-extension`; plan R3 section (b) and task F16a).

`Compute(Input) (Result, error)` is a pure function: it never reads a clock or a
database (no wall-clock call anywhere; a test greps the source), never panics,
never modifies its input, gives the same output for the same input whatever the
order of the adjustments and of the evidence, and normalises every instant to UTC.
The product supplies the plan (opening, turns, topics, closing and their durations, minimum
turn, maximum pause); no product rule such as a turn-length formula lives here.

* `error` is returned only for an invalid input (window, plan, evidence keys, `Seq`).
* An illegal adjustment is NOT an error: it is listed in `Result.Rejected` with a
  typed `Error` code and is not applied; the rest still applies.
* `Result.Timeline()` is the JSON wire shape for a thin client (below).

Rulings marked **ruling 2026-11-12/13, pending founder confirmation** are product
choices recorded so they can be reversed cheaply; they are not spec text.

## Who gets a turn (roster)

The plan's turn owners are the expected members; `Input.Expected` adds expected members
who own no plan turn (they are "late joiners" if they connect). **Only expected members
get speaking turns.** Evidence for anyone else (a mentor, an unknown ID) never creates a
turn and never fails the agenda: they are listed in `Result.Observers`. With
`Input.Voters` / `Input.MasterEligible` nil they may still vote and become master; a host
that passes them (the room endpoint does: the roster, plus whoever the product's plan
lists) restricts voting and the master seat to those ids (review MA-2): anyone else is
refused `not_voter` / `not_eligible`, and an unlisted connected participant is never in
an early end's voter set, so they cannot block it either. `Plan.LateTurnDuration` is the late joiner's turn; zero
means late joiners get no turn (valid) and are listed in `Unscheduled`. `Result.Expected`
lists every expected member with a state: `absent` (no evidence received yet), `connected`
or `left`.

## Causality, Grace and "decisions never rewritten"

Evidence is raw: `Input.Connections[participantID]`, a list of
`meetingtime4meetingus.Interval` (provider join/leave times plus `StartReceivedAt` /
`EndReceivedAt`; nil means "received at the provider time").

**Invariant:** the simulation state at an instant t depends only on adjustments with
`At <= t` and evidence with `ReceivedAt <= t`. Evidence takes effect at
`max(provider time, received time)`; every wake-up point (rescan, Grace check, master
vacancy, vote check) is derived from that instant, never from the provider time of
evidence that has not been received yet; all wake-ups that coincide at one instant are
processed (none is lost). So a reader at any time sees a past that a later reader, with
more evidence, never contradicts once it is **final**.

* **A decision takes effect when it becomes final (B + Grace) and is never backdated**
  (ruling 2026-11-12, pending founder confirmation). At a turn boundary B: if the evidence
  received so far shows the owner connected, the timeline shows the turn from B,
  `provisional` until B+Grace; if the final decision at B+Grace is that they were not
  connected at B (delayed leave evidence), the turn is replaced at B+Grace: the skipped
  record is zero length at B+Grace, the next turn starts then and the lost seconds come
  out of the remaining time (`MinTurn` and the anchored closing still apply). If the
  evidence at B shows the owner absent, the slot is `waiting` (no speaker) until B+Grace;
  if the owner's connection evidence is received within Grace the turn starts at the
  instant it was received, otherwise the skip applies at B+Grace. A timeline never shows a
  slot start earlier than it could first have been published.
* `SlotResult.Final`: created at or before Now and older than Grace; its identity and start
  never change for any later reader (property-tested over received-time prefixes, with
  pauses, coinciding wake-ups, skew and duplicates). `Provisional` (with
  `ProvisionalUntil`): created but younger than Grace. **Projected slots (not yet started)
  are never final or provisional.** The projection assumes the current speaker's start is
  confirmed.
* `Grace` defaults to 30 s (`DefaultGrace`); use a tiny positive value for "no grace".
* `Result.Version` / `timelineVersion` (F16b: a true change detector): the number of
  adjustments effective at Now, plus the evidence items received by Now, plus the distinct
  instants at or before Now at which evidence takes effect (join, leave, each aged Grace),
  plus the final slot decisions, plus the wall-clock phase boundaries passed (start, end,
  extension end), plus the state changes the simulation made on its own at or before Now (a
  slot started or ended, a late joiner appended, the master seat vacated, a pause ended by
  `MaxPause` or the closing, a waiting boundary aged Grace, an end-early pass, revert, lapse
  or approval). It never decreases as Now or the evidence prefix grows (property-tested
  including pause/resume), and two readers in a row with the same version get the same
  timeline apart from the ticking fields (`serverNow`, `effectiveNow`, `slotElapsedMs`,
  `slotRemainingMs`, `meetingElapsedMs`, `meetingRemainingMs`; property-tested,
  `TestEqualVersionMeansEqualTimeline`).
* Nil/empty evidence (or only future evidence) means nobody is connected, never "everyone
  connected"; the result has `NeedsReview` with reason `no_connection_evidence`. Reversed
  intervals are dropped and flagged `invalid_interval`.

## Model

* Window `[Start, End)`. All plan slots are queued in plan order at the start; nobody is
  "present at start". The closing slot is **anchored**: it starts at `End - closing
  duration` (call it C), or earlier only when nothing is left in the queue. Turns still
  running at C are truncated; turns still pending at C are dropped with reason `no_time`
  (ruling 2026-11-12, pending founder confirmation). Without a closing slot C is `End`.
  The closing lifts a pause (ruling, pending: the closing always runs).
* **The room never waits for an expected member who has not connected** (ruling 2026-11-13,
  pending founder confirmation): at their slot an owner who is not connected is skipped after
  Grace and moved to the end once (attempt 2, the skip is a zero-length `skipped` record,
  reason `absent`); an attempt-2 turn never blocks: it runs as soon as its owner is connected
  and at least `Plan.MinTurn` remains before C (otherwise it is dropped `no_time` at C). Every
  re-queue is a new attempt, so `(slot id, attempt)` is unique.
* **Waiting phase** (`PhaseWaiting`, no speaker) exists only while a first-attempt boundary is
  inside its Grace (`waitingReason: grace`) or when every remaining turn-owner is absent
  (`absent`) or none fits before C (`no_fit`); during it nothing blocks the closing anchored to
  the scheduled end. The result says who it waits for (`Waiting.For`) and until when
  (`Waiting.Until`: B+Grace, or C).
* **Skip-once**: a first-attempt turn whose owner is not connected at its slot start (same
  Grace) is skipped and re-queued at the end of the speaking order. "A member who is not
  connected when their turn comes is skipped and moved to the end once" (`REQ:speaking-order`).
* The agenda is computed on read; only adjustments are stored. Slot times not yet over are
  projections assuming no further adjustment and the evidence known at `Now`.
* Phases: `not_started`, `structured`, `waiting`, `informal` (plan finished or early end,
  before `End`), `extension` (`[End, End+Extension)`), `closed`.
* Adjustments apply in `(At, Seq)` order; `Seq` (>= 1) is required and unique. Adjustments
  with `At > Now` are in `NotYetEffective`. Rejections are returned in input-index order.

## Adjustment kinds and rules

| kind | rule | errors |
|---|---|---|
| `master_set` | any known participant connected at `At`, one master at a time; also allowed before `Start` | `master_already_set` |
| `master_release` | by the current master; releasing while paused resumes the clock | `not_master` |
| `pause` / `resume` | master only; slot clock stops/starts, the meeting clock does not | `already_paused`, `not_paused`, `no_current_slot` |
| `skip` | master only; current slot must be a turn or a topic | `not_a_turn`, `no_current_slot` |
| `extend` | master only; +60 s once per turn or topic | `already_extended`, `not_a_turn`, `no_current_slot` |
| `reorder` | master only; `Order` must be a permutation of the pending turn owners (topics keep their place) | `reorder_mismatch` |
| `end_early_request` / `end_early_approve` | any known, connected voter; a request needs at least Grace + 5 s (`EndEarlyMargin`) before the scheduled end | `end_early_in_progress`, `end_early_too_late`, `no_end_early_request`, `end_early_lapsed`, `already_approved`, `not_voter` |
| `end_early_decline` (F16b) | any known, connected voter who has not approved; the open request ends at once as `declined` (it can no longer be unanimous); a new request may follow | as approve |
| `done` (F16b) | only the current turn's owner; the turn is `done` (truncated, not re-queued) and the next slot starts at once; while paused the next speaker starts paused. A topic (T1): its owner, or the master when the topic has no owner or the owner is not connected | `not_speaker`, `not_master` (topic), `not_a_turn`, `no_current_slot` |

`master_set` is also refused `not_eligible` for an id outside `Input.MasterEligible` (when set).
Master changes are refused `structured_ended` once the structured part has ended (PR 79 M1,
2026-11-13, pending founder confirmation): the seat governs the structured part only.

`Result.Check(kind, by, order)` returns the refusal the next adjustment at `Now` would get
without a second `Compute` (PR 79 m5): the room derives every viewer's `allowed` flags from
one result. `TestCheckAgreesWithTrial` property-tests it against appending the adjustment and
computing again, for every kind, participant and generated state.

Common rejections: `unknown_adjustment`, `adjustment_before_start` (everything except
master changes), `adjustment_after_end` (`At >= End`), `unknown_participant`,
`not_connected`, `structured_ended`, `not_master`.

## Rulings and ambiguity decisions

1. **Early-end voters, D-155 option (a), with Grace** (decisions.md D-155: "The population
   is the members connected at each evaluation; a member who connects during the vote must
   also agree, one who disconnects drops out; the request lapses after 60 seconds; one
   request at a time"; recommended default, status R). *Ruling 2026-11-13, pending founder
   confirmation*, applying the same Grace rule as every other boundary:
   * at a check instant t a member counts as connected per the evidence received by t;
   * a disconnect drops a voter only after they have been gone for Grace (`leave + Grace <= t`),
     so a one-second blip changes nothing;
   * a newcomer whose join is received within the window must approve; the requester counts
     as approving;
   * the vote passes provisionally at t (`ApprovedAt`) when every voter at t has approved; it
     takes effect at `EffectiveAt = t + Grace` (the structured agenda ends then, never
     backdated) if, with the evidence received by then, everyone connected at t had approved;
     otherwise the request goes on until it lapses (60 s after the request; an approval at
     exactly the lapse instant is valid; a provisional pass keeps it open). If the structured
     agenda ends by plan while the request is open, or the pass would take effect at or after
     the scheduled end, the outcome is `moot` (PR 79 m3, 2026-11-13): never `lapsed`, never an
     early end (F19b must not count it, decision 10). After a lapse a new request is allowed.
     If nobody is connected the request cannot pass.
   `attendance4meetingus` applies the same rule to the same evidence and flags
   `early_end_mismatch` when its complete evidence disagrees with the agenda's voters
   (cross-package vectors in `meetingtime4meetingus/testdata/early-end-cross.json`).
2. **Master skip stays re-queue-once** (ruling 2026-11-13, pending founder confirmation): the
   first skip moves the turn to the end (reason `master`), a second master skip drops it.
3. **+60 s**: exactly 60 s once per turn. A re-queued turn gets its base duration again;
   the extension does not carry over.
4. **Absent master** (ruling 2026-11-13, pending founder confirmation): a master whose last
   connection has been gone longer than Grace loses the seat at leave+Grace (or at the
   receipt of the leave if later); a pause they held resumes at that instant; anyone
   connected may then take the seat. A reconnect within Grace keeps it.
5. **Maximum pause** (ruling 2026-11-13, pending founder confirmation): a pause held by a
   PRESENT master resumes by itself after `Plan.MaxPause` (default `DefaultMaxPause`, 5 min);
   the closing always lifts a pause.
6. **Skip while paused**: the pause stays with the meeting, not the speaker: the next
   speaker starts paused (clock at zero).
7. **Late joiners** (expected members without a plan turn, `Plan.LateTurnDuration > 0`) are
   appended after the last pending turn, in order of first join (provider time, then ID), when
   the evidence is first seen at a boundary; a joiner discovered later is appended after
   earlier ones. At the boundary where the closing starts, joiners already known are dropped
   `no_time`; joiners seen later are listed in `Unscheduled`.
8. **Elapsed/remaining**: slot values use the pausable slot clock; `slotRemaining` never
   exceeds the time left before the anchored closing; meeting values are wall-clock within
   `[Start, End)`.
9. **Reload determinism**: the output depends only on the inputs.
10. **Order freeze**: persistence, not computation; the caller freezes the plan.

Not decided here: the product's shuffle seed and turn-length formula (plan input);
attendance outcomes (`attendance4meetingus` returns facts only).

## Topics (T1)

A **topic** (`KindTopic`) is a timeboxed agenda item for products beyond CommittedMe's "opening,
one turn per person, closing" (an agenda app such as Agendum, team stand-ups): a planned
`Duration`, a `Title` and an optional `OwnerID` who presents it. `PlanSlot.Title` passes through to
`SlotResult.Title` and to the wire slot as `title` (omitted when empty, so existing timelines keep
their bytes). The slot id comes from the plan: **a product should use its own stable item id** as
the topic's slot id, so decisions, follow-ups and carry-over can be keyed by it.

Rulings 2026-11-13, pending founder confirmation:

* **A topic never waits for or skips an absent owner**: the owner presents, they are not a gate.
  There is no Grace wait, no `waiting` phase, no `absent` skip and no re-queue for a topic's owner,
  and its start never depends on the owner's evidence (property-tested). The owner is not added to
  the roster: a product lists them in `Input.Expected` (or the plan's turns) when they are expected
  members; `Speaker` is the topic's owner (or empty), connected or not.
* `skip` and `extend` (+60 s once) by the master apply to a topic as to a turn: the first master skip
  moves it to the end (attempt 2), a second one drops it (`master`).
* `done` on a topic: by its owner; by the master when the topic has no owner or the owner has been
  gone for Grace (`leave + Grace <= t`, as for the master seat; PR 80 m2: a blip or a reconnect
  within Grace keeps the topic the owner's). Otherwise `not_speaker`; a non-master on an ownerless
  topic, or on one whose owner has been gone for Grace, gets `not_master`. `Compute` and `Check`
  apply the same rule (property-tested and vector `master-done-waits-for-the-owner-gone-longer-than-grace`).
* `reorder` permutes turns only; topics keep their plan position. `Pending` (and `QueuedTurns`) list
  turns only; `Next` (wire `next`) is the first pending turn **or topic** (`kind` and `title` are set
  on the wire for a topic only).
* A topic's minimum is `min(MinTurn, its planned duration)` (PR 80 m1): a topic starts only when at
  least that much remains before the closing anchor C, so a topic shorter than `MinTurn` that fits
  whole is never dropped for `MinTurn`. A topic still running at C is truncated; one that cannot get
  its minimum does not start (the room waits, `waitingReason: no_fit`; `waitingFor` lists the
  connected owners of queued turns only, so `[]` when only topics wait) and is dropped `no_time` at
  C, as is everything still queued then. The status stays visible so a product can carry the item
  over. Turns keep `MinTurn` unchanged.
* Plans run in plan order, with one exception: an item that cannot get its minimum is passed over,
  and a later queued item that can get its own (a shorter topic) runs first (ruling 2026-11-13,
  pending founder confirmation: the remaining time is used rather than lost; vector
  `short-topic-fits-whole-under-min-turn`). A late joiner's turn and a re-queued (skipped) turn are
  placed after **every** plan turn and topic still queued, before the closing.
* A plan may have zero turns (topics only); nothing assumes a turn.

**Presence** is supplied by the caller as intervals (`Input.Connections`); sources so far: video
connection facts. Planned (not built): manual check-in, including check-in by a mentor or admin,
mapped to an open interval from the check-in time.

## Present at start and speaking order (F16b)

`PresentAtStart(connections, start, grace)` (plan R3 (b), review Astra-M4, R4 b-4): a
participant is present when some interval has its provider join at or before the start,
that join received by start + Grace, and no leave at or before the start received by start +
Grace (half-open intervals: a leave exactly at the start is absent; zero-length and reversed
intervals are ignored, as `Compute` ignores them). It depends only on evidence received by
start + Grace, so it is final from then on; before that a caller first applies
`EvidenceAt(connections, now)` (drops joins received after now, opens leaves received after
now). `SpeakingOrder(present, saved, seed)` (peer-groups REQ:speaking-order): the product's
saved order first (absent ids skipped, repeats once), then every other present member by
ascending `ShuffleKey(seed, id)` = hex SHA-256 of `"speaking-order\x00" + seed + "\x00" +
id`, seed = the session id (spec text; no stored seed). Adding or removing one member never
reorders the others. `testdata/population.json` (generator `testdata/gen_population.py`;
the speaking orders are computed by Python's hashlib, the present-at-start cases by hand)
pins both for a TypeScript mirror. The room endpoint builds the plan from them
(`../roomagenda4meetingus/README.md`).

## Timeline wire shape

`Result.Timeline()` returns the `Timeline` struct: instants are RFC 3339 UTC strings with
milliseconds (`2026-11-12T19:01:00.000Z`), `null` when absent; durations are integer
milliseconds with an `Ms` suffix; every collection is `[]`, never null. Fields a thin client
needs:

* `serverNow`, and `effectiveNow`: **while paused a client evaluates at `effectiveNow`**
  (= `pausedAt`): every projected slot time is frozen there (projected as if resumed at
  `pausedAt`) and shifts once, on resume; otherwise `effectiveNow = serverNow`.
* `timelineVersion` (counter above); `provisional`; per slot `final`, `provisional`,
  `provisionalUntil`.
* `waitingFor` (participant IDs), `waitingUntil`, `waitingReason` (`grace`, `absent`,
  `no_fit`) for "Waiting for {name}..."; `expected` (`{id, state}`) and `observers`.
* `slotRemainingMs` is consistent with truncated ends (capped at the closing anchor).
* early ends: `approvedAt` (provisional pass), `effectiveAt`, `declinedBy` / `declinedAt`.
* `scheduledEnd` (the plan's end) and `next` (`{slotId, ownerId}` of the first pending turn or
  topic, `null` when none; a topic adds `kind: "topic"` and its `title`) (PR 79 M2, T1).
* per slot `title` (T1), omitted when empty.
* `rejected[].kind` uses the client vocabulary (`WireKind`: `extend_60`,
  `early_end_propose`, `early_end_vote` with `vote` = `approve` / `decline`, other kinds
  unchanged), so request kinds, `allowed` keys and rejected kinds are one vocabulary (M2).
* `pauseEndsAt` (F16b): while paused, the latest instant the pause lasts (`pausedAt` +
  `MaxPause`, or the closing anchor when earlier); a master losing the seat may end it sooner.

`testdata/timeline-wire.json` pins the exact bytes (implementation-generated: regenerate with
`UPDATE_GOLDEN=1 go test -run TestWireFormatGolden` after a deliberate wire change);
`testdata/timeline-wire-topics.json` pins a timeline with topics (`TestWireFormatTopicsGolden`).

## Golden vectors

`testdata/vectors.json` is produced by the committed generator `testdata/gen_vectors.py`
(`go generate`, or `go test -run TestVectorsAreReproducible -update`; the test fails when the
file is stale). Inputs AND expected values in the generator are hand-computed from the rules
above, never produced by the implementation, so a TypeScript mirror can reuse the file. Input
instants are seconds from the epoch `2026-11-12T19:00:00Z`: `startSec`, `endSec`,
`extensionSec`, `graceSec`, `minTurnSec`, `maxPauseSec`, `expected`, plan (`planRef` or
`plan` with `lateTurnDurationSec`; a slot has `id`, `kind`, `durationSec`, optional `owner` and
`title`), evidence (`allConnected` + `allConnectedFromSec`, or
`connections` with `startSec`, `endSec|null`, `startRecvSec`, `endRecvSec`; an omitted
received time equals the provider time), `adjustments` (`seq` defaults to index+1),
`tzOffsetHours`. Each checkpoint evaluates the same input at `nowSec`; `expect` is
subset-compared with the DTO rendered so that every instant key `k` becomes `kSec` (seconds
from the epoch, null stays null). Extra derived keys: `currentSlot` (`id#attempt`),
`pendingIds`, and `slotsPartial` (slots matched by id and attempt).

## Property tests

`finality_test.go` uses an adversarial generator (30 s grid with many equal timestamps,
received times equal to / 30 s before / up to 720 s after provider time, leaves received
before joins, duplicate sessions, observers, random adjustments including pause/resume and
early ends, done; and topics: none, mixed into the turns or a topics-only plan, owned by nobody, a
turn owner, an observer or an unknown id) with fixed seeds: a final slot never changes for a later
reader; every final slot was shown as current at its start (no backdating); `timelineVersion`
never decreases over time or over longer evidence prefixes; projections are never final; a member
connected all along gets a turn; and (`TestCheckAgreesWithTrial`, same generator) `Check` agrees with
appending the adjustment and computing again.
`topics_test.go` adds: a topic's slots never depend on its owner's presence; with no adjustments a
topics-only plan produces slots exactly at the cumulative planned offsets until the closing anchor.
