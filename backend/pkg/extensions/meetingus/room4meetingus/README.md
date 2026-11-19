# room4meetingus: group room entry core

Reusable entry core for the meetingus group room. Products plug in through
`contract4meetingus` (`EntryAuthority`, `ScheduleSource`) and a
`facade4meetingus.RecordFactory`; the provider is reached only through
`provider4meetingus.Transport`. HTTP endpoints (`room_enter`,
`room_enter_status`, `room_state`) live in `api4meetingus` and are mounted only
by `meetingus.ModuleWithRoom(...)`; `meetingus.Module()` is unchanged.

## Stream-ended advisories

`StageStream.Ended(subject, room)` remains source-compatible but is an advisory
no-op: it neither removes stop targets nor sends a provider command. A delayed
or duplicate event from an earlier start can name the same room as a newer
start. Only the existing successful `StopStream` path retires local tracking.
A genuine natural end can therefore leave a redundant stop target; provider
refusals retain tracking and `ErrStreamNotCleared`, including Daily's currently
unmapped no-stream 400 response. No event ordering or provider completion is
inferred from this change.

This does not add start identity, storage, a reconciliation queue or a host
binding. Authoritative event correlation, uncertain-start retry policy,
same-provider-instance stop/restart races, durable recovery and single-writer
ownership remain separate pre-activation requirements. The controller still
uses only in-memory room tracking; it does not become a lifecycle coordinator.

## Records (all client-denied)

| Path | Record |
|---|---|
| `spaces/{s}/ext/meetingus/rooms/{product~meetingID}` | `RoomRecord`: current epoch, canonical meeting key; optional `stage` (below) |
| `.../rooms/{id}/epochs/{e}` | `GateRecord`: the serialisation point of an epoch (meeting key, room name, provider state, participants, open admissions, credential ledger, connections) |
| `.../epochs/{e}/admissions/{attemptID}` | `AdmissionRecord` |
| `.../rooms/{id}/revocations/{userID}` | `RevocationRecord`: the product revoked the person (C3); permanent for the meeting, across epochs |
| `.../rooms/{id}/attendees/{userID}` | `AttendeeRecord` (`c.Attendee`): `removed{at,by,reason}`, `consents.broadcast{answer,at,wording}`, `consentLog` (at most 10); AskStage sheet C, owner-approved in `owner-answers-20261114.md` (line 221). Created only when there is something to record, then updated field by field. Golden: `testdata/attendee-full.json`. CommittedMe never writes one |
| `.../epochs/{e}/credentialLog/{attemptID}` | `CredentialEntry`: a retired credential moved out of the gate (audit tail) |
| `.../epochs/{e}/connections/{alias}` | `ConnectionsRecord`: the alias's provider connection history, one `SessionFact` per provider session (written by `ApplyConnection`, see `feed4meetingus`) |
| `ext/meetingus/entryAttempts/{userID~requestID}` | `AttemptRecord`: the intent, written first, with the room it names (product, space, meeting) as data |
| `ext/meetingus/roomLocators/{digest(account,mode,room)}` | `LocatorRecord`: provider room name back to room and epoch |
| `ext/meetingus/roomSweeps/{digest(product,space,meeting,epoch)}` | `SweepRecord`: the lifecycle work queue, one per epoch with work due (F11) |
| `ext/meetingus/roomSweepsParked/{same id}` | `SweepRecord` with `parkedAt`: a queue row resting after `MaxSweepAttempts` failed sweeps (restored by Tick every `ParkedRetryAfter`, or by `RequeueParked`), or an invalid one (never restored automatically) |

**Stage (AskStage storage sheet C, owner decision 7, 2026-11-14; turn end approved 2026-11-15).**
`RoomRecord.stage` = `{onAir: [≤6 user ids], prompt?: {promptID, userID,
questionID, expiresAt}, turn?: {userID, promptID, endsAt}, rev, by, at}`,
exactly as in backstage `docs/askstage/STORAGE_SHEETS.md` Appendix C. It is
written only through `c.RoomStage` (`SetStageInTx` / `SetStage`, read with
`Stage`), which CommittedMe never calls, so a CommittedMe room is stored
with the same six fields as before (`TestRoomRecordWithoutStageIsUnchanged`).
A change replaces the whole stage, names the `rev` it read (a stale one is
`ErrStageConflict`), and needs a room someone entered (`ErrNoRoom`). The room
sets `expiresAt` = change time + 30 s and keeps it while the same `promptID`
is sent again (with the same person and question while it is the stored
prompt; otherwise `ErrStageTransition`). A new prompt may replace an
unexpired prompt for someone else at room level; AskStage step T8 enforces
no-unexpired-prompt before calling. A turn names someone on air and starts only by
accepting the open, unexpired prompt (T9, which clears it), ending within
`MaxTurn` (4 h); the running turn is carried unchanged. A new epoch carries
the whole stage over. Shape and these transitions are checked here; who may
change the stage is AskStage's (C3). To compose a stage change with attendee
consent or removal atomically, call `PrepareConsentInTx` and/or
`PrepareRemovalInTx` before `SetStageInTx`, then apply the prepared writes.
For consent and removal of the **same attendee**, use
`PrepareAttendeeChangesInTx` with both changes: it validates their room and
user match, reads one snapshot and prepares one attendee write. Initial
creation uses `Insert`, so separate stale preparations for an absent attendee
fail closed instead of replacing each other. Existing attendee fields are
updated individually; decline still stores no consent.
All reads precede writes; a failed apply rolls back the stage, attendee,
revocation and queued sweep together. Direct `RevokeInTx` still cannot follow
a stage write because it needs reads.

The attendee record uses the path and fields approved in the owner's
`owner-answers-20261114.md` (storage answer at line 221, consent timing at line 235):
`spaces/{space}/ext/meetingus/rooms/{product~meetingID}/attendees/{userID}`,
with `removed`, `consents.broadcast` and `consentLog` as listed above.
Broadcast consent is requested at **Offer to call in**; T9 is the later
prompt acceptance, not the consent request. Consent wording and caller-role
grant authority remain separate open decisions. These storage methods do
not grant roles, mount a host route or activate a provider.

The canonical `Meeting` (`spaces/{s}/ext/{product}/meetings/{meetingID}`) is
created through the product's factory when absent, with the session roster's
contact ids (`*` plus `{space}_{contactID}` per roster entry).

