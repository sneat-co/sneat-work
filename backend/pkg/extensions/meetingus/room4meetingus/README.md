# room4meetingus: group room entry core

Reusable entry core for the meetingus group room. Products plug in through
`contract4meetingus` (`EntryAuthority`, `ScheduleSource`) and a
`facade4meetingus.RecordFactory`; the provider is reached only through
`provider4meetingus.Transport`. HTTP endpoints (`room_enter`,
`room_enter_status`, `room_state`) live in `api4meetingus` and are mounted only
by `meetingus.ModuleWithRoom(...)`; `meetingus.Module()` is unchanged.

## Records (all client-denied)

| Path | Record |
|---|---|
| `spaces/{s}/ext/meetingus/rooms/{product~meetingID}` | `RoomRecord`: current epoch, canonical meeting key |
| `.../rooms/{id}/epochs/{e}` | `GateRecord`: the serialisation point of an epoch (meeting key, room name, provider state, participants, open admissions, credential ledger, connections) |
| `.../epochs/{e}/admissions/{attemptID}` | `AdmissionRecord` |
| `.../rooms/{id}/entryAttempts/{attemptID}` | `AttemptRecord`: the intent, written first |
| `ext/meetingus/roomLocators/{digest(account,mode,room)}` | `LocatorRecord`: provider room name back to room and epoch |

The canonical `Meeting` (`spaces/{s}/ext/{product}/meetings/{meetingID}`) is
created through the product's factory when absent and holds identity only.

## Enter

intent (own transaction) -> tx1 (authority, schedule, room, gate; create the
room, epoch 1, gate, locator and canonical meeting when absent; admission
`pending`) -> provider room (outside transactions, one claimant) -> tx2
(re-authorise; device slot and credential ledger entry; `minting`) -> mint ->
tx3 (re-authorise; reveal or refuse). Every transaction does all reads before
any write and writes whole documents with `Set` (no field-path updates), so no
two writes in a transaction can have prefix-conflicting paths; the test
harness checks both rules on every transaction.

Admission states: `pending`, `minting`, `held` (reserved), `minted`, `joined`
(reserved), `expired`, `revoked`, `refused`, `failed_service`. Attempt states:
`received`, `admitted`, `refused_policy`, `refused_service`.

## Decisions (fail-closed where the documents are silent or conflict)

1. **Space is a hint.** The intent is stored under the space the client named.
   The authority decides from its own records; a decision naming another space
   is `not_found`.
2. **Unbound product** answers `not_found` with no intent written and no
   authority call (there is no binding to recover the intent against).
3. **Intent before everything.** The attempt is written in its own
   transaction before any authority, schedule or provider call. If that write
   fails: ERROR log with product, space, session and attempt id, the
   `IntentRecovery` hook is called, and Enter returns `ErrServiceUnavailable`
   (HTTP 503). A failing hook is logged as the accepted residual risk.
4. **Refusals are recorded.** A refused person's intent ends `refused_policy`
   or `refused_service`. If recording the refusal (or an abandon) fails, the
   intent stays `received`, which forces review.
5. **Role.** Only `participant` enters; any other role (including `watching`)
   is `role_refused`, after the intent is written.
6. **Malformed decisions grant nothing.** Allowed with a reason, missing or
   malformed decision id, `validUntil` not after now, malformed contact id,
   kind other than member/mentor, `maxDevices` outside 1..`MaxDeviceSlot`, a
   room-only reason or an unknown reason from the product: all
   `authority_unavailable` (service).
7. **Non-members cause no schedule read**, except an authority `opens_later`,
   for which the schedule is read only to show the opening instant (a broken
   schedule leaves the refusal without an instant).
8. **Schedule validity.** Other meeting id, empty revision, no opening,
   opening after start, end not after start, opening-to-end span over 23 h,
   extension outside 0..60 min, or unknown session kind:
   `schedule_unavailable`. A cancelled occurrence is `cancelled`.
