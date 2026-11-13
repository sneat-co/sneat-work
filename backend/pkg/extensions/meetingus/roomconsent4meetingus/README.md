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
| `recordingConsents/{…}/calls/{digest(occurrence)}` | The stream's decisive call summary for one call (the head carries the series half) |
| `recordingConsentRequests/{digest(product, series)}` | The open requests of a series: at most one series ask and `MaxCallAsks` = 16 call asks |
| `recordingConsentHolds/{digest(product, meeting, user)}` | A person's held refusals and withdrawals in one meeting (decision 7) |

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
     `{facts, kind, locale, occurrence?, scheme, textDigest?, version, wordingId}`;
   - `occurrence` is `{id, start}` (start in UTC, RFC 3339, microseconds),
     present only in a **call** prompt's hash: a call prompt names the
     call's date and time, so what was disclosed includes them (PR 81 B1).
     A series prompt names no one call and its hash has no occurrence, so a
     series "yes" survives a call being moved;
   - `textDigest` is present only when the product gives one
     (`ConsentDisclosure.TextDigests`, per locale, 64 lower-case hex);
   - every object's keys are sorted;
   - strings are NFC-normalised and escaped as `JSON.stringify` escapes them;
   - fact values may be strings, booleans, or integers within ±(2^53 − 1);
   - a `oneToOne` fact must agree with the kind.

   **Product obligation (PR 81 product-owner item 1).** Without a text
   digest the hash covers the wording id, the locale, the version and the
   facts, **not the wording text**: the text lives in the client bundle. A
   product must then bump the version (or the wording id) on every change of
   any locale's text, or a person can consent to words they were not shown.
   Supplying `TextDigests` (recommended) makes a text edit change the hash
   by itself. A text digest is per locale, so it is not a fact (facts are
   shared by every locale); when given it must name every locale.

   The golden vectors are in `testdata/disclosure-hash-vectors.json` (seven:
   series, call-scoped, text digest, and both). They were computed with
   node's `JSON.stringify` independently of the Go code.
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
5. **A yes must match what the person saw.**
   - All five fields (wording, locale, version, hash and kind) must equal
     the disclosure of the open request's prompt (a call request's hash
     covers the call), or the yes is refused with `stale_disclosure` and
     nothing is stored.
   - A yes must echo the view's `basedOnSeq`, or it is refused with
     `state_changed`: a withdrawal the yes did not see always wins.
   - A `yes_call` must echo the view's `occurrence` `{id, start}` exactly
     (PR 81 B1). If the call was moved since the view, it is refused with
     `state_changed` (with a fresh view) and nothing is stored. The stored
     yes keeps the start shown. A call request lapses when its call is
     moved (it named the old date and time), and a stored call yes counts
     only while its start is the call's start (the domain): the person is
     asked again. A `yes_series` needs no occurrence echo.
   - The same yes body again is `replayed` only while that yes is still in
     force; otherwise it is decided afresh (its view is stale), so it is
     refused and never stored twice (PR 81 m1).
   - A yes is refused with `consent_unavailable` when the stream is closed or
     would pass `YesCap` (the store's bounds).
6. **The ask is stored lazily.** The ask event (its cause is the asker) and
   the yes are appended together, in the transaction of the first yes. A
   person who never says yes has an empty stream. The ask event keeps the
   call the request showed (`OccurrenceStart`) and the ask's annex keeps
   `askedAt` (PR 81 product-owner item 4).
7. **Refusals and withdrawals are always accepted, and never rate-limited**
   (PR 81 M1; decision 3 of the review rulings).
   - A refusal or withdrawal against a stale or mismatched disclosure, or
     while the disclosure source is down, is stored with what the client
     sent (`Annex.Client`) and flagged (`mismatch`).
   - It never consults a rate limiter, configured or not. Abuse is bounded
     by idempotency (the same body replays) and by a cheap no-op: when the
     identical reduction (type, scope, answer, call start) is already the
     stream's latest event and nothing is held, the answer is `replayed`
     after reading the head alone.
   - The same body sent after a later yes is a new event, never a replay.
   - It is retried up to `consent4meetingus.MaxBlockingAttempts` times.
   - **Holds (PR 81 M2).** If it still cannot be stored (the authority, the
     schedule, the disclosure-independent read or the store failed), the
     room writes a **hold** in a transaction of its own that needs none of
     them: `recordingConsentHolds/{digest(product, meeting, user)}`, keyed
     by the authenticated user and the meeting the request names, holding
     the reduction (command id, choice, time; at most `MaxHoldEntries` = 16,
     newest kept). While a person has a hold for a meeting, `MayRecordNow`
     counts them as blocking and their view shows the reduction
     (`basedOnSeq` counts it). Their next answer transaction in that
     meeting that succeeds stores the held reductions first (annex `held`,
     `ClaimedAt` = when made) and deletes the hold. A held reduction already
     in the stream is never stored again (it would revoke a later yes).
     A hold covers its meeting only: a held series withdrawal stops this
     call at once and reaches the series' other calls once it is stored.
   - The error is a `*NotPersistedError` (it wraps
     `ErrBlockingNotPersisted`): HTTP 503
     `{"error":"not_persisted","held":true|false}` with `Retry-After: 2`.
     `held` false means even the hold could not be written (the database
     itself is down): nothing protects the person except the client, which
     must keep retrying the same body (the UI already treats it as not
     saved). This is the one case where no marker is possible.
   - A stream past `HardMaxEvents` is closed (nobody on it consents): a
     reduction on it is acknowledged `recorded` without an event (and a hold
     on it is dropped).
8. **Requests.**
   - A series ask lapses after `SeriesAskLifetime` = 14 days. A call ask
     lapses at the room's close (`EndsAt` + `ExtensionMinutes`).
   - Only the asker may replace an open ask, and only after
     `RequestCooldown` = 30 s (429 before that). Anyone else gets
     `request_open`.
   - One person holds at most `MaxCallAsksPerAsker` = 2 open call asks in a
     series (`request_limit`), besides the one series ask, so one member
     cannot fill the series' 16 call slots and lock the others out (PR 81
     m4).
   - A `requestID` names one request: the same id from the same person for
     another scope or call is `request_conflict` (PR 81 m6).
   - A call ask lapses when its call is moved (decision 5).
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
    room unsafe. An unsafe room never records, whatever the answers. A
    person with a hold or a closed stream blocks. Any read failure is an
    error and grants nothing. The blocking count is server only.
    `MayRecordNow` reads the room record: an epoch that is not the current
    one is `ErrEpochNotCurrent`, and a cancelled meeting is never recorded
    (PR 81 m2). It reads two summary documents and one hold per person,
    whatever their streams' lengths (PR 81 m5); so does a view poll.

    **Credentials count until retired** (PR 81 product-owner item 6): the
    ruling here is "per credential until `RetiredAt`", stricter than plan
    r3's "until expiry + 30 s". Pending product-owner confirmation.
