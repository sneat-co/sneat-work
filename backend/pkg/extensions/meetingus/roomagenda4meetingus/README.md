# roomagenda4meetingus: agenda endpoints of the group room (F16b)

This package serves the agenda of a group room. It has two parts.

- `Agenda` is the read path. It returns one viewer's timeline (the
  `agenda4meetingus` core evaluated on the room's evidence), with `allowed`
  flags and an `etag`.
- `Adjust` is the only write path for agenda adjustments. The legacy
  `Meeting.Timer` service is never used.

Ids in a timeline are Contactus contact ids. `viewer.participantId` is the
caller's own contact id.

The endpoints `room_agenda` and `room_agenda_adjust` are in `api4meetingus`.
`meetingus.ModuleWithRoom` mounts them when the room has a provider feed and
at least one product binding has an `Agenda` plan source.

## Decisions (fail-closed where the documents are silent or conflict)

These are the brief's rulings and this task's readings, 2026-11-13. All are
pending founder confirmation.

1. **Who gets a planned turn (AC pg-speaking-order-stable, review MA-1).**
   - Only roster members present at the scheduled start get a planned turn.
     Present at the start means connected at `StartsAt` according to the
     evidence received by `StartsAt` + Grace (`agenda4meetingus.PresentAtStart`).
   - Turns follow the product's saved order first. Any other present member
     follows in the deterministic shuffle `agenda4meetingus.SpeakingOrder`.
   - The shuffle seed is the **meeting (session) id**. This follows spec
     REQ:speaking-order ("seeded by the session ID"). Nothing is stored. The
     shuffle is a SHA-256 sort, so any client can recompute it, with vectors in
     `agenda4meetingus/testdata/population.json`.
   - Every other roster member is `Expected`. A late joiner gets
     `LateTurnDuration`, appended in the order they join.
   - Before `StartsAt` + Grace the turn list follows the evidence received so
     far, and it can change. The plan's opening must be at least Grace long
     (otherwise `schedule_unavailable`), so no turn starts before the
     population is final.
2. **Observers (review MA-2).**
   - Anyone connected who is not on the roster is an observer, for example a
     mentor. An observer gets no turn.
   - The core gets the plan's `Voters` (the roster when nil) as its voter set,
     and the plan's `MasterEligible` (the roster when nil) as the only ids that
     may take the master seat. Unlisted ids are refused `not_voter` /
     `not_eligible`. An observer is never in an early end's voter set, so an
     observer cannot block one.
   - Conflict between brief items 1 and 2: item 1 says only roster members
     may be master; item 2 says "unless the plan source lists them". Fail
     closed: `MasterEligible` may list roster members only, and anything else
     makes the plan invalid. An observer can therefore vote when listed in
     `Voters`, but can never hold the master seat.
3. **Authorisation.**
   - The product's entry authority is asked on every request, read and
     write, through `room4meetingus.Service.AuthorizeMember`. It checks
     membership only, not the entry window, so the agenda is readable before
     the room opens and during the extension.
   - Any product refusal is a uniform `not_found`. This covers a non-member, a
     member removed mid-session, and a decision about another space. An
     unknown product, or one with no plan source, is also `not_found`.
   - An authority failure or a malformed decision is 503.
   - The adjustments of a member removed mid-session stay in the log.
4. **Read path: nothing is written (not even a plan pin).**
   - The room-level read (room, the epoch's gate read **once**, adjustment
     log, plan, connection facts through `feed4meetingus.FactsOf`, all in one
     read-only transaction) is cached per process for `CacheTTL` = 1 s.
   - The read is single-flight per room, on a context detached from the
     leader's request (bounded at 10 s). A failed or panicking load is not
     cached.
   - The timeline is evaluated at the read's own instant: `serverNow` is
     that instant. A view is therefore at most 1 s old and always
     self-consistent.
   - **One `Compute` per snapshot (PR 79 m5).** Every viewer's `allowed`
     flags are derived from that one result with `agenda4meetingus.Result.Check`
     (property-tested against a second `Compute`) and the room's budget, and
     memoised per viewer.
   - An adjustment that commits invalidates the room's snapshot.
   - A per-user rate limit applies to reads (`room4meetingus.OpAgenda`, 60/min)
     and to writes (`OpAgendaAdjust`, 30/min). It is consulted before
     anything is read.
