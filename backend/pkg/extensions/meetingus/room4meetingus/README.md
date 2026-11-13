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
| `.../epochs/{e}/credentialLog/{attemptID}` | `CredentialEntry`: a retired credential moved out of the gate (audit tail) |
| `.../epochs/{e}/connections/{alias}` | `ConnectionsRecord`: the alias's provider connection history, one `SessionFact` per provider session (written by `ApplyConnection`, see `feed4meetingus`) |
| `ext/meetingus/entryAttempts/{userID~requestID}` | `AttemptRecord`: the intent, written first, with the room it names (product, space, meeting) as data |
| `ext/meetingus/roomLocators/{digest(account,mode,room)}` | `LocatorRecord`: provider room name back to room and epoch |

The canonical `Meeting` (`spaces/{s}/ext/{product}/meetings/{meetingID}`) is
created through the product's factory when absent, with the session roster's
contact ids (`*` plus `{space}_{contactID}` per roster entry).

`ext/meetingus/entryAttempts` is a new root path; it needs a client-deny rule
in the Firestore rules (the deny-rules task, sneat-firebase).

## Enter

validate -> per-user rate limit -> product binding -> role -> [detached
work context from here] -> intent (own transaction) -> tx1 (authority, schedule, room, gate; create the
room, epoch 1, gate, locator and canonical meeting when absent; admission
`pending`) -> provider room (outside transactions, one claimant) -> tx2
(re-authorise; device slot and credential ledger entry; `minting`) -> mint ->
tx3 (re-authorise; reveal or refuse). Every transaction does all reads before
any write and writes whole documents with `Set` (no field-path updates), so no
two writes in a transaction can have prefix-conflicting paths; the test
harness checks both rules on every transaction.

Admission states: `pending`, `minting`, `held` (reserved), `minted`, `joined`
(reserved), `expired`, `revoked`, `refused`, `failed_service`. Attempt states:
`received`, `admitted`, `refused_policy`, `refused_service`, `refused_retry`.

## Decisions (fail-closed where the documents are silent or conflict)

1. **Space is a hint, and gets no documents until confirmed.** The intent is
   stored under the neutral path `ext/meetingus/entryAttempts/{user~request}`,
   never under the space the client named; nothing is written under
   `spaces/...` before the authority confirms membership and the room is open.
   The authority decides from its own records; a decision naming another space
   is `not_found`. Reusing a request id for another room is `invalid_request`.
2. **Unbound product** answers `not_found` with nothing written and no
   authority call (there is no binding to recover the intent against).
3. **Intent before everything.** The attempt is written in its own
   transaction before any authority, schedule or provider call. If that write
   fails: ERROR log with product, space, session and attempt id, the
   `IntentRecovery` hook is called, and Enter returns `ErrServiceUnavailable`
   (HTTP 503). A failing hook is logged as the accepted residual risk.
   **Detached work (review B1, r2 M2).** The intent write and everything
   after it run on `context.WithoutCancel(request)` bounded by `WorkTimeout`
   (default `AdmissionTTL + ClaimTTL` = 90 s, `WithWorkTimeout`, 10 s..10
   min), so a client disconnect never fails the intent, never starts intent
   recovery and never strands an open admission. **Final settle (r2 m1):** a
   refusal (`conclude`) or an abandon runs on a fresh context bounded by
   `SettleTimeout` (default 10 s, `WithSettleTimeout`, 1..60 s) even after
   the work timeout passed, so a minted token never leaves the intent
   `received`.
   **Unverified requesters never force review (r2 M2 ruling).**
   `IntentFailure.RequesterVerified` is false whenever the authority has not
   confirmed the requester; the intent write is an entry's first step, so
   this core always reports false. An intent counts toward session review
   only once the authority allowed that person at least once: the
   `IntentRecovery` binding must never force review (or persist
   `refused_service` that would) for an unverified requester.
4. **Refusals are recorded.** A refused person's intent ends `refused_policy`
   or `refused_service`. A refusal by the authority with a policy reason,
   before anything is allocated (a non-member), is stored with
   `reviewExcluded: true`: it is complete and excluded from session review. If
   recording a refusal (or an abandon) fails, the intent stays `received`. A
   truly abandoned intent (process crash) also stays `received`; finding and
   settling those is the later reconciliation task.
