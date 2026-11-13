# feed4meetingus: provider event inbox and connection facts

The generic provider-event feed of the meetingus group room. `Ingest`
verifies a webhook delivery, classifies it by room name, stores it durably
and idempotently, and then processes it. `Process` turns connection events
into connection facts through `room4meetingus.ApplyConnection`.
`Connections` and `FirstJoin` serve those facts to later tasks: attendance,
agenda and mentor presence.

The provider specifics sit behind `provider4meetingus.WebhookVerifier` and
`EventParser`. The Daily implementation is the single file
`daily4meetingus/webhook.go`, so a correction of the live format touches only
that file. The HTTP endpoint `room_provider_events` is in `api4meetingus`. It
is mounted only by `meetingus.ModuleWithRoom` when the room options include
`room4meetingus.WithProviderFeed`.

## Decisions (fail-closed where the documents are silent or conflict)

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
   - The endpoint answers 404 only to an unverified `NotOurs`. A verified one
     gets 200 `discarded`.
   - The signed verification envelope `{"test":"test"}` gets 200 in every
     configuration. Unsigned, it gets 401.
3. **Other-mode group room: refused.** A signed event of a `grpl-` room on
   the test feed, or of a `grpt-` room on the live feed:
   - is not stored and not processed;
   - is logged at ERROR;
   - gets 200 `discarded`. A provider retry can never fix it, and failing
     deliveries risk the provider disabling the webhook.
4. **Store first, then process. Processing failures are retried, not
   lost.**
   - An event that cannot be stored gets 503, so the provider retries.
   - An event that is stored but cannot be processed is still acknowledged
     (200). It stays `received` and `pending` for `Process` and
     `ListUnprocessed`. A duplicate delivery of a pending event retries it.
5. **Unknown room, epoch or identity is kept as `unmatched`, never
   dropped.** This overrides R3's "discard unknown room" in favour of the
   task brief.
   - An unmatched event stays `pending`, is retried by `Process`, and keeps
     its room's facts incomplete (`blocksRoom`).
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
   digest(account, payload SHA-256) when there is no id.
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
   - One session reported for two slot ids is a `conflict` gap.
10. **Attribution to an admission.**
    - A join is attributed to the slot's live (unretired) credential only if
      it is not older than the credential's not-before minus the token skew.
      This stops a late event of an earlier credential from marking a new
      admission.
    - The first attributed join moves the admission from `minted` to
      `joined`, keeping the earliest join instant.
    - A join on an admission that is missing, or not minted or joined, is a
      `join_unrevealed` anomaly.
11. **Join after close.** A join whose provider instant is at or after the
    gate's `ClosesAt` is recorded and flagged `join_after_close`, which makes
    the facts incomplete. Leaves after close are processed normally.
12. **Growth bounds.**
    - **Connections document.** It holds at most 256 sessions per alias
      (about 110 KB). Events of further sessions are only counted
      (`overflowEvents`), and the facts become incomplete.
    - **Gate markers.** At most 4 per slot and 200 per gate. Beyond either
      cap the alias gets one `unresolved` marker. That marker blocks every
      slot of the alias and its retirement, and no leave clears it
      (fail-closed; it is left for a reconcile task).
    - **Overflowed sessions.** Their markers follow their own join and leave
      directly. A leave of an overflowed session that arrives before its
      join can leave a stale marker. This is fail-closed: the slot stays
      busy.
13. **Completeness.** `complete=false` when any of these holds:
    - a connection event of the epoch's room is `received`, `unmatched` or
      `malformed`;
    - the gate holds an unresolved marker;
    - any alias has a gap (overflow, unknown join, unknown duration,
      conflict, or an anomaly);
    - a session is still open `LeaveGrace` (default 5 min) after `ClosesAt`,
      meaning a leave was lost.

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
| `ext/meetingus/providerInbox/{digest}` | `InboxRecord`: one provider event in neutral form. It holds `providerAt` and `receivedAt`, the state, `pending` (sweeper) and `blocksRoom` (completeness), plus the room it was applied to |
| `spaces/{s}/ext/meetingus/rooms/{id}/epochs/{e}/connections/{alias}` | `room4meetingus.ConnectionsRecord`: the alias's sessions |
| `.../epochs/{e}` (gate) `connections` | open-connection markers only |

`ext/meetingus/providerInbox` is a new root path. It needs a client-deny rule
in the Firestore rules (F36, sneat-firebase). Two single-field equality
queries are used: `pending == true` and `blocksRoom == room`.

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
- Binding a sweeper to `ListUnprocessed` + `Process`, including the retry
  cadence and how long an `unmatched` event is kept.
- The recording interlock and lifecycle close, which will consume the
  `deferred` events.
- A reconcile that clears unresolved and stale markers against a presence
  readback.
- Capturing the live Daily webhook format (questions 25–33).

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
  - an AST guard against wall-clock reads.
