# roomconsent4meetingus: recording consent of the group room (F24)

This package serves recording consent in a group room. It reads and writes
only through `consent4meetingus` (the domain) and `consentstore4meetingus`
(the Firestore store).

- `Consent` is the read path: one viewer's consent view. It writes nothing.
- `Ask` opens a request to record, for the series or for one call.
- `Answer` records the viewer's yes, no or withdrawal.
- `MayRecordNow` is the read side of the recording interlock, for F25.
- `WithdrawInTx` and `Withdraw` record a membership-end withdrawal for the
  host (`contract4meetingus.ConsentWithdrawer`).

The endpoints are in `api4meetingus`:

- `room_consent` reads the view;
- `room_consent_request` opens a request;
- `room_consent_answer` records an answer.

`meetingus.ModuleWithRoom` mounts them when at least one product binding has
a `Disclosure` source. They do not need a provider feed.

## Stored state

Everything is under `spaces/{space}/ext/meetingus/`.

| Path | What |
| --- | --- |
| `recordingConsents/{digest(product, series, user)}` | One person's stream head (`consentstore4meetingus`) |
| `recordingConsents/{…}/events/{seq}` | The stream's events and their annexes |
| `recordingConsentRequests/{digest(product, series)}` | The open requests of a series: at most one series ask and `MaxCallAsks` = 16 call asks |

The room's own records (`rooms/…`, `epochs/…`) are read, never written. A
meeting without a series is its own series: the series id is the meeting id.

## Decisions (fail-closed where the documents are silent or conflict)

These are this task's readings, 2026-11-13. All are pending founder
confirmation.

1. **Kind.** A disclosure has two kinds, `group` and `one_to_one`, as in the
   UI and the domain. The brief named four. What a prompt is about (the
   series or one call) is the ask's `scope`, not the kind. The disclosure's
   kind must equal the schedule's kind, or consent is unavailable.
2. **Hash.** The room computes the hash itself; the product never supplies
   it. The hash is SHA-256, in lower-case hex, over a canonical encoding
   (scheme `meetingus.consent-disclosure.v1`):
   - the encoding is `JSON.stringify` of
     `{facts, kind, locale, scheme, version, wordingId}`;
   - every object's keys are sorted;
   - strings are NFC-normalised and escaped as `JSON.stringify` escapes them;
   - fact values may be strings, booleans, or integers within ±(2^53 − 1);
   - a `oneToOne` fact must agree with the kind.

   The golden vectors are in `testdata/disclosure-hash-vectors.json`. They
   were cross-checked with node's `JSON.stringify` when written.
3. **Locales.** Each locale of a disclosure has its own hash, and a yes
   counts under the locale it was given in. Domain ruling 3 is read this
   way: changing any locale's text bumps the version, but adding a locale
   does not. A locale the disclosure lacks gets `wording_unsupported`. The
   view then has no disclosure but still lists `locales`. An empty locale
   means the disclosure's first.
4. **Version going down.** This fails closed:
   - a current version lower than any version asked, superseded or agreed
     to makes every yes stale (the domain);
   - the room refuses a new yes with `consent_unavailable`;
   - `MayRecordNow` says no.
5. **A yes must match the current disclosure.** All five fields (wording,
   locale, version, hash and kind) must equal the current disclosure's, or
   the yes is refused with `stale_disclosure` and nothing is stored. A yes
   must also echo the view's `basedOnSeq`, or it is refused with
   `state_changed`. This means a withdrawal the yes did not see always wins.
6. **The ask is stored lazily.** The ask event (its cause is the asker) and
   the yes are appended together, in the transaction of the first yes. A
   person who never says yes has an empty stream.
7. **Refusals and withdrawals are always accepted.**
   - A refusal or withdrawal against a stale or mismatched disclosure, or
     while the disclosure source is down, is stored with what the client
     sent (`Annex.Client`) and flagged (`mismatch`).
   - It is retried up to `consent4meetingus.MaxBlockingAttempts` times. A
     failure is `ErrBlockingNotPersisted`, which is HTTP 503
     `{"error":"not_persisted"}`; the client must retry.
   - It is rate-limited only when its person's last deciding event is not a
     yes, because then it reduces nothing.
   - The same body sent after a later yes is a new event, never a replay.
8. **Requests.**
   - A series ask lapses after `SeriesAskLifetime` = 14 days. A call ask
     lapses at the room's close (`EndsAt` + `ExtensionMinutes`).
   - Only the asker may replace an open ask, and only after
     `RequestCooldown` = 30 s (429 before that). Anyone else gets
     `request_open`.
   - The view shows a series ask in preference to a call ask.
   - Asking needs the `canRequest` right and a live connection; a cancelled
     meeting refuses with `not_allowed`.
9. **Rights.** `canRequest` and `canControlRecording` come from the
   product's `RecordingPolicy`, given the viewer's live connection. With no
   policy, or a failing one, both are false. `contract4meetingus.PeerOrMentorRights`
   is the suggested rule: a connected member of a peer group, or a connected
   mentor of a mentor-led group.
