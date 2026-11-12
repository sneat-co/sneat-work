# agenda4meetingus

Pure, standard-library-only agenda scheduler for the reusable group video room
(spec `reusable-group-video-room`: `REQ:meeting-experience`, ACs `shared-agenda`,
`late-join-recording-wait`; peer-groups `meeting.md`: `REQ:automated-facilitation`,
`REQ:speaking-order`, `REQ:facilitator-state-on-read`, `REQ:meeting-master-optional`,
`REQ:early-ending`, `REQ:informal-extension`).

`Compute(Input) (Result, error)` is a pure function: it never reads a clock or a
database (there is no wall-clock call anywhere; a test greps the source), never
panics, and gives the same output for the same input. The product supplies the
plan (opening, turns, closing and their durations); no product rule such as a
turn-length formula lives here.

* `error` is returned only for an invalid input (window, plan, population).
* An illegal adjustment is NOT an error: it is listed in `Result.Rejected` with a
  typed `Error` code and is not applied; the rest of the list still applies.

## Model

* Window `[Start, End)`. The agenda never runs past `End`: a slot running at `End`
  is `Truncated`, slots that never start are `cut`.
* Plan slots run in order from `Start`. Slot kinds `opening`/`closing` are
  convention; only kind `turn` can be skipped, extended or reordered.
* The agenda is computed on read from (window, plan, population, adjustments,
  presence, now) by one function. Only adjustments are stored (spec: "Only
  adjustments (meeting-master actions, early end) are written").
* Slot times of slots not yet over are projections assuming no further adjustment.
  A paused current slot is projected as if resumed at `Now`.
* Adjustments are sorted by `At` (stable; ties keep list order, arrivals first) and
  applied up to `Now`. Adjustments with `At > Now` are reported in `NotYetEffective`
  and change nothing. Rejections are returned in input-index order.
* Phases: `not_started`, `structured`, `informal` (plan finished or early end, before
  `End`), `extension` (`[End, End+Extension)`), `closed`. `Informal` is true in
  `informal` and `extension`. Empty-room/rejoin rules of the extension are room
  lifecycle, not agenda, and are out of scope.

## Population and presence

`Population.AtStart` is the product's order. `Population.Late` are arrivals with
join instants (must be after `Start`). `Input.Presence` (optional) gives connection
intervals; nil means unknown and everyone counts as connected (no automatic skip and
no `not_connected`).

## Adjustment kinds and rules

| kind | rule | errors |
|---|---|---|
| `master_set` | any known, connected participant, one master at a time; also allowed before `Start` | `master_already_set` |
| `master_release` | by the current master; releasing while paused resumes the clock | `not_master` |
| `pause` / `resume` | master only; the slot clock stops/starts, the meeting clock does not | `already_paused`, `not_paused` |
| `skip` | master only; current slot must be a turn; skip-once (below) | `not_a_turn` |
| `extend` | master only; current slot must be a turn; +60 s (`ExtensionDuration`) once per turn | `already_extended`, `not_a_turn` |
| `reorder` | master only; `Order` must be a permutation of the pending turn owners | `reorder_mismatch` |
| `end_early_request` / `end_early_approve` | any known, connected participant; unanimity of the electorate, 60 s lapse | `end_early_in_progress`, `no_end_early_request`, `end_early_lapsed`, `not_in_electorate`, `already_approved` |

Common rejections: `unknown_adjustment`, `adjustment_before_start` (everything except
master changes), `adjustment_after_end` (`At >= End`), `unknown_participant`,
`not_connected`, `structured_ended` (pause/resume/skip/extend/reorder/early-end after the structured
agenda ended), `not_master`.

## Ambiguity decisions

Each decision quotes the spec sentence it relies on.

1. **Skip-once.** "A member who is not connected when their turn comes is skipped and
   moved to the end once." (`REQ:speaking-order`). Implemented: at a turn's start
   instant, if presence is known and the owner is not connected, the turn is
   `skipped` (zero length, reason `absent`) and a second instance (attempt 2) is
   appended at the end of the speaking order (after the last pending turn, before
   the closing). If the owner is absent again, attempt 2 is `dropped`. Presence is
   only evaluated for instants `<= Now`; later projected turns assume connected.
2. **Master skip uses the same once-only rule.** "The meeting master may ... skip the
   current speaker" (`REQ:meeting-master-optional`) does not say whether it is
   permanent. Decision: identical to 1 (first skip moves to the end, reason `master`,
   second drops). A re-queued turn gets its full planned duration again and keeps its
   `extended` flag, so +60 s cannot be given twice to one turn.
3. **"+60 s" is exactly 60 s.** "give the current speaker up to 60 more seconds once
   per turn". Decision: a fixed 60 s; "up to" is not modelled (there is no amount
   parameter).