The root paths `ext/meetingus/entryAttempts`, `ext/meetingus/roomSweeps` and
`ext/meetingus/roomSweepsParked` are client-denied by the deployed rules
(sneat-firebase `firebase/firestore.rules:276-278`,
`/ext/{extension}/{collection}/{document=**}` with `meetingus` in the deny
list), and `spaces/{s}/ext/meetingus/rooms/{id}/revocations/**` by the
`module != "meetingus"` rule (`:168-178`); both verified by the PR 83
review on origin/main. The rules TEST (`firebase/tests/meetingus-private-paths.test.mjs`)
does not exercise these paths yet (sneat-firebase follow-up).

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
   after now at tx1 and in State unless it reaches the schedule edge or
   ends exactly with the speaker's verified turn (see "Short horizon"
   below; only "after now" at tx2/tx3), malformed contact id,
   kind the product binding does not admit (`ProductBinding.Kinds` defaults
   to member/mentor),
   `maxDevices` outside 1..`MaxDeviceSlot`, a
   room-only reason or an unknown reason from the product: all
   `authority_unavailable` (service).

   AskStage uses the contact’s Calendarius show role for host, moderator
   and speaker admission. A Space owner or admin without a role on the
   show may enter backstage as `organizer`. Hosting, moderating and going
   on air each require their own authorization. Meetingus records the
   admitted kind in `AdmissionRecord.kind` and the epoch gate’s participant
   `kind`. Other products choose the kinds their rooms admit.
   **Viewers** (`c.KindViewer`, askstage video-without-stream): a show
   binding (`Room: RoomShow`, config refuses it elsewhere) admits view-only
   viewers by listing the kind (`Kinds: append(c.ShowKinds(), c.KindViewer)`).
   A viewer's token is view-only (`TokenRequest.ViewOnly`: Daily
   `permissions.canSend` false, `start_audio_off` and `start_video_off`
   true); a viewer never passes `BroadcastGateInTx` and is never put on air
   (`OnAirLayout` lists them in `Removed`). Both judge a person by their
   latest minted admission's kind (`ParticipantEntry.CurrentKind`, written
   in tx3 when the credential is revealed, only when it differs from the
   first admission's `kind`; a failed mint or a tx3 refusal changes nothing).
   **Kind switch:** a binding that admits viewers allows one device per
   person (a decision with `maxDevices` other than 1 is
   `authority_unavailable`), so a person only ever has slot 1. An admission
   whose polarity (view-only or sending) differs from the person's latest
   revealed admission, or from any active credential of theirs (an
   unrevealed one included; `CredentialEntry.viewOnly`), takes slot 1 at
   once, without waiting for presence. Only its reveal (tx3) supersedes the
   other polarity's credentials on the gate; nothing is written to the
   connections document (no readback proved those devices gone), and tx3
   never reveals a credential superseded since tx2 (`checking_devices`).
   The new token's provider user id is slot 1's, so the provider
   (`enforce_unique_user_ids`) drops the old connection when the new one
   joins; a join both credentials cover is attributed to the active one
   (in any room: after a readback's slot reuse too). A switch's reveal
   supersedes every other credential of the person (`replaces`), so a
   refused switch never blocks the next one. Accepted (spec, no ejection):
   a person may still join with an older, still valid sending token after
   switching to viewer; the ledger attributes that join to the viewer
   credential, while the gate keeps them off air and out of broadcast.
   A first admission is `pending` on the participant entry until its
   credential is revealed: a pending person is never on air, never past the
   broadcast gate and not counted by `AdmittedPeople`. A show room holds 30
   connections (`p.MaxShowConnections`: 10 staff and stage plus 20 viewers). `Service.AdmittedPeople(ctx, subject)`
   counts the distinct people admitted across the room's epochs (AskStage's
   demo participants count).
   **A speaker is checked by the room itself** (show kinds): their own
   accepted, unexpired stage turn (`turn_required` otherwise) and a broadcast
   "yes" on their attendee record (`consent_required` otherwise), at every
   authorisation, so no product can admit a queued caller.
   A speaker's join credential expires by the end of the accepted turn.
   This gate restricts a speaker decision already returned by product authority;
   it does not grant the speaker role. Consent wording still needs owner approval:
   this gate checks the stored answer, not whether its wording ID is current.
   A later refusal prevents the next token; it does not revoke an already issued
   token or eject an active provider connection.
7. **Non-members cause no schedule read**, except an authority `opens_later`,
   for which the schedule is read only to show the opening instant (a broken
   schedule leaves the refusal without an instant).
8. **Schedule validity.** Other meeting id, empty revision, no opening,
   opening after start, end not after start, opening-to-end span over 23 h,
   extension outside 0..60 min, unknown session kind, a roster over 256
   ids or with a malformed id, or a per-room cap (`MaxConnections`) below
   zero or above the binding's room kind cap:
   `schedule_unavailable`. A nonzero `c.Schedule.MaxConnections` lowers the
   provider room's `max_participants` (AskStage: a demo room of 6); the
   epoch pins it (`GateRecord.MaxConnections`) and room creation and timing
   readback compare against the pinned value. A cancelled occurrence is `cancelled`.
9. **Window.** `now >= OpensAt` enters (T-5 exactly allocates); earlier is
   `opens_later` with zero provider calls and zero documents under the space
   (only the neutral intent; tested by scanning every committed write).
   New entries stop at the scheduled end: from `EndsAt` only a reconnect
   enters, during the informal extension (see "Lifecycle"); from
   `EndsAt + ExtensionMinutes` everything is `ended`. The provider room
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
    **Epoch rollover (F11 item 5):** the entry that finds a failed epoch
    closes it (`provider_failed`) and opens the next epoch under a new name
    (see "Lifecycle"). A non-ready result never overwrites a claim another
    entrant took over. Waiters poll the gate with read-only reads and open a
    read-write claim transaction only when the gate looks claimable.
12. **Re-check at tx2 and tx3** (authority and schedule again, in the
    transaction): admission deadline (`AdmissionTTL`, default 60 s, from tx1)
    -> `admission_expired`; earliest `validUntil` of all decisions ->
    `decision_expired`; contact or kind changed -> `not_found`; occurrence
    revision changed -> `moved`; gate not open -> its close reason (`ended`,
    `cancelled`, `moved`, `provider_unavailable`); provider not ready
    -> `provider_unavailable`. tx3 also re-checks a lowered `maxDevices`: with
    more live credentials than min(`maxDevices` at tx1, tx2, tx3) the token is
    not revealed (`too_many_devices`) and stays counted.
13. **Device slots** (superseded in part by rulings R2-M1/R2-M2, see
    "Device slots on presence readbacks" below). Limit = min(`maxDevices` at
    tx1, at tx2). A slot is busy while its credential is active (unretired,
    not superseded) or a connection for it is recorded open.
    Retirement needs expiry + F (expiry = the later of planned and
    provider-issued; F default 15 s), no recorded open connection, a
    readback that does not show the slot, AND confirmation (a leave, or a
    second readback `ConfirmInterval` later); "used and left" while unexpired
    is not enough; a failed readback retires nothing. **Provider calls stay
    bounded (review M2):** with no free slot, a request is decided in tx1,
    without an admission or a provider call, on the room's cached snapshot
    when one is younger than `ReadbackInterval` (default 5 s, 1..60 s);
    otherwise one readback per interval per room is taken (single-flight,
    shared by every member and `RetireCredentials`). The limiter and cache are
    per process.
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
one per slot, for the earliest session not ended (by a leave or a CONFIRMED
absence), or an `Unresolved` marker for a slot where a session past the 256
cap joined after the confirmed absence. `RetireCredentials` does not retire a
slot with a marker. Gap codes
carry a class (`GapClassOf`: self-healing, settleable, manual). The feed-level
decisions are in `../feed4meetingus/README.md`.

### Device slots on presence readbacks (rulings M1, R2-M1, R2-M2, R2-m1, R3-m1, R3-m2; 2026-11-13, pending founder confirmation)

**Two effects, split (R2-M1).** One presence response never retires a
credential and never removes a device from the recording safety set.