10. **No counts, and refused looks the same as unanswered.**
    - No view says who has not answered or who said no, or how many.
    - A participant's view of a room where someone refused is byte-identical
      to the view where they did not answer (tested).
    - `recording` is `waiting` exactly when a request is open and the room
      may not record now. Otherwise it is `off`. An empty safety set (a room
      not open yet) never records, so it shows `waiting`.
11. **The safety set (`MayRecordNow`).** It covers:
    - every unretired credential, superseded ones included;
    - every open admission;
    - every live connection the gate can map to a person.

    A live connection the gate cannot map, or `RecordingUnsafe`, makes the
    room unsafe. An unsafe room never records, whatever the answers. Any read
    failure is an error and grants nothing. The blocking count is server
    only.
12. **Reason-only views.** `not_found` (a stranger, an unknown product, or a
    product without a disclosure source) and `consent_unavailable` carry only
    their reason. A not-modified view is `{"notModified":true}`.
13. **Membership end.** The withdrawal's cause is the system with code
    `membership_ended`. Its command id is derived from the host's
    `RequestID`, so retries replay. `WithdrawInTx` runs in the caller's
    transaction, before any of the caller's writes on the same records.
14. **Rate limits** (per user, per minute): `consent` 60,
    `consent_request` 6, `consent_answer` 30
    (`room4meetingus.DefaultRateLimits`).

## Wire (UI ↔ server)

The UI types are in sneat-apps `libs/meeting/src/lib/room/meeting-consent.ts`.
The goldens are `testdata/consent-view-wire.json` and
`testdata/consent-answer-wire.json`. Each also pins the request body that
`api4meetingus` decodes.

| UI (`meeting-consent.ts`) | Server | Difference |
| --- | --- | --- |
| `IMeetingConsentDisclosure` | `disclosure` | Same fields, with `facts` as hashed. |
| `IMeetingConsentRequest.requestId?` | `request.requestId` | Always set. |
| `IMeetingConsentRequest.askedBy` (display name) | `request.askedBy` (contact id) | **Differs.** The host maps the id to a name; the server never sends names. |
| `occurrenceId`, `occurrenceStart` | `request.occurrenceId` (the meeting id), `request.occurrenceStart` (ms, UTC) | Same. |
| `MeetingConsentMine` `needed` | `mine` `answer_needed` | **Renamed.** |
| `series` / `call` | `yes_series` / `yes_call` | **Renamed.** |
| `no` | `no_series` / `no_call` | **Split** by scope. |
| `series-except-call` | `series_except_call` | **Renamed.** |
| `withdrawn` | `withdrawn` | Same. |
| (none) | `none` | **Added**: no request and no answer, or the stream cannot be read. |
| `recording` `unknown` | never sent | The server sends `off`, `waiting`, `starting`, `recording`, `stopping` or `failed`. Only `off` and `waiting` are produced until F25. |
| `canControlRecording` | `canControlRecording` | Same. |
| (none) | `canRequest`, `locales`, `reason`, `basedOnSeq`, `etag`, `notModified` | **Added.** |
| `IMeetingConsentAnswer {answer, scope{kind, occurrenceId}, occurrenceStart, disclosure}` and `IMeetingConsentWithdrawal` | `room_consent_answer {requestId, choice, basedOnSeq, disclosure}` | **Differs.** `choice` is flat. |
| Choice ids (yes, series scope) `series` / `call` | `yes_series` / `yes_call` | **Mapping.** |
| `no` | `no_series` (series request) or `no_call` (call request) | **Mapping.** |
| `withdraw-series` / `withdraw-call` | `withdraw_series` / `withdraw_call` | **Mapping.** |

The server takes the occurrence from the room, never from the body. A call
"no" with no known call is recorded as a series "no", and `recordedAs` says
so.

### Bodies

- `room_consent`: `{product, spaceID, meetingID, locale?, etag?}`. Answers
  with the view; the `ETag` header is set.
- `room_consent_request`: `{product, spaceID, meetingID, requestID, scope,
  locale?}`. `requestID` is the client's idempotency key (16 to 64
  characters). Answers with `{outcome: requested|refused, reason?, view}`.
- `room_consent_answer`: `{product, spaceID, meetingID, requestId?, choice,
  basedOnSeq, disclosure{wordingId, locale, version, hash, kind}}`. Answers
  with `{outcome: recorded|replayed|refused, reason?, recordedAs?, mismatch?,
  view}`.
- Errors:
  - 400 `invalid_request`;
  - 429 `rate_limited`, with `Retry-After`;
  - 503 `not_persisted` (a refusal or withdrawal was not stored);
  - 503 `service_unavailable`.

Refusal reasons:

- `consent_unavailable`
- `wording_unsupported`
- `stale_disclosure`
- `state_changed`
- `no_request`
- `scope_not_offered`
- `not_allowed`
- `request_open`
- `room_busy`
- `not_found`

## Not here yet

- Wiring `MayRecordNow` into the recording command (F25).
- The recording transport, playback and deletion.
- The `starting`, `recording`, `stopping` and `failed` states.
- Calling the membership-end withdrawer from the product's membership flow
  (the host wires it).
