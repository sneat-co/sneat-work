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
The product supplies the plan (opening, turns, closing and their durations,
minimum turn); no product rule such as a turn-length formula lives here.

* `error` is returned only for an invalid input (window, plan, evidence keys, `Seq`).
* An illegal adjustment is NOT an error: it is listed in `Result.Rejected` with a
  typed `Error` code and is not applied; the rest still applies.
* `Result.Timeline()` is the JSON wire shape for a thin client (below).

Rulings marked **ruling 2026-11-12, pending founder confirmation** are product
choices recorded so they can be reversed cheaply; they are not spec text.

## Evidence, grace and "decisions never rewritten" (R3 B1)

The package takes raw connection evidence, `Input.Connections[participantID]`, a
list of `meetingtime4meetingus.Interval`: provider join/leave times plus
`StartReceivedAt` / `EndReceivedAt` (nil means "received at the provider time").

* A decision at a boundary B (a slot start, a waiting rescan, an adjustment) uses
  only evidence with `ReceivedAt <= min(B + Grace, Now)`. Evidence received later
  can never rewrite it, so computing at any `Now >= B + Grace` gives the same answer
  for B whatever arrives afterwards. This is property-tested (truncate the evidence
  to what was known at an instant k and compare every slot decided at or before
  k - Grace). Evidence received after `Now` is ignored.
* `Grace` defaults to 30 s (`DefaultGrace`); use a tiny positive value for "no grace".
* Connected at B = a connection with provider join <= B, received by B+Grace, and no
  leave that is both received by B+Grace and provider-timed <= B.
* **Present at start** = connected at S by that rule (the plan's turn owners in the
  plan's order). Everyone else who joins is a **late joiner**, appended in order of
  first join (provider time, then ID) when the evidence is first seen at a boundary.
  A member whose join has provider time <= S but is received after S+Grace is a late
  joiner (no error). A late joiner who owns a plan turn gets that turn's planned
  duration; others get `Plan.LateTurnDuration` (required when such a participant exists).
* **A decision takes effect when it becomes final (B + Grace) and is never backdated**
  (ruling 2026-11-12, pending founder confirmation). At a turn boundary B: if the
  evidence received so far shows the owner connected, the timeline shows the turn from B,
  `provisional` until B+Grace; if the final decision at B+Grace is that they were not
  connected at B (delayed leave evidence), the turn is replaced at B+Grace (the skipped
  record is zero length at B+Grace, the next turn starts then, the lost seconds come out
  of the remaining time, `MinTurn` and the anchored closing still apply). If the evidence
  at B shows the owner absent, the slot is `waiting` (no speaker) until B+Grace; if the
  owner's connection evidence is received within Grace the turn starts at the instant it
  was received, otherwise the skip applies at B+Grace. A timeline never shows a slot start
  earlier than it could first have been published. The projection of future slots assumes
  the current speaker's start is confirmed.
* `SlotResult.Final`: decided at or before Now and older than Grace; a final slot's
  identity and start never change in any reader's longer evidence prefix (property-tested
  over received-time prefixes). `Provisional`: decided but younger than Grace.
  `Result.Version` (`timelineVersion` on the wire) is monotonic: the highest effective
  adjustment `Seq` plus the number of final slot decisions.
* Nil/empty evidence (or only future evidence) means nobody is connected, never
  "everyone connected"; the result has `NeedsReview` with reason
  `no_connection_evidence`. Reversed intervals are dropped and flagged `invalid_interval`.

## Model

* Window `[Start, End)`. The closing slot is **anchored**: it starts at
  `End - closing duration` (call it C), or earlier only when every turn is done and
  nobody is pending (every plan owner has had a slot). Turns still running at C are
  truncated; turns still pending at C are dropped with reason `no_time`
  (ruling 2026-11-12, pending founder confirmation). Without a closing slot C is `End`.
  The pause is lifted when the closing starts (ruling, pending: the closing always runs).
* **Waiting phase** (`PhaseWaiting`, no speaker): no turn is runnable because every
  remaining owner is absent or less than `Plan.MinTurn` remains before C. Rescans
  happen at every instant the evidence could make someone connected. A remaining owner
  who connects gets their turn if at least `MinTurn` fits before C (ruling, pending).
* Skip-once: a first-attempt turn whose owner is not connected at its slot start (same
  Grace) is `skipped` (zero length, reason `absent`) and re-queued at the end of the
  speaking order (attempt 2). An attempt-2 turn is never dropped for absence at the
  instant it is re-queued: it waits (above). "A member who is not connected when their
  turn comes is skipped and moved to the end once" (`REQ:speaking-order`).