5. **Role.** `role` must be `participant` or `watching` (anything else, of
   any length, is `invalid_request` and nothing is stored). Only `participant`
   enters; `watching` is `role_refused` with nothing written.
6. **Malformed decisions grant nothing.** Allowed with a reason, missing or
   malformed decision id, `validUntil` less than `MinDecisionHorizon` (60 s)
   after now at tx1 and in State (only "after now" at tx2/tx3), malformed contact id,
   kind other than member/mentor, `maxDevices` outside 1..`MaxDeviceSlot`, a
   room-only reason or an unknown reason from the product: all
   `authority_unavailable` (service).
7. **Non-members cause no schedule read**, except an authority `opens_later`,
   for which the schedule is read only to show the opening instant (a broken
   schedule leaves the refusal without an instant).
8. **Schedule validity.** Other meeting id, empty revision, no opening,
   opening after start, end not after start, opening-to-end span over 23 h,
   extension outside 0..60 min, unknown session kind, or a roster over 256
   ids or with a malformed id:
   `schedule_unavailable`. A cancelled occurrence is `cancelled`.
9. **Window.** `now >= OpensAt` enters (T-5 exactly allocates); earlier is
   `opens_later` with zero provider calls and zero documents under the space
   (only the neutral intent; tested by scanning every committed write).
   `now >= EndsAt` is `ended`: new entries stop at the scheduled end.
   **Known deviation:** the spec allows reconnects during the extension; until
   the lifecycle task adds them, a reconnect after `EndsAt` is refused too. The provider room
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
    name (`ErrMismatch`) -> `failed`, and the epoch refuses all entries.
    **Launch-gate item "epoch rollover":** a failed epoch stays blocked until
    rollover exists. A non-ready result never overwrites a claim another
    entrant took over. Waiters poll the gate with read-only reads and open a
    read-write claim transaction only when the gate looks claimable.
12. **Re-check at tx2 and tx3** (authority and schedule again, in the
    transaction): admission deadline (`AdmissionTTL`, default 60 s, from tx1)
    -> `admission_expired`; earliest `validUntil` of all decisions ->
    `decision_expired`; contact or kind changed -> `not_found`; occurrence
    revision changed -> `moved`; gate not open -> `ended`; provider not ready
    -> `provider_unavailable`. tx3 also re-checks a lowered `maxDevices`: with
    more live credentials than min(`maxDevices` at tx1, tx2, tx3) the token is
    not revealed (`too_many_devices`) and stays counted.
13. **Device slots.** Limit = min(`maxDevices` at tx1, at tx2). A slot is busy
    while its credential is unretired or a connection for it is recorded
    open. Retirement (plan R4.1 ruling 1) needs BOTH a fresh presence readback
    taken at or after `expiry + F` (expiry = the later of planned and
    provider-issued; F default 15 s) without the slot's provider user id AND
    no recorded open connection; "used and left" while unexpired is not
    enough; a failed readback retires nothing. **No provider call for a
    request refusable from stored state (review M2):** with no free slot, tx1
    refuses `too_many_devices` without an admission unless a credential is due
    AND the readback limiter is ready; only then is retirement tried inline.
    Retirement readbacks (inline and `RetireCredentials`) are single-flight
    and at most one per `ReadbackInterval` (default 5 s, 1..60 s) per room and,
    inline, per person; a throttled call does nothing. The limiter is per
    process.
14. **Token (review M3).** `NotBefore` = now (whole seconds); `Expires` =
    min(`NotBefore + lifetime` (default 60 s), the earliest decision
    `validUntil`, the gate close = `EndsAt + extension`), whole seconds. Fewer
    than 30 s left at tx2 refuses with the binding cap's reason
    (`decision_expired`, or `ended` when the close binds) before any mint. The
    ledger and the admission store the expiry the provider ACTUALLY issued
    (`ActualExpiry`; Daily: the JWT `exp`, PROVISIONAL until a live receipt);
    no readable issued expiry is an unknown outcome (counted, not revealed); an
    issued expiry past the cap is not revealed. **Live check needed (r2 m4):**
    this rests on the Daily meeting token being a JWT whose `exp` the
    provider honours (G-ADM/F02 receipts). Until confirmed it fails closed:
    if real tokens are not such JWTs every entry is refused
    `provider_unavailable`; a far-future `exp` keeps that slot busy until
    then (correct, the token is live). tx3 reveals only with at least
    30 s left of the issued expiry, else `token_too_short`. The credential is never stored or logged; a replay of
    an admitted request returns `already_issued` without it (the client
    starts a new request).