- **(a) Slot allocation** for the same person may proceed on ONE fresh
  readback that does not show the slot, once every blocker of the slot is
  decidable: each unretired credential past its expiry + token skew + F (no
  join it explains can be younger than F) and each marker's join at least F
  old. The old credentials are marked `supersededAt` (they stop holding the
  slot and stop counting toward the device limit) but stay unretired, so
  they remain in the safety set; the markers stay too. The connections
  document records the `Supersession` (slot, readback instant, the instant
  through which its sessions belong to the superseded devices).
- **(b) Retirement** (removal from the safety set) needs confirmation AND
  expiry + F as before: a leave event for every session the credential
  explains (`retiredBy: leave`), OR two readbacks at least `ConfirmInterval`
  (default 20 s, `WithConfirmInterval`, 5 s..5 min and at least the readback
  interval) apart that both leave the slot out (`retiredBy: readback`; the
  document's `Absent` instant is the earlier readback less F, and the slot's
  markers and open sessions go only then, as `lost_leave`). The readbacks of
  an unbroken omission run are kept per slot (`Omitted`, bounded); a readback
  that shows the slot ends the run.
  The slot id is shared by the old and the new device, so a superseded
  credential is not retired while the newer device on its slot is shown
  (fail-closed: it stays in the safety set until that slot is left out).
- **`superseded_live`.** A superseded device that reappears (a readback shows
  a session that joined before the supersession, or a session of it leaves
  after the supersession, or its join first reaches us after it) means the
  person had more live devices than allowed. It is derived from the document
  (so order-independent), reported as a manual gap, and the gate's
  `LiveSuperseded` makes `GateRecord.RecordingUnsafe()` true, for the
  recording interlock (F25) to treat the room as unsafe to record. A device
  the room knew of at the supersession and never hears of again is the
  lost-leave case, not this.
- **`retired_live` (ruling R3-m1).** A confirmed absence gets the same
  contradiction rule: a session that joined at or before the slot's
  `Absent` instant and is shown by a later readback (`RetiredShown`), or
  leaves after the absence's first readback (`Confirmed`) + skew, or is open
  and first reaches us after it, is `retired_live`: manual, and
  `RecordingUnsafe()` like `superseded_live`. Two omissions retire the
  device and free its slot, so a device they wrongly declared gone is the
  same "more live devices than allowed" case.
- **Supersessions are pruned (ruling R3-m2).** A supersession whose
  superseded credentials have all retired (the confirmed standard) is
  dropped from the document before the `MaxSupersessionsPerAlias` cap is
  applied; widening the last entry is a last resort for 64 supersessions
  with unretired credentials. 70 crash/rejoin cycles with every leave lost
  (honest presence) stay safe to record, with a handful of entries.
- **Unsafe only while unresolved (ruling R3-m2, pending founder
  confirmation).** `RecordingUnsafe()` holds a person only until a later
  confirmation shows only allowed devices: two readbacks at least
  `ConfirmInterval` apart, both after the contradicting fact (the readback
  that showed the device, its leave, or its join's receipt), that show no
  device the room took for gone (`CleanRun`, `Cleared`). A leave alone does
  not clear it: it proves that one device gone, not the others the same
  readbacks missed. The gap stays in the facts for good: a code whose source
  is dropped or superseded (a pruned supersession, a newer confirmed
  absence) is stored in `Anomalies`. While a person is unresolved,
  `RetireCredentials` keeps reading back (`retirable`) and the person stays
  in the readback set (`unsettled`). The alternative ruling, unsafe for the
  rest of the session, is one line (never removing an alias from
  `LiveSuperseded`).
- **A live contradiction clears only through `Cleared` (carry-over m2,
  F16b).**
  - A `retired_live` or `superseded_live` that is unresolved when a change
    makes it underivable from its sources is kept in `Contradicted`, as the
    latest instant per code and slot. Such a change is a newer confirmed
    absence, or a pruned or widened supersession.
  - It stays live, and `RecordingUnsafe()` stays true, until `Cleared`
    passes that instant. A newer absence never resolves it.
  - Omission readbacks of a slot taken at or before the slot's latest
    contradiction (derived or kept) are dropped before runs are paired. A
    readback taken before a device was shown to be live therefore never
    confirms a newer absence together with a later readback.
- **A retired device is not re-accepted within the limit (carry-over m3,
  F16b: documented, not implemented; the stricter behaviour is kept).**
  Re-instating a retired credential once a readback shows the member within
  the limit cannot be done safely with the facts the room holds:
  1. A retired credential has left the safety set, and its entry has moved
     to the `credentialLog`. Re-instating it would put back a credential
     whose expiry + F has passed, on evidence (point 3) that cannot tie the
     shown session to it.
  2. The device limit is the product's, given at each Enter and stored per
     admission (`AdmissionRecord.MaxDevices`; it may be lowered between
     Enters, and tx3 re-checks it). It is not on the gate. The readback path
     therefore has no single current limit to test "within the limit"
     against.
  3. A slot freed by the retirement may have been re-issued. The provider
     shows a slot id, not a device, so a shown session on that slot cannot
     be attributed to the retired device rather than to the new one.
  4. Presence lags by up to F. A readback that shows the member within the
     limit does not prove that the device the room took for gone is the one
     shown.

  So a wrongly retired device stays `retired_live`: manual, unsafe to
  record until `Cleared`, with the anomaly kept for good. The member's app
  re-enters and gets a new credential within the limit as usual. This needs
  a founder ruling to change.

**Refusals (R2-M2).** When every slot looks busy, Enter decides at once on a
presence snapshot of the room (no "wait until blockers are F old" rule):

- the snapshot SHOWS every slot connected: `too_many_devices` (policy);
- a slot is left out and decidable: admitted on it, as (a);
- otherwise the room is still finding out: `checking_devices` (class retry,
  attempt `refused_retry`, `reviewExcluded`, HTTP 200 with `retryAfter` and a
  `Retry-After` header like `rate_limited`), with the seconds until the next
  readback is allowed and the earliest slot becomes decidable. A readback in
  flight, or one that failed less than the interval ago, is also
  `checking_devices`;
- the readback itself failed: `presence_unavailable` (service, counts toward
  review).

**One snapshot per room (R2-m1).** The provider call is single-flight and at
most one per `ReadbackInterval` per room, and its whole result is cached for
that interval: every member (and `RetireCredentials`) is evaluated against
it, so another member's readback never causes a refusal. The cache is per
process.

**Bounded, not "never".** A member is not locked out by the room's own
uncertainty for longer than: the later of (i) the expiry + skew + F of the
credential of the slot that frees first (60 + 5 + 15 = 80 s after its mint
with defaults; 140 s at the 120 s token cap) plus one readback interval, and
(ii) the moment the provider stops showing a crashed device (a *provider
ghost*). With the leave delivered, expiry + F suffices (75 s). While the
provider shows the device the refusal is the policy `too_many_devices`, and
nothing the room measures bounds how long a crashed device stays listed:
**presence removal latency after a crash or tab close is added to the F02
capture list.** The member's app should retry automatically with the
`retryAfter` countdown.

## Agenda seams (F16b)

The agenda endpoints are in `roomagenda4meetingus`. That package lives
outside this one, because `feed4meetingus` imports this package and the
agenda needs both. This package adds the following, all additive:

- `ProductBinding.Agenda`: the product's optional `AgendaPlanSource`.
- `OpAgenda` and `OpAgendaAdjust` in `DefaultRateLimits`: per user 60/min and
  30/min. An injected limiter without them refuses them (fail closed).
- `Service.AuthorizeMember`: membership through the entry authority, without
  the entry window. Any product refusal returns `ok == false`, which the
  caller answers as a uniform `not_found`. An authority failure or a
  malformed decision is `ErrServiceUnavailable`.
- `Service.LimitUser`, `Service.Now`, `Service.Product`, `Service.HasAgenda`.
- `ReadOnly(tx)`: the ports' read-only view.
- `Location.Valid`, `ValidID`, `ValidRequestID`. `Location.Valid` (and every
  entry point that checks a Location) also requires a space id a space key
  accepts (`coretypes.ValidateSpaceID`), so no entry point reaches a key
  builder that panics: a space id with a hyphen, for example, is
  `invalid_request` (follow-up A4, 2026-11-13; fuzz-tested over every entry
  point that takes a Location).
- `GateRecord.AgendaPlan` (`PinnedPlan`, `PinPlan`, `PlanHash`) below.
- Consent seams (F24, `roomconsent4meetingus`): `ProductBinding.Disclosure`,
  `ProductBinding.Recording`, `Service.HasConsent`, and the rate limits
  `consent`, `consent_request`, `consent_answer`; follow-up A6 adds
  `ProductBinding.ConsentMemberStatusVisible` with `ProductBinding.Roster`
  (`New` refuses the flag without a disclosure source and a roster),
  `Service.HasConsentMembers` and `consent_members` (12/min per user).

### The agenda plan is pinned on the epoch (PR 79 B1, 2026-11-13, pending founder confirmation)

A product edit of the plan during a session (a turn length, a roster drop,
a voter list) used to rewrite the past: final slots changed and
`timelineVersion` went down. The plan is now pinned on the epoch's gate:

- Every entry reads the product's plan in its own read-only transaction
  AFTER tx1 admitted the requester and before tx2 (R3-m3: a non-member, an
  entry before the opening or any other tx1 refusal causes no plan read;
  decision 7 holds for the plan too). A failing or absent plan source never
  blocks entry and never yields `refused_service` (R2-M1, 2026-11-13,
  pending founder confirmation). On an error the entry logs at ERROR,
  carries no plan, keeps the gate's pin (or none) and is admitted as usual;
  the agenda then reports `plan_unavailable` until a pin exists
  (roomagenda4meetingus).
- tx2 (its admission and its refusal writes alike) puts the read on the
  gate as `GateRecord.AgendaPlan`: the plan's exact JSON (UTC
  instants, so nil and empty lists and every duration survive any store),
  its SHA-256 and `pinnedAt` = the instant the plan was read. Rules, checked
  with the transaction's own clock read just before its writes (the commit
  time, R2-m1):
  - no pin yet: the read pins, whenever it commits (the first entry after
    the start pins when nobody entered before it);
  - a pin exists: the read replaces it only while the commit-time clock is
    before `StartsAt` AND the read is newer than the pin (`pinnedAt`), so
    the latest read before the start wins and an older or straddling read
    never replaces it. From `StartsAt` the pin is frozen.