12. **Reason-only views.** `not_found` (a stranger, an unknown product, or a
    product without a disclosure source) and `consent_unavailable` carry only
    their reason. A not-modified view is `{"notModified":true}`.
13. **Membership end.** The withdrawal's cause is the system with code
    `membership_ended`. Its command id is derived from the host's
    `RequestID`, so retries replay. `WithdrawInTx` runs in the caller's
    transaction, before any of the caller's writes on the same records. It
    accepts every series id the consent store accepts (the same
    `consentstore4meetingus.ValidKey`), and every failure, invalid input
    included, wraps `ErrBlockingNotPersisted` (PR 81 M3). A schedule whose
    series id the store cannot key makes consent unavailable for that
    series (`ErrInvalidSeries`).

    **Not a member any more (PR 81 product-owner item 5).** A person the
    authority no longer authorises gets `not_found` from every endpoint and
    cannot withdraw through the API (nothing is held for them: a hold needs
    an authorised person). Until the host wires the membership-end
    withdrawer, a removed member's series yes survives in the stream and
    would count again if they rejoined. Ruling pending: either accept
    withdrawals from anyone with a stream, or withdraw on rejoin. The host
    must call `Withdraw`/`WithdrawInTx` when membership ends.
14. **Rate limits** (per user, per minute): `consent` 60,
    `consent_request` 6, `consent_answer` 30 (yes only)
    (`room4meetingus.DefaultRateLimits`). Refusals and withdrawals are never
    limited (decision 7).