15. **Possibly-minted credentials stay counted.** A mint refused definitely
    retires the ledger entry (`not_issued`); an unknown mint outcome or any
    tx3 refusal leaves it counted until retirement.
16. **Idempotency and the attempt state machine (review M1).** Request ids
    are 16..64 URL-safe characters, scoped per user (attempt id =
    `user~request`; `~` is in neither alphabet). Every attempt transition runs
    inside a transaction that reads the stored attempt first: `received` ->
    `admitted` | `refused_policy` | `refused_service`, and a terminal attempt
    is never written again (a guard refuses it). Only the execution whose tx1
    bound the admission advances it; a concurrent duplicate reports
    `in_progress` (or the admission's state), and a replay of `admitted` is
    `already_issued`, consistently. Property-tested over concurrent replays
    with a flaky authority.
17. **Status** is per user: another user's request id, or the same id for
    another room, is indistinguishable from a missing one. Read failures are
    `storage_unavailable`.
18. **State** gives a non-member only `not_found`. Service-class reasons carry
    no times. Presence is a single-flight readback cached for 15 s (provider
    failures cached too; a readback cut short by the caller's context is not
    cached; a panicking transport releases the waiters and caches nothing;
    settled entries past the TTL are evicted); Start when nobody is present,
    Join when someone is or the readback failed. The presence count is only as
    trustworthy as the provider readback (live receipts: G-ADM). Both labels invoke the same admission (Fable's
    interpretation of founder item 88).
19. **HTTP.** Every room response, including errors, is `Cache-Control:
    no-store` and `Pragma: no-cache`. Bodies are decoded here (at most 4 KiB,
    one JSON value), and error bodies are fixed (`invalid_request` 400,
    `rate_limited` 429 with `Retry-After` in whole seconds, at least 1,
    `service_unavailable` 503). Authentication failures are written by
    `apicore` with its own body. The token and room URL appear only in an
    `admitted` response body.
20. **Rate limits (review M2, r2 M1).** An injected `RateLimiter` port
    (`WithRateLimiter`) in two scopes. `AllowUser` is consulted for every
    request BEFORE anything is read or written (429). `AllowRoom` is
    consulted only for a requester the authority has ALLOWED, right before
    provider-facing work: in tx1 before allocation and in State before the
    presence readback (spent -> readback skipped, presence unknown, label
    Join). **Once per request (entry-core review carry-over a):** an entry
    charges the room budget at most once, on the first tx1 attempt that
    reaches it; every transaction retry reuses that decision. **Spent is
    `rate_limited` (carry-over b; ruling 2026-11-13, pending founder
    confirmation):** a new reason of the new class `retry`, attempt state
    `refused_retry`, stored with `reviewExcluded: true`, so it never counts
    toward session review (only genuine service failures do); nothing is
    allocated and the result carries `RetryAfter`. It is distinct from
    `room_busy` (gate at its entry cap), which stays a service refusal. It protects the
    provider, not the door: a non-member never reaches it, so no number of
    signed-in non-members can use up what the members share. Status has no
    room scope. Defaults (in-memory token buckets): per user enter 10/min,
    status 60/min, state 30/min; per room enter 120/min, state 300/min (the
    per-room values are this task's choice, **for confirmation**). An op
    without a limit in the asked scope is refused. Idle buckets are evicted
    above 4096. **One instance only (r2 m3):** both this limiter and the
    retirement readback limiter are per process; before the room is mounted
    on more than one instance the host must inject a shared `RateLimiter`
    (and a shared readback throttle), or every instance adds a full budget
    and its own readback every interval (host-wiring task).
21. **Bounded gate (review B1).** Every gate write prunes open admissions past
    their deadline (`expiredOpenCount`) and moves retired credentials to
    `credentialLog` documents in the same transaction (blind writes of new
    documents after all reads; `retiredCount` counts them). The gate holds at
    most `MaxGateEntries` = 800 participants + open admissions + live
    credentials + connections; an entry that would pass it is `room_busy`
    (service). At the cap with every field at its maximum length the gate is
    about 440 KB (tested), well below 1 MiB. **Per person (r2 m2):** one
    person holds at most `maxDevices + 2` open admissions; more is
    `too_many_devices` (policy, no allocation, no review), so one member
    cannot fill the gate while the provider room is slow.
22. **Alias (for confirmation).** The provider user id is an HMAC (key at
    least 32 bytes) over the room name and `{epoch}:{userID}`, so a person's
    alias differs per epoch. This deviates from plan b-1 (alias per room) and
    needs confirmation.

## Connection facts

`ApplyConnection` (used by `feed4meetingus`) records one verified provider
join or leave. It reads the locator, the gate, the alias's connections
document, the credential log when no gate credential explains the join, and
(for an attributed join) the credential's admission; it returns the documents
to write. A session keeps the minimum and maximum of every report, so the
merge is order-independent. A minted admission becomes `joined` (with the
earliest join instant) on its first attributed join; a join no credential
explains is flagged `join_unattributed` and never counts as attendance.

The gate's `Connections` markers are derived wholesale from the connections
document after every event and every readback (never incrementally): at most
one per slot, for the earliest still-connected session, or an `Unresolved`
marker for a slot where a session past the 256 cap joined after the last
readback. `RetireCredentials` does not retire a slot with a marker. Gap codes
carry a class (`GapClassOf`: self-healing, settleable, manual). The feed-level
decisions are in `../feed4meetingus/README.md`.

### No lockout by the system's own uncertainty (ruling M1, 2026-11-13, pending founder confirmation)

A slot is *uncertain* when every unretired credential of it has expired and
no fresh readback shows it connected: it is busy only because of an open or
unresolved marker (a leave not yet received) or a credential not yet retired.
When an entry finds no free slot:

- no uncertain slot: `too_many_devices` (policy), as before;
- an uncertain slot that a readback could free (every credential past expiry
  + F and every marker at least F old): Enter takes a fresh presence readback
  (single-flight and rate-limited per room and per person, as retirement).
  Slots the provider no longer shows get a readback absence in the
  connections document, which clears their markers (unresolved included) and
  turns the open sessions into `lost_leave` gaps; the user's credentials past
  expiry + F that are neither shown nor marked are retired; the entry then
  retries and reuses the freed slot. Only sessions the provider still shows
  keep a slot busy. The latest readback is stored, so entries within the
  readback interval reuse it instead of calling again;
- an uncertain slot no readback can free yet, a throttled readback or a
  failed one: the **service** refusal `presence_unavailable` (attempt
  `refused_service`, counts toward review), never `too_many_devices`.

The former caps `MaxOpenPerSlot` and `MaxGateMarkers` are gone: one marker per
slot bounds the gate.

## Later work (not in this package yet)

Recording holds (`held`), revocation and ejection, lifecycle close, extension
reconnection and epoch rollover, reconciliation of abandoned admissions and
of crash-abandoned `received` intents, binding `IntentRecovery` to a delayed
task, and participant briefs on the canonical Meeting (it gets contact ids
only: the room core has no Contactus contract).

## Tests

`dalgo2memory` with the Firestore profile, wrapped in a recorder harness that
fails any read after a write and any equal or prefix field paths in one
transaction, and records only committed writes (so tests can scan every
stored document); a `ctxDB` variant fails transactions on a cancelled context
as Firestore does. The provider is `internal/dailyfake` behind the real
`daily4meetingus` client. No Firestore emulator is used. The race detector
is unavailable on the build VM (no cgo); concurrency tests run with
`-count=30` instead. `review_test.go` holds the PR 77 review regressions;
`reconcile_test.go` and `connections_test.go` hold the PR 78 ones (lost-leave
and unresolved-marker lockout, order-independent markers and conflicts,
attribution through the credential log, and the deterministic `settled`
admission-read fault of ruling m5).