- A product without an agenda (`ProductBinding.Agenda == nil`) pins nothing.
- tx2, tx3 and every other gate writer read and write the whole record, so
  the pin survives them.

## Lifecycle (F11; rulings 2026-11-13, pending founder confirmation)

The lifecycle runs only when called: the host calls `Service.Tick(ctx)`
(no timers, no goroutines), and every entry and status call evaluates it
lazily. Gate states: `open` -> `closing` -> `closed`; the close reasons are
`ended`, `emptied`, `cancelled`, `moved`, `provider_failed`. Every transition
is appended to `GateRecord.Events` (`opened`, `closing`, `closed`, with the
reason and the instant).

- **Opening.** The room opens at `OpensAt` (T-5, the product's schedule).
  The epoch, gate and provider room are created by the first entry only: a
  session nobody enters makes zero provider calls and stores no room
  (`pg-empty-session-no-room`).
- **Work queue.** Each open or closing epoch has a `SweepRecord` whose `due`
  string (`product | UTC instant ~ id`) orders the queue. Each product's
  rows are one range of the single-field `due` index (no composite index),
  and Tick reads only the ranges of the products it is bound to. `Tick` sweeps, by the room
  clock, up to `TickBatch` (50) epochs that are due, within `TickBudget`
  (20 s; no sweep starts after it), and returns counts, `More` (work is
  already due again) and `NextDueAt` (the earliest remaining due instant,
  zero when nothing is queued). The host should call `Tick` again at
  `NextDueAt`, at once when `More`, and at least every minute.
  **Fairness (review M1):** a row that cannot be swept never blocks the
  queue. An invalid row is parked at once (moved to
  `ext/meetingus/roomSweepsParked/{id}`, ERROR log). A sweep that fails
  re-dates its row with backoff (`SweepRecord.Attempts`, 5 s doubling, 5 min
  cap) and after `MaxSweepAttempts` (8) parks it.
  **Unbound services and parked rows (review N1).** A service without a
  product's binding (an old revision during a rolling deploy, a flag that
  differs between instances, a second host on the database) never reads
  that product's rows, so it can neither park nor delay a live room. Scoping
  was chosen over re-dating such rows by 5 min without an attempt: with
  re-dating, an unbound sibling that ticks at least as often as the bound
  one keeps pushing the row out, and the room never closes (the ported
  review test fails exactly so).
  Parking is not permanent: Tick restores up to 10 rows a Tick whose
  `ParkedRetryAfter` (1 h) rest is over, for one sweep (attempts at 7, so
  one more failure parks them again). A permanently broken gate therefore
  costs about three transactions an hour, and one that recovered is swept,
  and closed if past its close, within the hour without an operator.
  `RequeueParked(ctx)` restores every parked row of the bound products at
  once, with attempts reset: the operator's action after fixing the
  cause. Failed sweeps have their own allowance
  per Tick (another 50), so they cannot take a real room's place. A swept
  row is never due again at once (at least `ReadbackInterval` later for an
  open epoch, a second for a closing one), so `NextDueAt` is never in the
  past while `More` is false. `Service.ParkedSweeps(ctx)` counts the parked
  rows for monitoring: any is an operational problem. An open epoch is due at least
  every `SweepInterval` (default 1 min, `WithSweepInterval`, 5 s..10 min), at
  `EndsAt`, at `ClosesAt`, when a credential becomes retirable, and during
  the extension every `max(ReadbackInterval, ConfirmInterval/2)`. A queue row
  whose gate is gone is dropped.
- **Extension (`pg-extension-*`).** From `EndsAt` to `ClosesAt` only a
  participant of the epoch (someone who entered it) may enter, and only while
  a presence snapshot shows another alias in the room (a revoked person never
  counts). Presence lags departures by up to `PresenceDepartureLag` (below),
  so a listed person may have left: one whose leave event has arrived (the
  session's `SessionFact.LeaveAt` in their connections document) does not
  count (review 2 minor 1); an open connection marker counts at once.
  **Ruling (pending owner confirmation):** without connection facts (no
  webhooks) the listing is trusted, so a reconnect can be admitted up to
  ~45 s after the last other person left; that window admits a reconnect,
  never a new person, and the room then closes by the emptiness rule. A
  listing over one page (`KindTruncated`) reads as everyone shown. A throttled snapshot is
  `checking_devices` (retry later), a failed one `presence_unavailable`; a
  never-entered person or an empty room is `ended`. **Ruling:** the spec says
  "reconnect while another participant remains"; "participant" is read as
  "anyone the snapshot shows", fail-closed on the snapshot.
- **Emptiness.** Two empty readbacks at or after `EndsAt`, at least
  `ConfirmInterval` (20 s) apart, with no entry under way (an open admission
  before its deadline, or an unretired credential before its expiry + skew +
  F), close the epoch `emptied`. A readback that shows someone resets the
  run. Before `EndsAt` an empty room stays open and re-enterable until the
  end. Lost leaves are healed by the sweep's readbacks (the R4.1 retirement
  rules), so a stale marker never keeps a room open.
