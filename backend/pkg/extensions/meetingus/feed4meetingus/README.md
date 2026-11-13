# feed4meetingus: provider event inbox and connection facts

The generic provider-event feed of the meetingus group room. `Ingest`
verifies a webhook delivery, classifies it by room name, stores it durably
and idempotently, and then processes it. `Process` turns connection events
into connection facts through `room4meetingus.ApplyConnection`.
`ConnectionFacts`, `Connections` and `FirstJoin` serve those facts to later
tasks: attendance, agenda, mentor presence and the F19b gap handling.

**Launch gate:** the Daily webhook format below is provisional. Capturing the
live provider format (questions 25–33) must happen before launch; until then
every fact is evidence from a seeded format, and no gap is ever settled as
`complete` on the strength of it alone.

The provider specifics sit behind `provider4meetingus.WebhookVerifier` and
`EventParser`. The Daily implementation is the single file
`daily4meetingus/webhook.go`, so a correction of the live format touches only
that file. The HTTP endpoint `room_provider_events` is in `api4meetingus`. It
is mounted only by `meetingus.ModuleWithRoom` when the room options include
`room4meetingus.WithProviderFeed`.

## Decisions (fail-closed where the documents are silent or conflict)

Rulings M1–M3 and m1–m7 (review of PR 78, 2026-11-13) are **pending founder
confirmation**; each is marked where it applies.

1. **Daily format is provisional.** It is seeded from the legacy
   `daily4commitius/webhook.go`, not captured. Open questions 25–33 are in
   `daily4meetingus/testdata/README.md`.
   - Signature: `X-Webhook-Timestamp` in Unix ms, and `X-Webhook-Signature` =
     base64(HMAC-SHA256(base64-decoded secret, ts + "." + compact body)).
   - Secrets must be at least 32 bytes. The tolerance defaults to 5 min and
     may not exceed 5 min.
   - The compare is constant-time (`hmac.Equal`), and every configured secret
     is tried, so a rotation keeps the old and new secrets side by side.
   - `recording.ready-to-download` maps to `recording_stopped`.
2. **Every body is verified, including ones that are not ours.** For a body
   that names no generic group room, `Ingest` returns `NotOurs` with
   `Verified`, so the host dispatcher (F13) can apply R4.1 ruling 6.
   - The endpoint answers 404 to an unverified `NotOurs` and **409
     `{"error":"not_group_room"}`** to a verified one (ruling m7). A verified
     non-group event reaching this route means the provider's webhook URL
     points here instead of at the host dispatcher (F13): the non-2xx makes
     the provider retry and alert rather than have mentorship events
     silently dropped. **Deploy: the provider webhook URL must point at the
     dispatcher, never at `room_provider_events` directly.**
   - The signed verification envelope `{"test":"test"}` gets 200 in every
     configuration. Unsigned, it gets 401.
3. **Other-mode group room: refused.** A signed event of a `grpl-` room on
   the test feed, or of a `grpt-` room on the live feed:
   - is not stored and not processed;
   - is logged at ERROR;
   - gets 200 `discarded`. A provider retry can never fix it, and failing
     deliveries risk the provider disabling the webhook.
4. **Store first, then process. Processing failures are retried, not
   lost (ruling M2).**
   - An event that cannot be stored gets 503, so the provider retries.
   - An event that is stored but cannot be processed is still acknowledged
     (200), and a retry is scheduled through the injected `Retry` port
     (`room4meetingus.EventRetry`, carried in `ProviderFeed.Retry`; it will be
     bound to a delayed task). The default port schedules nothing and logs
     ERROR. The event stays `received` and `pending`. A duplicate delivery of
     a pending event retries it too.
   - `ListUnprocessed(ctx, after, limit)` pages over the pending events in
     order of receipt, with a cursor (`queue`: fixed-width `receivedAt` + `~`
     + id, present only while pending) and a limit of 1..500. Old unmatched
     events therefore cannot starve a newer real one.