5. **Version and ETag. Both are change detectors.**
   - `timelineVersion` is the core's counter (`agenda4meetingus` README). It
     changes whenever the timeline changes on a fixed plan and never
     decreases. With the plan pinned (decision 10) the plan is fixed for the
     whole session after the start, so the version never decreases and a
     final slot never changes, whatever the product does to its plan
     (`TestFinalityUnderPlanEdits`, with random plan edits, joins, leaves and
     adjustments after the start; `TestEqualVersionMeansEqualTimeline` in
     the core; `TestETagAndVersionAreChangeDetectors` here).
   - `etag` is SHA-256 (first 16 bytes, hex) of the viewer's whole view
     (viewer, `planPinned`, timeline, `allowed`), without the fields that only
     tick with the clock: `serverNow`, `effectiveNow` and the four
     elapsed/remaining counters.
   - **notModified (M2):** a `room_agenda` request may carry `etag`. When it
     equals the current view's, the answer is `{notModified: true,
     serverNow}` without the view; the client keeps its view and re-anchors
     its clock readings at `serverNow`.
6. **Adjustments.**
   - Kinds (one vocabulary for requests, `allowed` keys and `rejected[].kind`,
     M2): `extend_60`, `done`, `skip`, `pause`, `resume`, `master_set`,
     `master_release`, `reorder` (with `order`), `early_end_propose`, and
     `early_end_vote` with `vote` = `approve` or `decline`.
   - The request is validated against the agenda snapshot's connection facts
     (at most `CacheTTL` old; decision 15). Then one read-write transaction
     runs these steps, in order:
     1. Authority is checked.
     2. The epoch's gate (the pinned plan) and the log are read; the live
        plan is read only while no pin is frozen. All reads happen before the
        write.
     3. `Compute` at the stamp (invalid plan: `schedule_unavailable`).
     4. A replay is checked.
     5. The budget is checked (decision 11).
     6. The clock against the log is checked.
     7. Staleness is checked.
     8. The core checks the request: `Compute` runs with the candidate
        appended at its stamp. The candidate's `Rejected` code is returned as
        the refusal reason (`not_master`, `already_extended`, ...).
     9. Grace is checked.
     10. The log is written (with the gate when this adjustment pins the
         plan, decision 10).
   - **Stamp:** `At` is the server clock rounded **up** to the millisecond,
     which is the wire precision. A client can therefore echo `requestedAt`
     exactly, and the stamp is never backdated. `Seq` is the log's last Seq
     plus 1.
   - **Clock behind the log:** if the last stored `At` is later than the
     stamp (clock skew between instances), the request is refused `retry`
     with the difference as `retryAfter`. Stamps never go backwards.
   - **Grace (finding m4):** if the stamp is older than now − Grace when the
     write is about to happen (a slow transaction), the request is refused
     `retry`.
   - **Stale (PR 79 m1): scoped to what the kind touches.** Unrelated
     evidence (a mentor leaving, a slot boundary of no concern) never makes
     an action stale:

     | kind | stale when |
     |---|---|
     | `extend_60`, `done`, `skip` | the current slot's `{id, attempt}` differs from `basedOnSlot` (or there is no current slot) |
     | `pause` / `resume` | the agenda is already paused / is not paused |
     | `master_set` / `master_release` | the seat is taken / is not the viewer's |
     | `reorder`, `early_end_propose` | `basedOnVersion` differs from `timelineVersion` |
     | `early_end_vote` | the open request's `requestedAt` differs (no open request: the core's refusal) |

     A stale request gets `stale` with the fresh view and resubmits on it if
     the intent still holds.
   - **Idempotency (m2):** the log entry keeps `(userID, requestID)` and the
     request body's digest (kind, vote, basedOnSlot, basedOnVersion,
     requestedAt, order). A replay with the same body answers `applied` with
     the current view and writes nothing; the same request id with another
     body is `invalid_request`. Refused and stale requests are not stored, so
     they may be retried with the same id.
   - **Nobody entered yet** (no epoch at the snapshot): `not_connected`.
   - **Invalid plan:** `schedule_unavailable`, for both reads and writes. The
     plan is invalid when it fails the bounds in `plan.go`, when its window
     differs from the gate's `StartsAt`/`EndsAt`, when `Voters` drops a
     roster member (decision 13), or when the pin cannot be decoded.
   - **Concurrency:** every adjustment reads and writes the one log document,
     so the database's conflict detection serialises writers. Exactly one
     wins per conflicting intent. The others see `stale` or the core's
     refusal. This is tested with 8 concurrent writers per kind, at
     `-count=30`, on the optimistic Firestore profile.
7. **Storage, under the client-denied `spaces/{s}/ext/meetingus/**`.**
   - There is one log document per epoch:
     `spaces/{s}/ext/meetingus/rooms/{product~meetingID}/epochs/{e}/agendaAdjustments/log`
     (`LogKey`).
   - It holds `seq` and `entries` (seq, kind, at, by = contact id, userID,
     requestID, order, digest). It is append-only and written with one
     whole-document `Set` per transaction, so no field paths conflict.
   - The log is bounded at `MaxAdjustments` = 256 entries, about 80 KB. A
     full log refuses `adjustment_limit`, and the timeline keeps working.
   - The pinned plan is a field of the epoch's gate (`room4meetingus`
     README, "The agenda plan is pinned on the epoch").
8. **Evidence is the current epoch only.** A room rollover (a new epoch)
   starts a new log, new evidence and a new pin. Carrying an agenda across
   epochs is later work.
9. **Out of scope here.** The R4 list for F16b also names the
   `Meeting.Timer` projection and clock injection into `toggle_timer`. The
   brief excludes the legacy timer service ("never the legacy timer
   service"), so neither is done here.

## PR 79 review rulings (2026-11-13, pending founder confirmation)

10. **B1: the plan is pinned.** A product edit of the plan mid-session used
    to rewrite the past (final slots changed, `timelineVersion` decreased,
    a lapsed early end became approved after a `Voters` edit).
    - The entry transaction stores a snapshot of the plan (exact JSON and
      SHA-256) on the epoch's gate whenever an entry commits before
      `StartsAt` (latest wins); from `StartsAt` the pin is frozen.
    - If no pin exists at or after the start, the first entry or the first
      **applied** adjustment pins the live plan (a refused one writes
      nothing).
    - Before the start the agenda uses the live plan (`planPinned: false`;
      every flag is computed as usual). After the start with a frozen pin it
      uses the pin (`planPinned: true`). After the start with no pin a read
      computes from the live plan, says `planPinned: false`, offers **no**
      adjustment and writes nothing.
    - After the pin the live plan is only compared: a different hash adds
      the review reason `plan_changed` (and `needsReview`); it is otherwise
      ignored.
11. **M1: the adjustment budget.** One member alternating `master_set` and
    `master_release` could fill the 256-entry log and freeze every control,
    the early-end vote included, for everyone.
    - A person (contact id) may store at most `PersonalAdjustments` = 40
      adjustments per epoch. Votes are exempt, so a capped person can still
      vote and their limit never blocks an early end the others want.
    - `master_set` by the same person at most once per `MasterSetCooldown` =
      30 s: refused `adjustment_limit` with `retryAfter` (and `Retry-After`).
    - The last `ReservedAdjustments` = 32 entries of the log are for votes,
      `done` and `early_end_propose` only.
    - Master changes are refused (`structured_ended`, in the core) once the
      structured part has ended.
    - `adjustment_limit` for one person never refuses another person.
    - `allowed` reflects all of these.
12. **m3: early ends near the scheduled end.** An early end that would take
    effect at or after the scheduled end (or is still open when the
    structured part ends by plan) has outcome `moot`: never `lapsed`, never
    an early end. `early_end_propose` is refused `end_early_too_late` (and
    not offered) when less than Grace + 5 s remains before the scheduled
    end, and `structured_ended` after the structured part ended. **Per
    decision 10, F19b must not count a plan-ended agenda (a `moot`
    request, `structuredEndedBy` other than `early_end`) as an early end.**
13. **m4:** `Voters`, when set, must contain every roster member; it may only
    ADD listed non-roster people (a mentor). Otherwise the plan is
    `schedule_unavailable`.
14. **m5:** one `Compute` per snapshot (decision 4).
15. **m6: the transaction footprint.** The snapshot load reads the gate once
    (`FactsOf`). The adjustment transaction reads only the authority
    decision, the epoch's gate (pinned plan) and the log; it validates
    against the connection facts of the at most 1 s old snapshot. Trade-off:
    the transaction never contends with webhook or entry writes, but
    evidence received in the last `CacheTTL` before the stamp is not seen.
    A later `Compute` that sees it may reject the adjustment (shown in
    `rejected[]`); the window is at most 1 s, far inside Grace.

### Kept as is, for founder confirmation

- Present at the start is literal: a member who connects 10 s into the
  opening is a late joiner (`LateTurnDuration`, appended), not part of the
  shuffle (`TestJoinDuringOpeningIsLate`).
- One decline ends an early-end proposal at once (every voter must approve).
- The voter set of a proposal is fixed at the instant everyone connected has
  approved (the provisional pass, `approvedAt`).
- A master may pause repeatedly; each pause holds at most `MaxPause`.

## Wire format (M2: the final shape; the UI mirrors the goldens)

Golden bodies: `testdata/agenda-view-wire.json` (a view, `notModified`,
`not_found`, `schedule_unavailable`) and `testdata/agenda-adjust-wire.json`
(applied, stale, refused, cooldown). Regenerate with
`UPDATE_GOLDEN=1 go test -run TestWireGoldens` after a deliberate change.
Instants are RFC 3339 UTC with milliseconds; durations are integer
milliseconds (`...Ms`); ids are contact ids.

`room_agenda` (POST):

| field | type | notes |
|---|---|---|
| `product`, `spaceID`, `meetingID` | string | the room |
| `etag` | string, optional | the held view's etag |

200 body:

| field | type | notes |
|---|---|---|
| `notModified` | bool, only `true` | the held view is current; then only `serverNow` follows |
| `serverNow` | instant | with `notModified` only (otherwise in `timeline`) |
| `reason`, `class` | string | instead of a view: `not_found`/`policy` or `schedule_unavailable`/`service` |
| `viewer.participantId` | contact id | the caller |
| `planPinned` | bool | decision 10 |
| `timeline` | object | `agenda4meetingus` README "Timeline wire shape", including `scheduledEnd` (instant), `next` (`{slotId, ownerId}` of the next speaker, or `null`), `reviewReasons` (may include `plan_changed`), `rejected[]` (`{index, seq, kind, vote?, err}` with the request vocabulary), `earlyEnds[].outcome` (`pending`, `approved`, `lapsed`, `declined`, `moot`) |
| `allowed` | object of bool | keys `extend_60`, `done`, `skip`, `pause`, `resume`, `master_set`, `master_release`, `reorder`, `early_end_propose`, `early_end_vote` |
| `etag` | string | decision 5 |

`room_agenda_adjust` (POST, at most 40 KiB):

| field | type | notes |
|---|---|---|
| `product`, `spaceID`, `meetingID` | string | the room |
| `requestID` | string `[A-Za-z0-9_-]{16,64}` | idempotency key |
| `kind` | string | one of the `allowed` keys |
| `basedOnSlot` | `{id, attempt}` | required for `extend_60`, `done`, `skip`; absent otherwise |
| `basedOnVersion` | integer | checked for `reorder`, `early_end_propose` |
| `vote` | `approve` / `decline` | `early_end_vote` only |
| `requestedAt` | instant | `early_end_vote` only: the voted request's `requestedAt` |
| `order` | contact ids | `reorder` only: the pending turn owners in their new order |

200 body:

| field | type | notes |
|---|---|---|
| `outcome` | `applied` / `refused` / `stale` | |
| `reason` | string, optional | refused: `not_found`, `schedule_unavailable`, `adjustment_limit`, `retry`, or a core code (`not_master`, `not_connected`, `already_extended`, `end_early_too_late`, `structured_ended`, ...) |
| `retryAfter` | integer seconds, optional | `retry` and the `master_set` cooldown; also the `Retry-After` header |
| `view` | object | the caller's fresh view (the `room_agenda` body) |

Errors: 400 `invalid_request` (malformed, or a request id replayed with
another body), 429 `rate_limited` (with `Retry-After`), and 503
`service_unavailable`.

## Later work

- `attendance4meetingus`: the early-end mismatch check must use the same
  voter set (roster or the plan's `Voters`) (F19b).
- Carrying the agenda across a room rollover (a new epoch).
- A TypeScript mirror of `SpeakingOrder` / `PresentAtStart`. The vectors are
  in `agenda4meetingus/testdata/population.json`.
- A multi-instance host needs a shared `RateLimiter`. The snapshot cache is
  per process, and a 1 s TTL bounds what an instance serves.