9. **Window.** `now >= OpensAt` enters (T-5 exactly allocates); earlier is
   `opens_later` with zero provider calls and zero room documents. `now >=
   EndsAt` is `ended`: new entries stop at the scheduled end; reconnection
   during the extension belongs to the lifecycle task. The provider room
   expiry is `EndsAt + ExtensionMinutes`, truncated to whole seconds.
10. **Room name and locator.** The name comes from crypto entropy
    (`GroupRoomName`); an entropy failure is `provider_unavailable`. An
    existing locator under the generated name is `storage_unavailable` (an
    operational error, never resolved by priority).
11. **One provider claimant.** The gate's provider record holds a claim for
    `ClaimTTL` (default 30 s); only the holder calls `EnsureRoom` (timeout
    4/5 of the claim), others poll the gate. An expired claim is taken over
    under the same name. Unknown outcome -> `unknown`, re-ensured under the
    same name; definitely not applied -> `none`; a different room under the
    name (`ErrMismatch`) -> `failed`, and the epoch refuses all entries
    (epoch rollover is later work). A non-ready result never overwrites a
    claim another entrant took over.
12. **Re-check at tx2 and tx3** (authority and schedule again, in the
    transaction): admission deadline (`AdmissionTTL`, default 60 s, from tx1)
    -> `admission_expired`; earliest `validUntil` of all decisions ->
    `decision_expired`; contact or kind changed -> `not_found`; occurrence
    revision changed -> `moved`; gate not open -> `ended`; provider not ready
    -> `provider_unavailable`.
13. **Device slots.** Limit = min(`maxDevices` at tx1, at tx2). A slot is busy
    while its credential is unretired or a connection for it is recorded
    open. Retirement (plan R4.1 ruling 1) needs BOTH a fresh presence readback
    taken at or after `PlannedExpiry + F` (F default 15 s) without the slot's
    provider user id AND no recorded open connection; "used and left" while
    unexpired is not enough; a failed readback retires nothing. Enter tries
    retirement inline only when no slot is free and something is due.
14. **Token.** `NotBefore` = now (whole seconds), `Expires` = `NotBefore +
    lifetime` (default 60 s). tx3 reveals only with at least 30 s left, else
    `token_too_short`. The credential is never stored or logged; a replay of
    an admitted request returns `already_issued` without it (the client
    starts a new request).
15. **Possibly-minted credentials stay counted.** A mint refused definitely
    retires the ledger entry (`not_issued`); an unknown mint outcome or any
    tx3 refusal leaves it counted until retirement.
16. **Idempotency.** Request ids are 16..64 URL-safe characters, scoped per
    user (attempt id = digest(user, request)). A concurrent duplicate returns
    `in_progress`; a finished refusal is returned again without asking the
    authority.
17. **Status** is per user: another user's request id is indistinguishable
    from a missing one. Read failures are `storage_unavailable`.
18. **State** gives a non-member only `not_found`. Service-class reasons carry
    no times. Presence is a single-flight readback cached for 15 s (failures
    cached too); Start when nobody is present, Join when someone is or the
    readback failed. Both labels invoke the same admission (Fable's
    interpretation of founder item 88).
19. **HTTP.** Every room response, including errors, is `Cache-Control:
    no-store` and `Pragma: no-cache`; error bodies are fixed
    (`invalid_request` 400, `service_unavailable` 503); the token and room URL
    appear only in an `admitted` response body.

## Later work (not in this package yet)

Connections feed and provider inbox (the `Connections` list stays empty),
recording holds (`held`), revocation and ejection, lifecycle close, extension
reconnection and epoch rollover, reconciliation of abandoned admissions, and
binding `IntentRecovery` to a delayed task.

## Tests

`dalgo2memory` with the Firestore profile, wrapped in a recorder harness that
fails any read after a write and any equal or prefix field paths in one
transaction; the provider is `internal/dailyfake` behind the real
`daily4meetingus` client. No Firestore emulator is used.