* The agenda is computed on read; only adjustments are stored ("Only adjustments ...
  are written"). Slot times not yet over are projections assuming no further
  adjustment and the evidence known at `Now`.
* Phases: `not_started`, `structured`, `waiting`, `informal` (plan finished or early end,
  before `End`), `extension` (`[End, End+Extension)`), `closed`.
* Adjustments apply in `(At, Seq)` order; `Seq` (>= 1) is required and unique, so equal
  timestamps are never ambiguous. Adjustments with `At > Now` are in `NotYetEffective`.
  Rejections are returned in input-index order with their `Seq`.

## Adjustment kinds and rules

| kind | rule | errors |
|---|---|---|
| `master_set` | any known participant connected at `At`, one master at a time; also allowed before `Start` | `master_already_set` |
| `master_release` | by the current master; releasing while paused resumes the clock | `not_master` |
| `pause` / `resume` | master only; slot clock stops/starts, the meeting clock does not | `already_paused`, `not_paused`, `no_current_slot` |
| `skip` | master only; current slot must be a turn | `not_a_turn`, `no_current_slot` |
| `extend` | master only; +60 s once per turn | `already_extended`, `not_a_turn`, `no_current_slot` |
| `reorder` | master only; `Order` must be a permutation of the pending turn owners | `reorder_mismatch` |
| `end_early_request` / `end_early_approve` | any known, connected participant | `end_early_in_progress`, `no_end_early_request`, `end_early_lapsed`, `already_approved` |

Common rejections: `unknown_adjustment`, `adjustment_before_start` (everything except
master changes), `adjustment_after_end` (`At >= End`), `unknown_participant`,
`not_connected`, `structured_ended`, `not_master`.

## Rulings and ambiguity decisions

1. **Early-end voters, D-155 option (a)** (decisions.md D-155: "The population is the
   members connected at each evaluation; a member who connects during the vote must also
   agree, one who disconnects drops out; the request lapses after 60 seconds; one request
   at a time"; recommended default, status R). Implemented: at the request, at every
   approval and at every instant the evidence changes who is connected within the 60 s
   window, the request passes if everyone connected has approved (the requester counts as
   approving); a voter who disconnects stops blocking; a newcomer must approve. It passes
   at that instant (`ApprovedAt`). An approval at exactly `request+60 s` is valid. If
   nobody is connected the request cannot pass. After a lapse a new request is allowed.
   *Ruling 2026-11-12, pending founder confirmation* (D-155 needs product-owner approval).
   `attendance4meetingus` applies the same rule to the same evidence (cross-package
   vectors in `meetingtime4meetingus/testdata/early-end-cross.json`).
2. **Master skip stays re-queue-once**: the first skip moves the turn to the end
   (reason `master`), a second master skip drops it. *Ruling, pending founder
   confirmation* (the spec does not say whether a master skip is permanent).
3. **+60 s (M1)**: exactly 60 s ("up to 60 more seconds once per turn"). A re-queued
   turn gets its base duration again; the extension does not carry over and cannot be
   given a second time (`already_extended`).
4. **Master absence (M2)**: a master whose last connection has been gone longer than
   Grace (leave at L, still gone at L+Grace, view at L+2 Grace) loses the seat at L+Grace;
   a pause held by that master resumes at that instant; anyone connected may then take
   the seat. *Ruling, pending founder confirmation.* A reconnect within Grace keeps it.
5. **Skip while paused**: the pause stays with the meeting, not the speaker: the next
   speaker starts paused (clock at zero); `PausedAt` is re-anchored to that instant.
6. **Closing, waiting and `no_time` (M3)**: see Model. *Rulings, pending founder
   confirmation*: anchor, minimum turn, the waiting phase, `no_time`, the pause lifted
   for the closing.
7. **Late joiner placement**: after the last pending turn. At the boundary where the
   closing starts, joiners already known are dropped `no_time`; joiners seen after the
   closing started are listed in `Unscheduled`. Order among joiners discovered together
   is by first join; a joiner discovered later is appended after earlier ones even if
   their first join was earlier (decisions are not rewritten).
8. **Elapsed/remaining**: slot values use the pausable slot clock (planned + extension
   minus elapsed); meeting values are wall-clock within `[Start, End)`; a pause does not
   change them. "Countdown/elapsed switching is presentation only".
9. **Reload determinism**: "a client that reloads mid-turn shows the same speaker and
   remaining seconds within 1 second": the output depends only on the inputs.
10. **Order freeze**: persistence, not computation; the caller freezes the plan.

Not decided here: the product's shuffle seed and turn-length formula (plan input);
attendance outcomes (`attendance4meetingus` returns facts only).

## Timeline wire shape (M4)

`Result.Timeline()` returns the `Timeline` struct: instants are RFC 3339 UTC strings
with milliseconds (`2026-11-12T19:01:00.000Z`), `null` when absent; durations are integer
milliseconds with an `Ms` suffix (`plannedMs`, `slotElapsedMs`, ...); `serverNow`;
`paused` and `pausedAt`; `provisional`; stable ordering (slots in start order, rejections
and `notYetEffective` by input index). While paused every projected slot time is frozen
(projected as if resumed at `pausedAt`) and shifts once, on resume, so a thin client can
run `currentStep(timeline, now)` without drift. `testdata/timeline-wire.json` pins the
exact bytes (regenerate with `UPDATE_GOLDEN=1 go test -run TestWireFormatGolden`).

## Golden vectors

`testdata/vectors.json` is generated from a reviewed script and checked against the
DTO. Input instants are seconds from the epoch `2026-11-12T19:00:00Z`: `startSec`,
`endSec`, `extensionSec`, `graceSec`, `minTurnSec`, plan (`planRef` or `plan` with
`lateTurnDurationSec`), evidence (`allConnected` + `allConnectedFromSec`, or
`connections` with `startSec`, `endSec|null`, `startRecvSec`, `endRecvSec`; an
omitted received time equals the provider time), `adjustments` (`seq` defaults to
index+1), `tzOffsetHours`. Each checkpoint evaluates the same input at `nowSec`;
`expect` is subset-compared with the DTO rendered so that every instant key `k`
(`start`, `end`, `pausedAt`, `structuredEnd`, `lapsesAt`, `approvedAt`, ...) becomes
`kSec` (seconds from the epoch, null stays null). Extra derived keys: `currentSlot`
(`id#attempt`), `pendingIds`, and `slotsPartial` (slots matched by id and attempt).
