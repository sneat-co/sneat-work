# Provider fixtures (PROVISIONAL)

No Daily account existed when these were written. Every fixture is marked
`"provisional": true`: it was built from the frozen `daily4commitius` seed code
and its tests plus Daily's public documentation as remembered, NOT captured
from the live API. Secrets are stripped (the key is never in a fixture; the token
is the fake's JWT-shaped `fake.{payload}.sig-1`). Real captures from the live verification task
replace these files; until then they pin only what the client sends and the
fake serves.

Format: `{provisional, name, request{method,path,body}, response{status,body}}`.
Paths are under the base URL (`http://127.0.0.1/v1` in tests; production is `https://api.daily.co/v1`).
Room URLs use the test room host `fake.daily.test` (production: the account's `*.daily.co`).

## PROVISIONAL assumptions (each is a question for live verification)

Rooms
1. Create-room body: are `name`, `privacy`, `properties.{exp, max_participants,
   eject_at_room_exp, enforce_unique_user_ids, enable_recording,
   enable_transcription_storage, permissions}` the accepted names, and is a JSON
   boolean `false` accepted for `enable_recording` (documented values are strings)?
2. Does GET room echo `config.enable_recording` as `""` (or `false`) when disabled,
   or omit it? The client fails closed: absent, null or anything else reads as
   recording ON, so `EnsureRoom` would report a mismatch.
3. Does GET room always include `exp`, `max_participants` and `eject_at_room_exp`,
   and omit `enforce_unique_user_ids` when false (read as false)?
4. When `permissions` is absent from GET room config, are Daily's defaults
   presence on, send on, receive base on, and NO admin right for participants?
   The client accepts absent `permissions` but rejects a present object with any
   admin right (`canAdmin` true or a non-empty array), or presence/send/receive.base
   not true. Is `canAdmin` a boolean or an array, and is `canReceive` `{base: bool}`?
5. Is `enable_transcription_storage` echoed (false/absent) on GET room?
6. Is a duplicate room name answered with 400 or 409 (client reads both back)?
7. Is the room URL exactly `https://{account}.daily.co/{name}` (host pinned by
   configuration, no query)?
8. Does an update (`POST /rooms/:name` with only `properties.exp`) change just the
   expiry and keep every other property, or must the full property set be sent?
   Is there an upper bound on `exp`? (We refuse more than 24 h ahead ourselves.)
9. Does `exp` with `eject_at_room_exp: true` eject everyone at the instant, does an
   updated `exp` move that instant, and does an expired room disappear (404 on GET
   and DELETE) or PERSIST (fake knob `WithExpiredRoomsRetained`)? If it persists,
   does a `POST /rooms/:name` with a new `exp` reopen it? The client reads the room
   before extending and refuses an expired one either way, but the answer decides
   whether a closed epoch can ever be resurrected by anything else.
10. Does `DELETE /rooms/:name` answer 200 `{deleted, name}`, and 404 when absent?

Tokens and devices
11. Meeting token body: are `room_name`, `user_id`, `nbf`, `exp`,
    `is_owner`, `enable_recording`, `enable_recording_ui`, `start_cloud_recording`,
    `auto_start_transcription`, `permissions` accepted, and is the reply
    `{"token": ...}`? We send NO `user_name` (the app labels tiles from its own
    roster keyed by alias): is a token without a display name accepted, and what
    does Daily show for such a participant? What is the `user_id` length/charset
    limit? We send `{alias}-{slot}` = 32 + 1 + up to 2 = 35 chars of `[A-Za-z0-9_-]`
    and pin `MaxProviderUserIDLen = 36` (PROVISIONAL guess).
    Does a token with `hasPresence:false` hide the participant from presence (the
    client never asks for it; the fake refuses it)?
12. Is a token valid only in `[nbf, exp)` at join, and is omitting
    `eject_at_token_exp` / `eject_after_elapsed` correct so token expiry does not
    eject a connected participant? Can a token be reused for reconnects until `exp`?
13. Is a token minted for a room that does not exist accepted, and is a token for
    another room refused at join?
14. DEVICE IDENTITY (fake knob `WithDuplicateUserBehaviour`, default refused): with
    `enforce_unique_user_ids: true`, what does a SECOND join with the same
    `user_id` do: is it refused, or does it displace (eject) the earlier session?
    Does it count against `max_participants` once or twice? The plan's fallback
    (unique ids off, count presence against leases) applies if neither works.
15. Is `max_participants: 12` enforced per connection so a 13th is refused?

Presence, eject, ban
16. Does `GET /rooms/:name/presence` return `{total_count, data: [{id, userId,
    userName, room, joinTime (ISO-8601), mtgSessionId}]}`? Does it page (the client
    refuses a page whose `total_count` differs or that exceeds 24 entries), and does
    `room` appear in each entry? What does it answer for a room that does not exist
    (the fake answers 404)?
17. Eject: does `POST /rooms/:name/eject` with `{"ids": [session ids]}` end exactly
    those sessions and answer `{"ejectedIds": [...]}`? Does a plain eject allow an
    immediate SDK auto-reconnect?
18. Ban: does `POST /rooms/:name/eject` with `{"user_ids": [id], "ban": true}` eject
    the user and refuse every later join of that `user_id`, including with a freshly
    minted token and including SDK auto-reconnect with the old token? How long does
    a ban last, and does it survive a room expiry update?

Errors
19. Is 429 accompanied by an integer-seconds `Retry-After` header?
20. Do 401 and 403 both mean a bad key? Which statuses besides 408 and 5xx signal an
    unknown outcome for a mutation?

Hard-wired choices to confirm (not questions of shape)
21. Room names `grpl-`/`grpt-` + 40 base64url chars (45) are accepted by Daily
    (the seed's mentorship names are 32 chars). One client per mode only touches
    names of its own mode.
22. Does the recording lifecycle (start, stop, in-flight states, failed stop) have an
    observable provider state separate from `enable_recording` room config? The fake
    keeps an explicit recording state machine (off, starting, recording, stopping,
    unknown) that is never reflected in room config, presence or tokens; the port
    has no recording method yet.
23. `BanAlias` bans slots 1..99 in three requests of 33 `user_ids` each: is that
    batch size accepted, and is a ban idempotent?
24. Is the meeting token a JWT whose payload (unpadded base64url JSON) carries the
    standard `exp` claim in Unix seconds, equal to the `exp` we sent? The client
    reads the ISSUED expiry from that claim (the room's credential ledger keys
    retirement on it) and treats a token without a decodable `exp` as an
    unknown outcome: it is never revealed and stays counted.

Webhooks (seeded from the legacy `daily4commitius/webhook.go`, not captured;
fixtures `webhook_*.json`, implementation `../webhook.go`)
25. Signing: is `X-Webhook-Signature` the standard base64 of HMAC-SHA256 keyed
    with the base64-DECODED webhook secret, over `X-Webhook-Timestamp` + "." +
    the compact JSON body? Is the timestamp Unix milliseconds? Is the compact
    form exactly Go's `json.Compact` of the bytes sent (key order and number
    formatting preserved)?
26. Verification: is the envelope sent when a webhook is created exactly
    `{"test":"test"}`, and is it signed like every other delivery?
27. Envelope: is every event `{"version":"1.0.0","type","id","event_ts",
    "payload"}` with `event_ts` in Unix seconds (with a fraction)? Is `id`
    stable across retries of one event (the inbox deduplicates on it)?
28. `participant.joined`/`participant.left`: is the room in `payload.room`,
    the token's `user_id` echoed unchanged, `session_id` the presence session
    id, `joined_at` Unix seconds, and `duration` (left only) seconds since
    `joined_at`? Is `joined_at` present on every left event? The parser treats
    a missing `joined_at` as malformed and a missing `duration` as an unknown
    leave instant.
29. Does an ejection, a displacement by a duplicate `user_id`, and a room
    expiry each produce a `participant.left`? (The fake emits one for each.)
30. Recording: which event types end a recording? The parser maps
    `recording.ready-to-download` to "stopped" and reads
    `payload.recording_id`; is `recording.stopped` a separate type?
31. Meetings: `meeting.started`/`meeting.ended` carry `payload.meeting_id`
    and `payload.room`?
32. Retries: how often and for how long does Daily retry a delivery after a
    non-2xx, and does it disable a webhook that keeps failing (the endpoint
    answers 200 to everything verified it will never accept)?
33. Accounts: is one webhook (one secret) configured per Daily domain, and
    can two secrets be active during a rotation? The verifier accepts several
    secrets per account.

Live streaming (`stream.go`, `stream_events.go`; shapes from Daily's public
REST reference, read 2026-11-14; no fixtures until the real-account run). The
scripted probe `live-stream-probe.sh` asks questions 34-43 in one run
(sneat-apps#3585; it makes real calls, so tests and CI never run it). It
refuses to run under xtrace, takes `CALL_ROOM` only as
`^grouptest-[a-z0-9-]{1,40}$` and builds request paths only from validated
parts; prints only each call's HTTP status and the provider's `error` code
(Daily's documented error types, else `unlisted`), never a response body; builds every body with `jq` from the environment; sends
`"maxDuration": 600` on every start; and its exit trap stops the call room's
stream (with and without a body) and deletes its own room.

**GATE: no host wiring (no endpoint, no command caller) may use
`LiveStreamer` until this probe has run and question 34 is answered "only the
selected sessions are broadcast", with sanitised evidence recorded here.**

Evidence for question 34 (and 35, 41). The in-call steps need two test
cameras, A and B, told apart by picture AND sound (each shows and says its
letter), and an operator who watches the RECEIVED stream at the destination.
The probe runs four phases on one stream and asks after each for a y/n,
printed as an `EVIDENCE` line:

| Phase | Selection sent | Counts as evidence only if |
|---|---|---|
| start | A | A seen and heard; B NOT seen and NOT heard |
| update | A+B | both seen and heard (updates apply at all) |
| update | A | B gone from picture AND sound; A still there (a caller taken off air) |
| update | B | A gone from picture AND sound; B there (the first person removed) |

Question 34 is answered "only the selected sessions are broadcast" only when
all four lines read as expected, with the probe output (statuses and
`EVIDENCE` lines only) and the operator's note of how long each change took
to show recorded here. Any `n` keeps the gate closed and selects a q34
fail-closed option. What the probe CANNOT show: how fast or in what order
the provider applies rapid updates, and whether a timed-out update can take
effect after a later one (Sheet C, U11); behaviour with more than two
sessions or at six on air; whether excluded people still appear in a
recording or in another composition; whether audio of an excluded person can
leak during the switch (the operator sees only what the 20-second watch
catches); ejecting a running connection.

**Later step: a clip played into the stream** (owner decision 6, approved
2026-11-15: backstage `docs/askstage/VIDEO_QUESTIONS_SHEET.md`, Sheet V6;
inside the same $15 cap, `grouptest-*` rooms, the unlisted YouTube test
stream, no recording; about 5 streamed minutes, about $0.08). Run it after the
q34 phases, in the same call:
1. The host's test page joins the call, plays a 20-second MP4 into a track
   (`captureStream`) and sends it with `startCustomTrack`. Set `CLIP_SESSION`
   to that page's session id.
2. The probe puts only `CLIP_SESSION` on air (`V6-clip`), then A again
   (`V6-back`), and asks for a y/n after each.
3. Evidence: on the received stream the clip is seen AND heard, A and B
   (backstage) are not, and the picture switches back to A.
4. If any answer is `n`, run the probe again with the host page sharing a
   browser tab with its sound instead of the custom track (same
   `CLIP_SESSION`).

If both fail, the owner chooses: clips play on the AskStage page only, or
wait (the sheet's "If it fails"). The probe does not drive the host page.

Operator notes: never set a `PS4` that names a secret (bash expands it for
the first traced line, before the probe can refuse xtrace). The retry
"without `maxDuration`" after a 400 is a real start with no duration cap
until the exit trap stops it.

34. HIGH RISK, PRIVACY: start `POST /rooms/:name/live-streaming/start` sends
    `{"instanceId": ..., "rtmpUrl": "{url}/{key}" (an array for several),
    "layout": {"preset": "custom", "composition_id": "daily:baseline",
    "composition_params": {...}, "participants": {"video": [...], "audio": [...]}}}`.
    Daily's REST schema for the `custom` layout lists only `preset`,
    `composition_id`, `composition_params` and `session_assets` with
    `additionalProperties: false`; `participants` is documented for daily-js
    only. Two failure modes: Daily answers the WHOLE start (and every update)
    with 400, so no stream starts; or Daily IGNORES the field, so EVERY camera
    and microphone in the call is broadcast, including people never put on air.
    (Update sends the same layout WITHOUT `composition_id`; see item 44.)
    The probe must start AND update with one selected and one unselected
    session and confirm on the received stream that the unselected one is
    absent. If the field is rejected or ignored, FAIL CLOSED (do not just drop
    `participants`): (a) a REST-settable selection through `composition_params`
    if the baseline composition offers one; else (b) for one person on air,
    `{"preset": "single-participant", "session_id": ...}`; else (c) refuse to
    stream from the server and start the stream from the host's client
    (daily-js), where `participants` is documented. If it IS honoured: are its
    values SESSION ids (as Presence returns) or user ids? The adapter refuses
    Daily's group selectors (`*`, `owners`, `local`) as on-air ids.
35. Is `text.content` with `showTextOverlay: true` and
    `text.align_vertical: "bottom"` the right way to draw the on-stream mark, and
    does it render the emoji and the two spaces of `🎙️ AskStage.tv  @channel`?
36. Which answer means "this account cannot live stream" (plan or feature off)?
    The client maps 403 to `KindStreamingNotAllowed`; a 400 with a specific
    `info` would stay `KindInvalidRequest`.
37. What do start / update / stop answer for a room with no call in progress
    (the client reads 404 as "no call"; stop treats it as success), and does a
    second start while streaming answer 400?
38. Does a refused stream key arrive as `streaming.error` with an
    `rtmp-error ... 'publish' cmd failed` message, and a single dropped
    destination as `streaming.warning` with `details.endpoints`
    (`ClassifyStreamEvent`)?
39. Update `POST /rooms/:name/live-streaming/update` with only `layout`: does it
    keep the destinations? (Changing destinations needs stop + start; Daily's
    add/remove-endpoints work only on named room `streaming_endpoints`, which
    would store the key at the provider, so they are not used.)
40. Stop with no stream running: PARTLY ANSWERED by the AskStage rehearsal of
    2026-11-19: every stop with no stream running answered 400 (the worker
    retried ~15 times). `StopStream` now treats a 400 `invalid-request-error`
    whose `info` says nothing is streaming (`notStreaming` in `stream.go`) as
    success; any other 400 stays `KindInvalidRequest`. STILL OPEN: the exact
    `info` wording was not captured (the client discarded error bodies), so
    the match is by meaning; record the real text here at the next run.
    Callers SHOULD retry `StopStream` on `KindUnknownOutcome` so a lost answer
    does not leave a stream running and billing.
41. Instance id: every call names one fixed instance per room,
    `instanceId` = UUIDv5(URL namespace, "meetingus-live-stream:" + room), so a
    start retried after an unknown outcome cannot open a second stream (the
    domain default allows 2). The stop page documents no body: does stop accept
    `{"instanceId"}` and stop exactly that instance (a 400 here would surface as
    `KindInvalidRequest`, never as silent success)? Does a second start on the
    same instance answer 400 ("already streaming") or restart it? Rule for
    callers until answered: after `KindUnknownOutcome` on start, call
    `StopStream` (or wait for `streaming.started`) before retrying.
42. ANSWERED by the AskStage rehearsal of 2026-11-19: REST start reads
    `endpoints[].endpoint` as the NAME of a room `streaming_endpoints` entry
    and answers 400 `invalid-request-error` "... endpoints are not found on the
    streaming_endpoints field on room properties" for a URL, with every
    layout. The same start with the destination in `rtmpUrl` (a string), the
    `custom` / `daily:baseline` layout with `participants`, `instanceId` and
    `maxDuration` answered 200 `{"status":"sent"}`, the stream reached the
    RTMP receiver, and stop with `instanceId` answered 200. Destinations now
    go in `rtmpUrl` (an array for several). Daily's daily-js docs warn against
    sensitive values in `rtmpUrl` because a browser call exposes them; this
    call is server-to-server, and the key is still never stored, logged or
    sent as a room property. When the in-call start answers 400, the probe
    retries once without `maxDuration` and once without `layout.participants`;
    if either succeeds it names that field as refused and stops (FAIL CLOSED).
43. `maxDuration`: every start sends it (the port's
    `StreamStart.MaxDuration`, default `DefaultStreamMaxDuration` = 3 h,
    bounds 1 min..4 h, whole seconds), so a lost or refused stop costs at most
    that long rather than Daily's 15000 s default. Does REST accept it on
    start, and does the stream end when it expires? The probe answers only the
    first half: the second needs an operator to keep one stream running past
    its 600 s and watch the destination, which the probe does not do (its
    trap stops every stream on exit).

44. ANSWERED by the AskStage rehearsal of 2026-11-19 (attempt 3 and two
    direct probes): `POST /rooms/:name/live-streaming/update` with
    `layout.composition_id` answers 400 `invalid-request-error` "layout.composition_id
    can only be set in a start* call, not on update", at +0 s, +1.5 s, +4 s
    and +8 s after a 200 start. Every stage sync therefore failed and
    `StageStream` stopped the stream within a second of starting it. The same
    update WITHOUT `composition_id` (preset `custom`, `composition_params`,
    `participants`) answered 200 `{"status":"sent"}` at every delay and the
    RTMP receiver kept publishing. `UpdateStream` now omits `composition_id`;
    the stream keeps the start's `daily:baseline` composition.
    ANSWERED for item 34 by rehearsal attempt 4 (same day, this driver): one
    continuous 1 min 43 s stream across 14 updates. The recording's colour
    and tone markers show the caller added by an update in picture and sound
    within about 1.3 s, and removed by the update after their transfer in both
    within about 0.2 s. The same person in the private room was never in the
    broadcast, and host and co-host stayed throughout. So `participants`
    applies on update without `composition_id`, and an update that removes a
    session drops it from the received stream.

## Answered by the first real Daily run (2026-11-13)

Source: the qualification run report
(`~/.wb/reports/cm-peer-groups-park/daily-qualification-20261113.md`,
server-client section). `ban_no_call.json` and `eject_not_live.json` are
built from the shapes it reports. They stay marked `provisional` because
they are reconstructed from the report, not raw captures.

- 2: `enable_recording: false` reads back as `""`; `enable_transcription_storage`
  is absent; `permissions` comes back as sent (`EnsureRoom` passes).
- 9: past `exp` (with `eject_at_room_exp`) everyone is ejected with the same
  client error as a moderator eject; GET is then 404 but DELETE still 200
  `{"deleted":true}` (the fake models both). A deleted room ends every
  connection (`no-room`).
- 13/14: `enforce_unique_user_ids` DISPLACES: the older connection of a user
  id is ejected ("Duplicate user_id") when a newer one joins. The fake's
  default is now `DuplicateDisplaces`.
- 16: presence shape holds; a join shows within 0.4-0.8 s, but a departure
  (exit, tab closed, offline) stays listed for 28.8-33.6 s, and one user id
  can be listed up to 3 times. The client de-duplicates by user id (latest
  join) and accepts 96 entries per page (more, or a total above the page,
  is the partial list with `KindTruncated`); the fake lists an ended connection
  for `DefaultPresenceLag` (34 s, just over the worst case).
- 17: eject answers `{"ejectedIds":[...]}` with only the sessions it ejected:
  a stale id gives 200 `{"ejectedIds":[]}` (`eject_not_live.json`). The
  client returns `KindNotLive` when any id sent was not ejected.
- 18: an in-call ban ejects and refuses a fresh-token rejoin; a ban while
  no call is in progress is 404 ("does not seem to be hosting a call
  currently", `ban_no_call.json`) and records nothing: the user then joined
  normally. Whether a ban outlives the call session is not known; the fake
  pessimistically forgets bans when the last connection ends.
- Tokens: without `eject_at_token_exp` a connection stays past the token's
  `exp` (seen at +90 s); an expired token is refused at join; a token can be
  reused in a second tab before `exp` (the first is displaced).