- **Deadline.** At `ClosesAt` the epoch closes `ended` for everyone. An entry
  that finds an open epoch past its own `ClosesAt` closes it in its tx1
  (lazy close) and queues it due now. `State` never writes: it derives
  `closing` from the instant.
- **Close.** `closing` refuses every entry (also an entrant between its
  transactions: the provider claim, tx2 and tx3 re-read the gate). The sweep
  then reads presence, ejects every session (best effort: deleting the room
  ends every connection, Daily measured 2026-11-13 `no-room` within 1.3-1.7
  s, and presence lists departed sessions, so `not_live` is expected), deletes
  the provider room and reads it back: only a readback that finds no room
  finishes the close (`closed`), retires every remaining credential
  (`room_closed`, moved to the credential log; at most 400 per transaction,
  the rest on the next sweep a second later, under Firestore's 500-write
  limit) and removes the queue row. An epoch whose room was created under
  another provider account or mode gets no provider step at all (ERROR
  log, `LastFailure: account_mismatch`): a 404 from this account proves
  nothing about the other one. Any
  failure (delete transient or permanent, readback failure, the room still
  present) keeps `closing` with `Cleanup.Attempts`, `LastFailure` and a
  backoff (5 s doubling, at most 5 min); the next due sweep repeats it. A
  creation claim still held, or a create with an unknown outcome (which
  keeps its claim), delays the cleanup to the claim's end. An epoch
  whose provider room was never claimed closes without a provider call. A
  closed epoch is never re-entered.
