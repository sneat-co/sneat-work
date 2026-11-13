# roomagenda4meetingus: agenda endpoints of the group room (F16b)

This package serves the agenda of a group room. It has two parts.

- `Agenda` is the read path. It returns one viewer's timeline (the
  `agenda4meetingus` core evaluated on the room's evidence), with `allowed`
  flags and an `etag`.
- `Adjust` is the only write path for agenda adjustments. The legacy
  `Meeting.Timer` service is never used.

Ids in a timeline are Contactus contact ids. `viewer` is the caller's own
contact id.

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
4. **Read path: nothing is written.**
   - The room-level read (plan, room, gate, adjustment log, connection facts,
     all in one read-only transaction) is cached per process for
     `CacheTTL` = 1 s.
   - The read is single-flight per room, on a context detached from the
     leader's request (bounded at 10 s). A failed or panicking load is not
     cached.
   - The timeline is evaluated at the read's own instant: `serverNow` is
     that instant. A view is therefore at most 1 s old and always
     self-consistent.
   - Per-viewer views (the `allowed` flags) are computed once per snapshot
     and viewer.
   - An adjustment that commits invalidates the room's snapshot.
   - A per-user rate limit applies to reads (`room4meetingus.OpAgenda`, 60/min)
     and to writes (`OpAgendaAdjust`, 30/min). It is consulted before
     anything is read.
5. **Version and ETag. Both are change detectors; the core was extended.**
   - `timelineVersion` is the core's counter (`agenda4meetingus` README). It
     changes whenever the timeline changes on a fixed plan and never
     decreases. Two property tests check this: the core's
     `TestEqualVersionMeansEqualTimeline`, and here
     `TestETagAndVersionAreChangeDetectors`.
   - `etag` is SHA-256 (first 16 bytes, hex) of the viewer's whole view
     (viewer, timeline, `allowed`), without the fields that only tick with the
     clock: `serverNow`, `effectiveNow` and the four elapsed/remaining
     counters. It also covers what the version cannot: an edit of the
     product's plan, and the per-viewer flags.
   - Clients compare `etag` to skip a re-render. `timelineVersion` is what an
     adjustment's `basedOnVersion` names.
6. **Adjustments.**
   - Kinds: `extend_60`, `done`, `skip`, `pause`, `resume`, `master_set`,
     `early_end_propose`, and `early_end_vote` with `approve` or `decline`.
     `master_release` and `reorder` (with `order`) are additive.
   - One read-write transaction runs these steps, in order:
     1. Authority is checked.
     2. Everything is read: the plan, the room, the gate, the log, and the
        connection facts through `feed4meetingus.FactsIn`. All reads happen
        before the write.
     3. A replay is checked.
     4. Room limits are checked.
     5. Staleness is checked.
     6. The core checks the request: `Compute` runs with the candidate
        appended at its stamp. The candidate's `Rejected` code is returned as
        the refusal reason (`not_master`, `already_extended`, ...).
     7. Grace is checked.
     8. The log is written.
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
   - **Stale:** every kind but a vote must carry
     `basedOnVersion == timelineVersion` at the stamp. A vote must instead
     carry the open request's `requestedAt`: another open request is stale. A
     vote is not version-checked, so unrelated changes never invalidate it.
     A stale request gets `stale` with the fresh view. A client acting on a
     cached view (at most 1 s old) whose version has moved on since (a slot
     boundary passed) also gets `stale`, and resubmits on the fresh view if
     the intent still holds.
   - **Idempotency:** the log entry keeps `(userID, requestID)`. A replay of
     an applied request answers `applied` with the current view and writes
     nothing. The same request id with another kind is `invalid_request`.
     Refused and stale requests are not stored, so they may be retried with
     the same id.
   - **Nobody entered yet** (no epoch): `not_connected`.
   - **Invalid plan:** `schedule_unavailable`, for both reads and writes. The
     plan is invalid when it fails the bounds in `plan.go`, or when its
     window differs from the gate's `StartsAt`/`EndsAt`.
   - **Concurrency:** every adjustment reads and writes the one log document,
     so the database's conflict detection serialises writers. Exactly one
     wins per conflicting intent. The others see a new version (`stale`) or
     the core's refusal. This is tested with 8 concurrent writers per kind,
     at `-count=30`, on the optimistic Firestore profile.
7. **Storage, under the client-denied `spaces/{s}/ext/meetingus/**`.**
   - There is one log document per epoch:
     `spaces/{s}/ext/meetingus/rooms/{product~meetingID}/epochs/{e}/agendaAdjustments/log`
     (`LogKey`).
   - It holds `seq` and `entries` (seq, kind, at, by = contact id, userID,
     requestID, order). It is append-only and written with one whole-document
     `Set` per transaction, so no field paths conflict.
   - The log is bounded at `MaxAdjustments` = 256 entries, about 50 KB. A
     full log refuses `adjustment_limit`, and the timeline keeps working.
8. **Evidence is the current epoch only.** A room rollover (a new epoch)
   starts a new log and new evidence. Carrying an agenda across epochs is
   later work.
9. **Out of scope here.** The R4 list for F16b also names the
   `Meeting.Timer` projection and clock injection into `toggle_timer`. The
   brief excludes the legacy timer service ("never the legacy timer
   service"), so neither is done here.

## Wire shapes

`room_agenda`: POST `{product, spaceID, meetingID}`. The 200 body is
`{viewer, timeline, allowed, etag}`, or `{reason, class}`. `allowed` has
these keys: `extend`, `done`, `skip`, `pause`, `resume`, `set_master`,
`release_master`, `reorder`, `propose_end`, `vote`. Each flag is a trial of
that adjustment by the viewer through the core at `serverNow`.

`room_agenda_adjust`: POST with these fields:

- `{product, spaceID, meetingID, requestID, kind}`
- `basedOnVersion`
- `vote` and `requestedAt` (votes only)
- `order` (reorder only)

The 200 body is `{outcome: applied|refused|stale, reason?, retryAfter?, view}`.
A `retry` refusal also sends a `Retry-After` header.

Errors: 400 `invalid_request`, 429 `rate_limited` (with `Retry-After`), and
503 `service_unavailable`.

## Later work

- `attendance4meetingus`: the early-end mismatch check must use the same
  voter set (roster or the plan's `Voters`) (F19b).
- Carrying the agenda across a room rollover (a new epoch).
- A TypeScript mirror of `SpeakingOrder` / `PresentAtStart`. The vectors are
  in `agenda4meetingus/testdata/population.json`.
- A multi-instance host needs a shared `RateLimiter`. The snapshot cache is
  per process, and a 1 s TTL bounds what an instance serves.