15. **Logs.** A reduction that cannot be stored is logged by a digest of its
    command id, never with the person or the choice (PR 81 m3). An invalid
    disclosure is logged at most once per `LogInterval` = 1 min per room
    (per process), with the count held back.
16. **Per-member status, later (design note).** The product owner is likely
    to want a per-member "agreed / not agreed" list visible to group
    members, and a door check "no consent, cannot enter" for groups that
    require recording. The view stays neutral per viewer (decision 10);
    such a list would be a separate, policy-gated field (for example
    `members`), filled only under that policy, without changing any field
    here. Not built.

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
| `occurrenceId`, `occurrenceStart` | `request.occurrenceId` (the meeting id), `request.occurrenceStart` (UTC, microseconds) | Same. |
| (none) | `occurrence {id, start}` (top level, UTC, microseconds) | **Added** (B1): the call the view is about; a `yes_call` echoes it. |
| `request.disclosure` | `request.disclosure` | A call request's hash covers the call (decision 2): answer with the request's disclosure, not the top-level one. |
| `MeetingConsentMine` `needed` | `mine` `answer_needed` | **Renamed.** |
| `series` / `call` | `yes_series` / `yes_call` | **Renamed.** |
| `no` | `no_series` / `no_call` | **Split** by scope. |
| `series-except-call` | `series_except_call` | **Renamed.** |
| `withdrawn` | `withdrawn` | Same. |
| (none) | `none` | **Added**: no request and no answer, or the stream cannot be read. |
| `recording` `unknown` | never sent | The server sends `off`, `waiting`, `starting`, `recording`, `stopping` or `failed`. Only `off` and `waiting` are produced until F25. |
| `canControlRecording` | `canControlRecording` | Same. |
| (none) | `canRequest`, `locales`, `reason`, `basedOnSeq`, `etag`, `notModified` | **Added.** |
| `IMeetingConsentAnswer {answer, scope{kind, occurrenceId}, occurrenceStart, disclosure}` and `IMeetingConsentWithdrawal` | `room_consent_answer {requestId, choice, basedOnSeq, disclosure, occurrence{id, start}}` | **Differs.** `choice` is flat. |
| Choice ids (yes, series scope) `series` / `call` | `yes_series` / `yes_call` | **Mapping.** |
| `no` | `no_series` (series request) or `no_call` (call request) | **Mapping.** |
| `withdraw-series` / `withdraw-call` | `withdraw_series` / `withdraw_call` | **Mapping.** |

The server takes the occurrence from the room, never from the body: the
body's `occurrence` is only checked against it (a `yes_call` whose echo
differs is `state_changed`).

### Bodies

- `room_consent`: `{product, spaceID, meetingID, locale?, etag?}`. Answers
  with the view; the `ETag` header is set.
- `room_consent_request`: `{product, spaceID, meetingID, requestID, scope,
  locale?}`. `requestID` is the client's idempotency key (16 to 64
  characters). Answers with `{outcome: requested|refused, reason?, view}`.
- `room_consent_answer`: `{product, spaceID, meetingID, requestId?, choice,
  basedOnSeq, disclosure{wordingId, locale, version, hash, kind},
  occurrence{id, start}}`. Answers with `{outcome: recorded|replayed|refused,
  reason?, recordedAs?, mismatch?, view}`.
- Errors:
  - 400 `invalid_request`;
  - 429 `rate_limited`, with `Retry-After` (never for a refusal or
    withdrawal);
  - 503 `{"error":"not_persisted","held":bool}` with `Retry-After` (a
    refusal or withdrawal was not stored; retry the same body);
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
- `request_limit`
- `request_conflict`
- `room_busy`
- `not_found`

## Not here yet

- Wiring `MayRecordNow` into the recording command (F25).
- The recording transport, playback and deletion.
- The `starting`, `recording`, `stopping` and `failed` states.
- Calling the membership-end withdrawer from the product's membership flow
  (the host wires it).