- **Moved or cancelled (item 2; review M4 ruling 2026-11-13, pending owner
  confirmation: a move never cuts a live call).** Before the room opens (no
  epoch) it follows the schedule: entry and `State` answer from the current
  schedule (`opens_later` with the new opening, or `cancelled`). After
  opening, every sweep of an open epoch reads the product's schedule in its
  transaction:
  - a **cancelled** occurrence closes the epoch `cancelled` (unchanged: a
    live call ends);
  - a **moved** occurrence (a new revision) while the epoch is live (open,
    before its `ClosesAt`) does NOT close or re-time it: the sweep records
    `GateRecord.PendingRevision`, and entry, `State` and the deadline keep
    the live epoch's own revision and times until it closes normally
    (`ended` at its `ClosesAt`, or `emptied`). Moved back to the epoch's
    revision, nothing is pending. Then the new revision behaves as a new
    occurrence: `opens_later` until its opening, and the next entry from
    then on creates epoch N+1 with a new provider room name
    (`RoomRecord.CurrentEpoch` = N+1; the old locator stays for late
    provider events). An entry that finds the live epoch past its deadline
    with a move pending closes it (`ended`) and opens epoch N+1 in one
    transaction.

  A schedule that cannot be read, or is invalid, changes nothing (a schedule
  outage never closes a room). Bounds (fail closed): no new epoch inside the
  new occurrence's extension (`ended`), and at most `MaxEpochs` (8) epochs
  per room (beyond that `provider_unavailable`, logged at ERROR). A
  cancelled epoch is never re-opened. A new occurrence revision after the
  epoch ended or was cancelled opens a new epoch at its new time (the old
  room is never re-entered). The close reason `moved` is no longer produced
  (kept for stored records).
  **Product port** (`contract4meetingus.RoomLifecycle`, implemented by
  `*Service`):
  - in the transaction that moves or cancels the occurrence, BEFORE its own
    writes: `ScheduleChangedInTx(ctx, tx, c.ScheduleChange{Subject,
    Revision, Cancelled})`. A cancellation, or a move of a room that is not
    live, queues the current epoch due now. A move of a live epoch returns
    `*c.RoomOpenError` (`errors.Is(err, c.ErrRoomOpen)`, `.ClosesAt`) and
    writes nothing: the product should refuse the move ("the session is in
    progress until ClosesAt") in its own transaction;
  - or, after its commit, `ScheduleChanged(ctx, subject)` (sweeps at once;
    a live epoch records the pending revision, informational only).

  **Open owner question (review 2 minor 6):** a move is refused whenever the
  epoch is open, from the first Join press (about T-5) until `ClosesAt`,
  even with nobody connected, so a late mentor cannot push an empty session
  by 10 minutes. A possible rule: allow the move when a fresh readback shows
  nobody and no credential is usable, and close that epoch as `moved`. Not
  implemented: refusing is the fail-closed choice until the owner rules.

  Without either, the change is found by the next sweep (at most
  `SweepInterval` later) or by the next entry.
- **Presence is conservative (Daily, measured 2026-11-13).** A join shows in
  presence within 0.4-0.8 s; a departure (exit, tab closed, offline) stays
  listed for 28.8-33.6 s, and one user id can be listed up to 3 times
  (rejoins, displacement). `PresenceDepartureLag` (45 s: 11.4 s over the
  worst measured case; the fake lists departures for 34 s, just over it, so
  tests run at the edge) is that bound. So a readback that leaves a person
  out proves they are gone; one that shows them proves nothing for 45 s. No
  rule reads presence as a live count. A listing over one page (a member
  churning one token lists every displaced connection; the client accepts
  96 entries) is not a failure: the partial list comes with `KindTruncated`
  and the room reads it as everyone shown (no slot freed or confirmed,
  never empty, nothing retired, another participant remains, no confirmed
  ejection reopened; logged). `State` alone reads it as unknown presence
  (the label then offers Join); entry still applies the rules above.
- **Credentials and the close (Daily, measured 2026-11-13).** A token's
  `exp` is checked only at join: a production token (no
  `eject_at_token_exp`) stays in the call past its `exp` (seen at +90 s);
  an expired token is refused at join; a token can be reused in a second
  tab before `exp`, which displaces the first (`enforce_unique_user_ids`).
  So "no credential is usable after the close" holds because the close
  DELETES the provider room (every connection gets `no-room`, and no token
  can join a deleted room), not because tokens expire. The decision
  horizon (`validUntil`) bounds when a token can be *used to join*, not how
  long a joined call lasts. **Interim ruling (coordinator, 2026-11-13,
  pending owner confirmation): `eject_at_token_exp` is NOT set.** Tokens
  are 60-120 s entry tokens, so it would cut every call within two minutes;
  the room's `exp` with `eject_at_room_exp` already ends calls at
  `ClosesAt`, and revocation is handled by the ban, the watch and entry
  refusal.
- **Not yet qualified against real Daily: ban durability after a call
  ends.** Whether a ban outlives the call session is unknown; the fake
  forgets bans when the last connection ends (pessimistic). Interim ruling
  (coordinator, 2026-11-13, pending owner confirmation): not a launch
  blocker, because entry refusal never relies on a ban (the revocation is
  read in tx1, tx2 and tx3), confirmation waits until the person's last
  credential is unusable, and a later listing re-opens the ejection. One
  real-Daily check is still worth recording (ban during a call, the call
  empties, rejoin with the same unexpired token); it changes no code.
- **Revocation (C3, item 3) is an admin misconduct removal only (spec
  D-310; ruling 2026-11-13, pending owner confirmation).** Departure from
  the group, a removal vote and a funding refusal are NOT revocations: they
  are the `EntryAuthority`'s answer for NEW entries, and a member who
  departs during a session is not ejected: they stay connected until they
  leave (`pg-room-departed-during-session`). The product reports a
  misconduct removal through `RoomLifecycle.RevokeInTx(ctx, tx,
  c.Revocation{Product, SpaceID, MeetingID, UserID, Reason})` inside its
  mutation (BEFORE its writes: it reads the room and the revocation), or
  `Revoke(ctx, r)` after its commit (which also sweeps the room at once,
  best effort). It writes `rooms/{id}/revocations/{userID}` and queues the
  current epoch due now; it works before the session (no room yet: only the
  document) and during it.
  - **The uniform reason (ruling, pending confirmation).** The revocation's
    `Reason` is what the room answers the person from then on, on every
    path: tx1, tx2 and tx3 of an entry (a token minted before the revocation
    is never revealed), entry status and `State` (the same answer as an
    authority refusal with that reason; `not_found` gives exactly the
    non-member answer). Allowed: `revoked_misconduct`, or empty /
    `not_found` (the room does not say why); anything else (for example
    `suspended_for_funding`) is `ErrInvalidRequest`. A stored reason outside
    that set answers `not_found` (still refused). A second revocation keeps the
    first. **Ruling:** a revocation is permanent for the meeting (all
    epochs); there is no reinstatement in this package.
  - **Ejection.** Every sweep of an open epoch reads the revocations of its
    participants (one read each, in the lifecycle transaction). A revoked
    participant gets an `EjectionEntry` and a `revoked` event; the sweep's
    provider step bans the alias (`BanAlias`: every device slot, which also
    disconnects it). A ban that fails backs off (5 s doubling, 5 min cap)
    and is retried by Tick. A ban answered 404 means no call is in progress
    (Daily records nothing then: the banned user joined normally
    afterwards), so it is neither done nor a failure: the person is watched
    (`IdleAt`) and banned as soon as a readback shows them. The provider's
    ban is never relied on: every entry refuses a revoked person. A
    readback taken after the ban (or the 404) that leaves the alias out
    confirms the ejection once no credential of theirs can still be used to
    join (expiry + skew), and retires their credentials (`revoked`). A
    readback that still shows them within `PresenceDepartureLag` of the ban
    proves nothing (presence lags); one after it bans again after a
    backoff. A confirmation due when the readback is throttled or failed is
    re-dated to the throttle wait or a backoff, never "now" (review M2). A
    confirmed ejection whose alias a later readback shows again is reopened
    and banned again. An epoch that never had a provider room
    confirms at once with no provider call. A close confirms every pending
    ejection (the room is deleted). A revoked person who never entered the
    epoch needs no ejection.
- **Concurrency.** Every lifecycle change is one read-write transaction on
  the gate and its queue row (all reads first, whole-document writes);
  concurrent ticks, sweeps and entries agree on exactly one `closing` and one
  `closed` event (tested with `-count=30`).

- **Epoch rollover and reconnect (item 5).** An entry rolls the room over
  to epoch N+1 (new provider room name, same `RoomRecord`) when the current
  epoch closed and its occurrence moved (above), or its provider room failed
  (a different room under its name); a failed epoch closes
  (`provider_failed`) in the same transaction and its cleanup is queued due
  now. A room that ended,
  emptied or was cancelled never rolls over. Rollover is refused in the
  extension (`ended`) and past `MaxEpochs` (`provider_unavailable`). A
  reconnect (a dropped device, a network loss, a rollover) always goes back
  through entry and gets a new token; a token never outlives the decision's
  `validUntil` nor the epoch's `ClosesAt` (decision 14), so no credential
  survives a close or a lapsed decision for longer than the room allows.
- **Device slots (item 4, `pg-two-devices`).** A person enters on up to
  `maxDevices` devices (the product's decision; 2 for a group member), each
  on its own slot. A further device is refused `too_many_devices` (policy)
  only when every slot is CONFIRMED connected, `checking_devices` (retry)
  while it cannot tell yet (rulings R2-M1/R2-M2). **Interim ruling
  (coordinator, 2026-11-13, on the presence lag; pending owner
  confirmation):** a slot presence shows is confirmed only by an open
  connection (a join event with no leave event for the shown session) or by
  a listing in a readback taken at least `PresenceDepartureLag` after the
  person's device check (review 3 D1): the first `checking_devices` of an
  attempt sequence opens a challenge on the gate (`GateRecord.Challenges`,
  one per person; dropped on their admission, on a `too_many_devices`
  answer, and `ChallengeTTL` = 90 s after it). A listing proves only that
  the device was connected at some time within the lag before the
  readback, so only a readback that late proves it was connected after the
  person pressed Join elsewhere; how long the device has been in the call
  proves nothing. A listed session whose leave event is recorded
  (`GateRecord.Shown[].Left`) never confirms. Until then the answer is
  `checking_devices` with `retryAfter` at most the lag, so a person who
  closes a tab and reopens within ~45 s waits instead of being refused. Wire shape (unchanged
  fields): `{"outcome":"refused","attempt":"refused_retry","reason":
  "checking_devices","class":"retry","retryAfter":45}` plus `Retry-After`;
  the UI waits and enters again with a new request id, and never offers to
  disconnect another device. **Ruling:** there is no
  "Continue here?" displacement: a further device never ejects, bans or
  supersedes a connected one; a slot frees only by the retirement rule (a
  leave or two readbacks, after expiry + F). The post-expiry eject of the
  member's own stale slot stays a product decision (below).
  "Newest device wins" was rejected: it contradicts `pg-two-devices` (the
  first two stay connected) and the no-displacement ruling.
  **"Duplicate user_id" (Daily) under this server** (facts established by
  review 3; for the UI copy). The provider user id is `alias-slot`: one
  alias per person per epoch, one id per device slot, and every entry gets
  its own credential on a free slot; a further device is refused before
  any token exists. Daily therefore sees one user id on two connections
  only when the SAME slot is used twice: (a) the same credential used by two
  connections within its 60-120 s lifetime (a second tab or device handed
  the same token, or a client reconnect opening a new session while the
  old one is still listed); (b) the supersede path re-issuing a slot a
  readback left out, which happens only after the old credential's expiry
  plus skew, so it collides only if Daily lets the old device's connection
  resume without a fresh token (still unqualified). Two different devices
  that each press Join never share a user id. Re-entry ("rejoin here") is a
  new entry under the slot rules: admitted on a free slot with the other
  connection left connected, or `checking_devices` / `too_many_devices`.
  It never disconnects or displaces another connection: the server never
  issues a token for a slot presence shows busy.

### Host and product surface (F11)

| Who | Calls | Contract |
|---|---|---|
| Host (sneat-go) | `meetingus.NewRoomModule(opts...)` | Additive: `.Config` is exactly `ModuleWithRoom(opts...)`; `.Room` is the `*room4meetingus.Service` |
| Host | `Room.Tick(ctx) (TickResult, error)` | Sweeps up to 50 due epochs by the room clock (within 20 s); call again at `NextDueAt`, at once while `More`, and at least every minute (cron or delayed task; the test clock calls it after travelling) |
| Host | `Room.ParkedSweeps(ctx) (int, error)` | Alert when non-zero: queue rows resting after repeated failed sweeps (`TickResult.Parked` counts this Tick's parkings). Tick retries each about hourly on its own; returns to 0 once they sweep |
| Host | `Room.RequeueParked(ctx) (int, error)` | Operator action once the cause is fixed: every retryable parked row of the bound products is due at once, attempts reset |
| Host | `Room.InvalidSweeps(ctx) (int, error)` / `Room.PurgeInvalidSweeps(ctx)` | Alert when non-zero: parked rows no service can ever sweep (a bug or a hand-written row; never retried). Inspect, then purge to clear |
| Host | `Room.StaleSweeps(ctx) (int, error)` | Alert when non-zero: queue rows over 1 h past due, of any product: a product no running service is bound to (its rows are invisible to every Tick), or Tick not running |
| Host | `Room.SweepRoom(ctx, loc) (SweepOutcome, error)` | One room now (optional) |
| Host | give `Room` to the product as `contract4meetingus.RoomLifecycle` | |
| Product (CommittedMe) | `RoomLifecycle.ScheduleChangedInTx(ctx, tx, c.ScheduleChange{Subject, Revision, Cancelled})` | In the move or cancel transaction, before its writes; on `errors.Is(err, c.ErrRoomOpen)` refuse the move (`*c.RoomOpenError.ClosesAt` says until when) |
| Product | `RoomLifecycle.ScheduleChanged(ctx, c.Subject)` | After a committed move or cancel: a cancel closes a live room; a move of a live room waits for its normal close |
| Product | `RoomLifecycle.RevokeInTx(ctx, tx, c.Revocation)` / `Revoke(ctx, c.Revocation)` | ONLY for an admin misconduct removal (D-310), with `Reason: revoked_misconduct` (or empty / `not_found` to not say why); in (before its writes) or after that mutation |
| Product (AskStage) | `RoomAttendees.PrepareRemovalInTx` / `PrepareConsentInTx` (read only), then the product's own reads and writes, then `AttendeeWrite.Apply(ctx, tx)`; or `Remove` / `SetConsent` in their own transaction | Removal (T11) writes the revocation exactly as `RevokeInTx` does (first kept, epoch queued) plus `removed`, whose `at` and `reason` are the revocation's; the revocation stays what entry enforces. Consent (Offer to call in): `yes` and `withdrawn` are stored; `declined`, a withdrawal of nothing and a repeat store nothing; every change is accepted; past 10 entries the log keeps the first and the newest nine |
| Product | `EntryAuthority` refuses the person's NEW entries from the moment they departed, were voted out or were refused funding | Never a revocation; the room never ejects them (`pg-room-departed-during-session`) |
| Rules (sneat-firebase) | client-deny for `ext/meetingus/roomSweeps/**`, `ext/meetingus/roomSweepsParked/**` and `spaces/{s}/ext/meetingus/rooms/{id}/revocations/**` | Denied by the deployed rules (`firestore.rules:276-278` and `:168-178`); the rules test should name these paths (follow-up in sneat-firebase) |

`TickResult`: `swept`, `transitions`, `closed`, `ejected`, `retired`,
`failures`, `deferred` (failed sweeps re-dated), `parked`, `restored`
(parked rows put back after their rest), `nextDueAt`
(zero: nothing queued), `more`.

`room_state` additions (all `omitempty`, earlier fields unchanged; golden
`api4meetingus/testdata/room-state-lifecycle-wire.json`):

| Field | Type | Meaning |
|---|---|---|
| `state` | `not_open` \| `open` \| `closing` \| `closed` \| `cancelled` \| `moved` | The room's lifecycle for this person; omitted for a refusal before the room is considered (`not_found`, a revocation, a product policy reason) |
| `endsAt` | RFC 3339 | The scheduled end; from it until `closesAt` only reconnects enter |
| `retryAfter` | whole seconds | Until the room opens (`not_open`, `moved`) |

`roomtest` gains `Schedule.Move(revision, d)`, `Schedule.Cancel()` and a
`Lifecycle` fake (`RoomLifecycle` recorder with `Fail`, `ReadThrough`,
`ScheduleChanges`, `Revocations`, `InTxCalls`). Provider eject, delete and
ban failures are injected through `internal/dailyfake` (`Inject`) and the
room tests' counting transport.

## First-call contracts (2026-11-13)

### Intent recovery: `SettleIntentFailure`

`WithIntentRecovery` stays required. When the entry intent cannot be
written, the hook gets an `IntentFailure` and Enter answers 503. The
failure now also carries `UserID` and `Role` (additive), and its `At` is
the press: the room's clock when Enter began, before the intent write, not
when that write failed. The room owns the rest:

```go
func (s *Service) SettleIntentFailure(ctx context.Context, f IntentFailure) (StatusResult, error)
```

What the host does:

1. In `RecoverIntent`, only enqueue a delayed task whose payload is the
   `IntentFailure` as received (a named task keyed by `AttemptID` makes a
   repeat harmless). Never call `SettleIntentFailure` there: storage is down.
2. In the task, call `SettleIntentFailure(ctx, f)`.
   - `nil` error: done. The result is the recorded attempt.
   - `ErrServiceUnavailable`: retry later with backoff. Storage, the
     authority or the schedule is still unavailable, or the decision is
     malformed. It is also returned when the intent may still be in flight
     (see below) and when `At` is ahead of this instance's clock by at most
     `MaxRecoverySkew` (1 min).
   - `ErrInvalidRequest`: drop the task. The failure is malformed, the
     product is unbound, the request id is already used for another room, or
     `At` is more than `MaxRecoverySkew` ahead.
3. Never write an attempt, a review fact or "verified" yourself. Never set
   `RequesterVerified`: a failure claiming it is refused as invalid. Never
   alter the failure: the user must be the user part of `AttemptID` and the
   role must be `participant`.
4. The payload is not signed, so the room cannot tell a forged failure from
   a real one. The task handler must not be reachable by clients (for
   example, an authenticated queue push only), and its payload must come
   only from the room's `RecoverIntent` call. A forged payload could write a
   counted `refused_service` for any member. A replay of a real failure is
   harmless (idempotent).

What the room does, in ONE transaction (all reads before the one write; one
document written, so no field-path conflicts). It first reads the attempt:

- A terminal attempt (admitted or refused) is returned unchanged, without
  asking the authority. This covers a repeat of the task and a client that
  retried the same request id.
- A `received` attempt younger than the work timeout plus the settle
  timeout may still be in flight: `ErrServiceUnavailable`, nothing written.
- An older `received` attempt that never reached an admission (the failed
  write committed after all, and nothing ran it) is settled as below, in
  the same record.
- An older `received` attempt bound to an admission is returned as
  `received` (`nil`). It is left to the later reconciliation of abandoned
  admissions (see Later work).

To settle, the room judges the press at `At` through the same functions as
an entry's first transaction (tx1), so the two cannot drift. A parity test
runs one scenario table through both. The checks are: the product's
`EntryAuthority` (with `MinDecisionHorizon`), the schedule and window, the
final seconds, a revocation, and the room and its current epoch as they
were at `At`. A missing room during the extension is `ended`. A gate that
had closed before `At` gives its close reason (`cancelled`, `moved`,
`ended`). A gate that closed after `At` was open then. Past the scheduled
end, a person who never entered the epoch is `ended`: participants only
grow, so "not one now" means "not one then". What depends on the room's
load at that moment (devices, gate capacity, the request budget) cannot be
rebuilt and is not judged.

| At the press | Stored attempt | `reviewExcluded` (as tx1) |
|---|---|---|
| Admissible (verified) | `refused_service`, `storage_unavailable` | false: counts (the failure stopped an admissible person) |
| Refused by the product (`EntryAuthority` policy reason) | `refused_policy`, that reason | true |
| Revoked | `refused_policy`, the revocation's reason | true |
| Decision about another space, outside the window (`opens_later`, `ended`), final seconds, room or gate refusal | `refused_policy`, that reason | false (`refused_policy` already keeps it out of review) |
| Schedule malformed, room on another provider account | `refused_service`, `schedule_unavailable` or `provider_unavailable` | false |
| Authority or schedule unreadable, decision malformed or too short | nothing | (unverified: retry later) |

`room_enter_status` for that request id then answers the stored state, and
a retry of the same request id gets the same refusal (the client starts a
new request id). It writes only the existing `AttemptRecord` at its
existing path, with the existing fields (`receivedAt` is `At`, the press).
No new collection, document or field.

### Short horizon for speakers and the original roster

A speaker’s product authorization may end exactly with their accepted turn.
Meetingus verifies the turn holder and deadline in the room before applying
this exception. A different product deadline must satisfy the usual horizon.
When the turn leaves less than `MinTokenRemaining` to join, entry returns
`turn_required`.

A product may bound a person's permission at the scheduled end (CommittedMe:
the original roster). The room's edge is the scheduled end (new entries stop
there); during the informal extension, the edge is the close. A decision is
long enough when it is valid for `MinDecisionHorizon` (60 s) or through the
edge, whichever comes first. So the final minute is no longer
`authority_unavailable`, which forced review.

- A press from the edge minus 60 s (inclusive) to the edge minus 30 s is
  admitted. The token expires exactly at the edge, never after the room's
  close.
- A press in the last 30 s (less than `MinTokenRemaining` left) is the
  POLICY refusal `ended`, decided in tx1 before anything is allocated. No
  token could give the client time to join.
- A press shortly before the last 30 s (for example at the edge minus 31 s)
  passes tx1. If the provider step then takes long enough that less than
  30 s would be left, tx2 or tx3 refuses `ended` after the admission was
  written and, for the first entrant, after the provider room was created.
  No token is revealed. The provider room is the meeting's room either way
  and closes with it.
- tx2 and tx3 name `ended` (not `decision_expired` or `token_too_short`)
  when the end is what binds.
- `State` is unchanged: in the last 30 s it still shows the room open, with
  Join, while Enter answers `ended`. A client treats a policy refusal as
  final, so this costs one authority call and one stored attempt per press,
  not a retry loop.

After its bound, the product must refuse (`ended`), not return an expired
decision.

## Later work (not in this package yet)

Recording holds (`held`), reconciliation of abandoned admissions and
of crash-abandoned `received` intents, the host's delayed task for
`IntentRecovery` (see `SettleIntentFailure` above), and participant briefs on the canonical Meeting (it gets contact ids
only: the room core has no Contactus contract).

Faster rejoin after a crash (r3 recommendation; both are **product
decisions**, not built):

- **Post-expiry eject of the member's own stale slot**, behind a "You're
  connected on another device; continue here?" prompt: eject the sessions a
  snapshot shows on the member's own slot once every credential of that slot
  is past expiry + skew (such a token can no longer admit a rejoin, so an
  ejected ghost cannot come back); a later readback that no longer shows it
  frees the slot. This turns the provider-ghost wait into about the expiry
  floor. Never before expiry: `Eject` does not prevent a rejoin with a
  still-valid token, and `Ban` would block the shared `alias-slot` user id.
  F02 must verify that an ejected client with an expired token cannot rejoin.
- **A 40 s token lifetime option** (tx3 needs at least 30 s left), saving
  about 20 s of the rejoin floor.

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
admission-read fault of ruling m5); `review3_test.go` the r3 ones
(`retired_live`, pruning, resolution by two clean readbacks, `RetryKey`, and
the deterministic `joinEpoch` read fault of R3-m3).