4. **Late arrival placement.** "A member who joins later is appended." Decision: the
   turn (`id` = `"late-"+ID`, duration `Plan.LateTurnDuration`) is inserted after the
   last pending turn and before the first pending closing slot. If the closing has
   started, or the structured agenda is over, the arrival gets no turn and is listed
   in `Unscheduled`. At a slot boundary the new slot has already begun (an arrival at
   the exact instant the closing starts is too late). Late arrivals are ordered by
   `At` then input order.
5. **Late turn duration is a plan input**, not derived: `Plan.LateTurnDuration` is
   required (> 0) when anyone arrives late (`late_turn_duration_required`). The spec
   formula is explicitly the product's (`REQ:automated-facilitation`).
6. **Early-end electorate.** "every member connected at that moment approves an early-end
   request in the room; absent members do not vote. The request lapses after 60 seconds
   and its population follows D-155." D-155 is not in the spec set read. Decision: the
   electorate is fixed at the request instant: known participants connected then (all
   known participants when presence is unknown). The requester counts as approving. The
   structured agenda ends at the instant of the last approval. Approval at exactly
   `request+60 s` is valid; later is `end_early_lapsed`. After a lapse a new request is
   allowed. If the electorate is only the requester, the request approves at once.
7. **Who may act.** "Any connected member MAY volunteer as meeting master". Master
   changes need a known participant connected at `At` (when presence is known). Master
   volunteering is allowed before `Start` (the room opens at T-5); no other adjustment is.
8. **Master released or absent while paused.** Not specified. Decision: releasing
   resumes the clock; a master who vanishes while paused leaves the clock paused until
   `End`, which still ends the agenda ("The agenda never runs past the scheduled end").
   Product policy for stuck pauses is out of scope.
9. **Elapsed/remaining.** Slot values use the pausable slot clock (planned + extension
   minus elapsed); meeting values are wall-clock within `[Start, End)` and are not
   affected by a pause. "Countdown/elapsed switching is presentation only"; the result
   carries both, so switching needs no computation change and no write.
10. **Reload determinism.** "a client that reloads mid-turn shows the same speaker and
    remaining seconds within 1 second": the output depends only on inputs; the same
    inputs with `Now` 0.1 s later give the same slot except across a boundary
    (tested).
11. **Order freeze.** The plan task mentions an order freeze written by the first
    agenda read after start. That is persistence, not computation: the caller freezes
    `Population.AtStart` and plan; this package only consumes them.
12. **Early end versus attendance.** The agenda reports the early-end record
    (electorate, approvals, approval instant); attendance consequences are the
    `attendance4meetingus` package's input and the product's decision.

Ambiguities not resolved from the spec (decided above, need confirmation):
D-155 electorate population (6), whether master skip is permanent (2), "up to 60 s" (3),
stuck-pause policy (8).

## Golden vectors

`testdata/vectors.json` (schema string at its top). Instants are seconds relative to
the epoch `2026-11-12T19:00:00Z`; a vector has one `input` (plans may be shared via
`planRef`) and `checkpoints` evaluating the same input at `nowSec`. Each checkpoint's
`expect` is subset-compared with this output rendering (the TypeScript mirror must
produce the same keys):

`phase`, `currentSlot` (`"id#attempt"` or `""`), `speaker`, `slotElapsedSec`,
`slotRemainingSec`, `meetingElapsedSec`, `meetingRemainingSec`, `paused`, `master`,
`informal`, `pending` (slot ids of pending turns), `slots` (`id`, `attempt`, `status`,
`late`, `extended`, `truncated`, `skipReason`, `startSec`, `endSec`; `null` times for
`cut`), `rejected` (`index`, `err`), `notYetEffective`, `structuredEndSec`,
`structuredEndedBy`, `earlyEnds` (`outcome`, `electorate`, `approvals`, `lapsesAtSec`,
`approvedAtSec`), `unscheduled`. `slotsPartial` lists some slots matched by id and
attempt.