5. **Unknown room, epoch or identity is kept as `unmatched`, never
   dropped.** This is a recorded **deviation from R3** ("discard unknown
   room"), confirmed by ruling M2.
   - An unmatched event stays `pending` and keeps its room's facts
     incomplete (`blocksRoom`). It is retried with backoff (1 min, doubling,
     capped at 1 h; `nextAttemptAt`, each retry scheduled through `Retry`)
     until `UnmatchedRetention` (default 48 h) after its receipt. `Process`
     before `nextAttemptAt` is a no-op.
   - After the horizon it becomes `expired_unmatched`: kept and flagged, no
     longer pending, still blocking its room (a manual gap).
   - "Unknown room" means no locator for (account, mode, room). "Unknown
     epoch" means the locator's gate is missing or names another room.
     "Unknown identity" means the user id is not an alias-slot of a
     participant, or the session id is invalid.
6. **Malformed signed group-room events are kept as `malformed`.** Only the
   parsed neutral fields are stored.
   - A malformed connection event keeps its room's facts incomplete for
     good, because nothing can fix it.
   - A malformed meeting or recording event is kept and does not block.
   - The Daily parser treats a connection event without `joined_at` as
     malformed.
7. **Meeting and recording events are `deferred`.** They are stored, with
   no behaviour yet; they are left for the lifecycle and recording-interlock
   tasks. Unknown provider types are `ignored`. Neither kind affects
   connection completeness.
8. **Dedup key.** The key is digest(account, provider event id), or
   digest(account, SHA-256 of the canonical body) when there is no id. The
   canonical body is the compacted JSON (the form the signature covers), so a
   re-spaced copy of a signed id-less body is a duplicate, not a second event
   (ruling m2). `payloadDigest` is over the canonical body as well.
   - An id reused with a different payload is a duplicate: the first is
     kept and an ERROR is logged.
   - A repeated report of the same session with a new id is idempotent at
     fact level, because the merge takes the minimum join and the maximum
     leave.
9. **Order independence.**
   - A session's join instant may come from its leave's `joined_at`, so a
     leave that arrives before its join is complete on its own.
   - A leave without `duration` uses the event time and is a
     `duration_unknown` gap.
   - Two reports of one instant more than 1 s apart are a `conflict` gap.
     The session keeps the minimum and maximum of every report (join, leave,
     slot), so the verdict is the same in every delivery order: 0, 0.8 and
     1.6 s is a conflict however they arrive (ruling m1).
   - One session reported for two slot ids is a `conflict` gap.
   - Gate markers are derived wholesale from the connections document after
     every event, never maintained incrementally, so they do not depend on
     delivery order either (ruling M1).
10. **Attribution to an admission.**
    - A join is attributed to the slot's live (unretired) credential only if
      it is not older than the credential's not-before minus the token skew.
      This stops a late event of an earlier credential from marking a new
      admission.
    - The first attributed join moves the admission from `minted` to
      `joined`, keeping the earliest join instant.
    - Without a live gate credential, the credential log (the slot's retired
      credentials) is searched for one that covers the join instant.
    - A join that no credential explains (none covers it, or only one
      retired as `not_issued`) is recorded and flagged `join_unattributed`
      (ruling m4). It is a manual gap, never counts as attendance (it is left
      out of the intervals and of `FirstJoin`), and does not move an
      admission.
    - A join on an admission that is missing, or not minted or joined, is a
      `join_unrevealed` anomaly.
11. **Join after close.** A join whose provider instant is at or after the
    gate's `ClosesAt` is recorded and flagged `join_after_close`, which makes
    the facts incomplete. Leaves after close are processed normally.
12. **Growth bounds.**
    - **Connections document.** It holds at most 256 sessions per alias
      (about 110 KB). Events of further sessions are only counted
      (`overflowEvents`), and the facts become incomplete.
    - **Gate markers.** At most one per slot of each participant: the
      earliest still-connected session of that slot, or, when a session past
      the 256 cap joined the slot after its last readback, one `unresolved`
      marker for that slot. No leave clears an unresolved marker (the
      overflowed session's leave cannot be matched); a presence readback does.
    - **No lockout (ruling M1).** A member is never locked out by the
      system's own uncertainty: when no slot is free only because of open or
      unresolved markers or unretired expired credentials, Enter takes a fresh
      presence readback (rate-limited as retirement is) and clears the markers
      of sessions the provider no longer shows. Only sessions the provider
      still shows count. A readback that fails or is throttled is the service
      refusal `presence_unavailable`, never `too_many_devices`. See
      `../room4meetingus/README.md`.
13. **Completeness and gap classes (rulings M3 and m3).**
    `ConnectionFacts` returns the intervals, `Complete`, a per-participant
    completeness map (`Participants`, by contact id) and every gap with its
    class, so F19b can act on each:
    - **(a) self-healing** — `pending`, `unmatched` (within the retention),
      `open_session` (a session still open before `ClosesAt` + `LeaveGrace`,
      default 5 min), `backlog` (more than 100 blocking events);
    - **(b) settleable** by a later readback or the analytics reconciliation —
      `lost_leave` (open after close + grace, or shown ended by a readback),
      `duration_unknown`, `join_unknown`, `overflow`;
    - **(c) always manual** — `conflict`, `malformed`, `expired_unmatched`,
      `join_unattributed`, and the other anomalies (`join_after_close`,
      `join_unrevealed`).

    `Complete` is false while any gap of any class exists, including a
    session still open. A gap of a participant makes that participant
    incomplete; a room-wide gap (an event that names no participant, or the
    backlog) makes every participant incomplete. `Connections` keeps its
    `(intervals, complete, error)` signature on top of `ConnectionFacts`.
    An epoch with no gate is `ErrUnknownEpoch`.
14. **Keys of the read API.** `Connections` is keyed by the product contact
    id of the participant entry of each alias (the participant the alias was
    first admitted as). A participant without connections is absent from the
    map. `FirstJoin` orders by provider instant, then receipt, then contact
    id.
15. **No secrets stored.**
    - Stored events hold neutral fields only: kind, ids, provider times,
      received time and digests. They never hold a display name
      (`user_name` is never read), a token, or the raw body.
    - Logs carry the account, room name, type and inbox id.
16. **Rate-limit carry-over (room4meetingus).** These are the brief's
    rulings, still awaiting founder confirmation.
    - A spent per-room budget is charged once per entry request, outside the
      tx1 retry loop.
    - It refuses with `rate_limited` (class `retry`, attempt state
      `refused_retry`, `reviewExcluded`). It is distinct from `room_busy` and
      never counts toward session review.
    - `room_enter` returns 200 with `retryAfter` (seconds) and a `Retry-After`
      header.

## Records (all client-denied)

| Path | Record |
|---|---|
| `ext/meetingus/providerInbox/{digest}` | `InboxRecord`: one provider event in neutral form. It holds `providerAt` and `receivedAt`, the state, `pending`, `queue` and `nextAttemptAt` (retries), `blocksRoom` (completeness), plus the room it was applied to |
| `spaces/{s}/ext/meetingus/rooms/{id}/epochs/{e}/connections/{alias}` | `room4meetingus.ConnectionsRecord`: the alias's sessions, overflow joins, per-slot readback absences and the latest readback |
| `.../epochs/{e}` (gate) `connections` | markers derived from the connections documents |

### Deploy notes (ruling m6)

- The existing client-deny rule on `ext/meetingus/**` already covers
  `ext/meetingus/providerInbox`; no new rule is needed.
- Queries: `queue > cursor ORDER BY queue` (single field) and
  `blocksRoom == room` (single-field equality). No composite index.
- Inbox retention: processed events are deleted 90 days after processing,
  by a later sweeper (recorded here, not built). Unmatched, expired and
  malformed events are kept.

## Transactions

`store` reads the inbox id, then writes the record if it is absent. `Process`
reads the inbox record first, then everything `ApplyConnection` reads (the
locator, gate, connections document and admission). Only after that does it
write: the connections document, the admission if it changed, the gate and
its credential-log entries if it changed, and the inbox record. All writes
are whole documents with distinct keys. Fact reads use one read-only
transaction.

## Later work (not here)

- The webhook dispatcher in sneat-go, F13: `/v0/commitius/webhook/daily/{mode}`
  must call `Ingest` and forward `NotOurs` bytes to the mentorship handler.
- Binding `Retry` to a delayed task, and a sweeper over `ListUnprocessed` +
  `Process` as the safety net.
- The 90-day sweeper of processed inbox events.
- The recording interlock and lifecycle close, which will consume the
  `deferred` events.
- Capturing the live Daily webhook format (questions 25–33): a launch gate.
- F19b: acting on the classified gaps (settling class (b) by readback or
  analytics, surfacing class (c) for manual review).

## Tests

- `dalgo2memory` (Firestore profile) runs behind the same recorder
  harness as `room4meetingus`, a copy in `harness_test.go`. Every feed
  transaction fails on a read after a write or on overlapping field paths.
- The provider is `internal/dailyfake`, which emits signed webhooks for
  every join and leave, including ejections, displacements and expiry.
- Covered cases:
  - signature cases;
  - duplicates;
  - every join/leave order for one and two devices;
  - a property test of random order with 1–3× duplication;
  - unknown room, epoch and identity;
  - deferred, ignored and malformed events;
  - 1,000 flapping join/leave pairs;
  - storage faults;
  - end-to-end Enter → join → `Connections` → leave → retirement;
  - concurrent deliveries (`-count=30`; no race detector, since the VM has
    no cgo);
  - an AST guard against wall-clock reads;
  - `review_test.go`: the PR 78 review probes P1–P6 as regressions
    (order-independent conflict, unresolved-marker and lost-leave lockout,
    whitespace dedup, 12 simultaneous joins with every deferred event holding
    a scheduled retry, unmatched backoff and expiry with cursor paging).