100% coverage is checked per line, not by the rounded total: run the
coverage of the touched packages 20 times and grep each profile for a block
with count 0 (`awk '$NF==0'`); none may appear in any run (R3-m3).


### Recovering a known show after a restart

The host supplies an authorized show subject to `StageStream.RecoverKnownLocation`.
In one read transaction, Meetingus checks the room, every allocated epoch (up to
eight), its configured provider account and mode, and each reciprocal locator.
Only after every check succeeds does it request a stream stop for each exact
room. Missing or inconsistent records keep Start and Sync blocked on this
coordinator until an explicit retry succeeds. Success counts confirmed stop
requests, including rooms that were already idle. Ordinary group rooms and
private follow-ups are excluded from recovery. The host owns discovery of
affected shows and coordination between processes using the same provider.

### Optional product turn expiry

`ProductBinding.TurnExpiry` is nil by default. An installed trusted
`contract4meetingus.TurnExpiryPreparer` prepares the full product-owned expiry
in the supplied transaction: all reads before writes, no nested transaction,
no provider calls. The expected snapshot is detached and fenced by current
epoch, stage revision and turn identity. The resulting stage removes only the
expired caller and turn, preserves the prompt and other on-air people, advances
the revision once and attributes the automatic action to the owning extension
ID. The product must independently verify its accepted identity and prepare its
other owning writes; this hook grants no user or Calendar authority.

For opted-in products, a stage mutation carrying a turn queues immediate work
atomically. Sweep consumes that trigger and persists the minimum remaining gate
and turn deadline. Immediate preparation preserves eligibility by commit, not
identical minimum timestamps across independently prepared plans. A restart
before the first Tick still leaves ready work. Future deadlines are computed by
Sweep, and a consumed past key is not retained as a busy loop. Closed or missing
provider gates cannot discard a matching current turn's product cleanup.

A stage and attendee mutation sharing the same epoch queue must use
`RoomStageAttendeePreparer.PrepareStageAndAttendeeChangesInTx`. It prepares one
combined write-only, once/error-cached `StageWrite`, including one queue write.
Do not Apply independently prepared queue-owning plans together: duplicate
whole-document queue paths are not composable. Standalone APIs remain available;
there is no public suppression switch or hidden transaction-pointer cache.

`SweepOutcome.CleanupPending` and `TickResult.CleanupPending` explicitly report
committed safety cleanup with unresolved product cleanup. They are not durable
retry targets: after Turn is removed, the epoch queue has no user/prompt
correlation. Resolving that case autonomously remains a separate owning design
gate. Infrastructure failures roll back and retain the turn for existing sweep
backoff and parked-row recovery. No new queue payload or stored fields are added.

Host product binding, authenticated Tick scheduling, cadence/lateness and
monitoring remain required. A due row alone is not precise wall-clock execution.
This source does not claim provider disconnection, token invalidation, durable
unknown-outcome cleanup, or production activation.
