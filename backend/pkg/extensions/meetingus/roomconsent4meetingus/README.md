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
- `room_consent_answer` records an answer;
- `room_consent_members` lists who agreed, only under the product's policy
  (decision 16).

`meetingus.ModuleWithRoom` mounts them when at least one product binding has
a `Disclosure` source. They do not need a provider feed.

## Stored state

Everything is under `spaces/{space}/ext/meetingus/`.

| Path | What |
| --- | --- |
| `recordingConsents/{digest(product, series, user)}` | One person's stream head (`consentstore4meetingus`) |
| `recordingConsents/{…}/events/{seq}`, `…/events/g{gen}.{seq}` | The stream's events and their annexes, per generation (`consentstore4meetingus`) |
| `recordingConsents/{…}/calls/{digest(occurrence)}` | The stream's decisive call summary for one call (the head carries the series half) |
| `recordingConsentRequests/{digest(product, series)}` | The open requests of a series: at most one series ask and `MaxCallAsks` = 16 call asks |
| `recordingConsentHolds/{digest(product, user)}` | A person's held refusals and withdrawals in the space, each with its scope (decision 7) |
| `recordingConsentHoldAudit/{digest(product, user, command)}` | A held reduction that was not applied: the person gave a later yes in its scope (decision 7) |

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
   - `occurrence` is `{id, revision, start}` (start in UTC, RFC 3339,
     microseconds; revision the schedule's `OccurrenceRevision`), present
     only in a **call** prompt's hash: a call prompt names the call's date
     and time, so what was disclosed includes them (PR 81 B1). The revision
     changes on every move, so a call moved away and back is a new prompt:
     its old call yes no longer counts and the person is asked again (round
     2 ruling; the domain sees only the start).
     A series prompt names no one call and its hash has no occurrence, so a
     series "yes" survives a call being moved.
     **No revision (follow-up A5, 2026-11-13).** A schedule with an empty
     `OccurrenceRevision` cannot name its call, so only the call prompt is
     unavailable: a call ask and a `yes_call` are refused
     `consent_unavailable`, a stored call ask is not shown, and no call yes
     counts; series consent (asks, yeses, the gate) keeps working, and call
     refusals and withdrawals are still accepted. Golden
     `testdata/consent-no-revision-wire.json`;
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

   **Scheme name.** The call prompt's hashed structure gained `revision` in
   PR 81 round 2, and the scheme stays `meetingus.consent-disclosure.v1`:
   nothing was ever stored or shipped under the earlier structure (no
   production stream, no released client), so no stored hash can be read
   against the wrong structure. Any change to the hashed structure after
   the first release bumps the scheme name (round 3 ruling).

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
   - A `yes_call` must echo the view's `occurrence` `{id, revision, start}`
     exactly (PR 81 B1). If the call was moved since the view, it is refused
     with `state_changed` (with a fresh view) and nothing is stored. The
     stored yes keeps the start shown. A call request lapses when its call
     is moved (it named the old date and time; the ask keeps the revision,
     so moving the call back does not revive it), and a stored call yes
     counts only while its start and prompt hash are the call's (the
     domain): the person is asked again. A `yes_series` needs no occurrence
     echo.
   - The same yes body again is `replayed` only while that yes is still in
     force; otherwise it is decided afresh (its view is stale), so it is
     refused and never stored twice (PR 81 m1).
   - A yes that does not fit in the stream's generation, or one on an
     invalid generation, starts a new generation (decision 7a).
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
   - It never consults a rate limiter, configured or not. **A reduction that
     changes nothing in force for its scope appends nothing** and is
     `replayed` (PR 81 round 2 M3a): a series "no" or withdrawal when the
     series-level decision is already a reduction with no "yes" of any scope
     after it; a call "no" or withdrawal when the call's own decision is
     already a reduction. So alternating `no_series` / `withdraw_series`
     appends nothing after the first, and the view keeps the first one's
     wording (`no_series` or `withdrawn`).
   - **Every request reads summaries only** (round 2 M3b): an answer reads
     the person's head and call summary and decides and appends from them
     (the domain decides a summary exactly as the whole stream); it never
     loads the stream. Command ids are unique within a generation: an id
     already known, or one that may be older than the head's recent ids, is
     suffixed with its position.
   - It is retried up to `consent4meetingus.MaxBlockingAttempts` times.
   - **Holds (PR 81 M2, round 2 M1).** If it still cannot be stored (the
     authority, the schedule or the store failed), the room writes a
     **hold** in a transaction of its own:
     `recordingConsentHolds/{digest(product, user)}`, one per person in the
     space, keyed by the authenticated user. Each entry carries its scope,
     the command id, the choice, when it was made and the stream head when
     the hold was written (generation and Seq; −1 when unknown):
     - **series** (a series "no" or withdrawal in a series the attempt
       could read): blocks `MayRecordNow` and the person's view in **every
       meeting of that series**;
     - **call** (a call "no" or withdrawal): blocks that call;
     - **unknown** (the attempt could not read the schedule or the
       authority, so the series is unknown): blocks the person in **every
       meeting of the space** (except the series it was stored in as in
       7b); a call entry of unknown scope counts as a series withdrawal in
       every other meeting's view.

     One entry per series, per call and per meeting of unknown scope (the
     newest wins within its key); series entries and entries of unknown
     scope are never evicted; call entries past `MaxCallHoldEntries` = 16
     evict the oldest call entry (round 2 m3). The hold is written only when
     the meeting's room exists and its current gate knows the person (a
     credential, an open admission or a connection the gate maps to them);
     otherwise `held` is false (round 2 m2). Every id is validated before a
     key is built (a space id the space key refuses is `invalid_request`,
     never a panic).
   - **Storing held entries.** The person's next answer transaction that
     succeeds in a meeting stores the entries of that meeting's series, of
     that call and of unknown scope for that meeting, in the order they were
     made (annex `held`, `ClaimedAt` = when made), before its own answer,
     and removes them from the hold (deleted when empty). An entry already
     stored, or already in force, adds nothing. **An entry older than a
     "yes" the person gave later in the same scope does not revoke it**
     (round 2 m1): it is written to `recordingConsentHoldAudit` (the entry,
     the generation and the Seq of the later yes) and changes nothing in
     force. "Later" needs **both** the stream's order and the server clock
     (round 3 m1: instances' clocks may be skewed; round 4 m1: a yes that
     commits while the failed attempt runs is past what that attempt read):
     the yes's (generation, Seq) is past the stream head recorded with the
     entry (`BasedOnGen`, `BasedOnSeq`) **and** the yes was claimed after the
     entry was made (`At`). `hold()` reads that head, best effort, in the
     transaction that writes the hold, so a yes committed before the hold
     is never "later" and one committed after it conflicts with the hold's
     transaction or passes `held()` first. When the two disagree, or the
     head is unknown (`BasedOnSeq` −1: the series was unknown or the head
     could not be read), the entry is always applied: fail closed, a lost
     withdrawal is worse than asking again. Entries of unknown scope of
     other meetings are repaired as in 7b.
   - The error is a `*NotPersistedError` (it wraps
     `ErrBlockingNotPersisted`): HTTP 503
     `{"error":"not_persisted","held":true|false}` with `Retry-After: 2`.
     `held` false means no hold could be written (the database is down, or
     no room knows the person): nothing on the server protects the person.
     See "Obligations of the recording interlock (F25)".

   **7b. Repair path for entries of unknown scope (follow-up A3,
   2026-11-13; ruling pending confirmation).** An entry of unknown scope
   names only its meeting. When the person next reads (`room_consent`) or
   answers in **another** meeting of the space, the room reads that
   meeting's schedule (at most `maxResolve` = 4 per request; a read makes
   this one write, in a transaction of its own, only when the hold has such
   an entry and something resolved):
   - the schedule names the meeting: the entry is re-scoped to the series
     it now determines (a series "no" or withdrawal) or to its call (a call
     "no" or withdrawal), `BasedOnSeq` −1 (always applied), and is stored by
     the person's next answer there like any other entry;
   - the meeting is cancelled: a call entry becomes a **series withdrawal**
     of its series (the widest reduction it could have meant; a series "no"
     stays one);
   - the schedule fails or names another meeting (the meeting is gone, or
     unreadable now; the room cannot tell which), or names a series the
     store cannot key: the entry stays unknown and keeps blocking. The view
     sets `mineHeld: true` in every meeting it blocks, so the UI can ask the
     person to confirm their choice. The person's next answer in a meeting
     stores the entry there first, as a **series withdrawal of that
     meeting's series**, and then their answer (a yes after it is their
     confirmed choice there). The entry stays in the hold with that series
     in `appliedIn`: it no longer blocks that series (its stream does) and
     still blocks every other series, until it resolves or the person
     answers there too. Past `MaxAppliedSeries` = 32 series it is not stored
     any more and keeps blocking (fail closed). It is never dropped; an
     answer in its own meeting stores it with its own scope, as before.
   Within one key the newest entry still wins (a resolved entry older than
   an entry of the same series or call is superseded by that one).

   **7a. Generations: no permanent lockout (round 2 M3c).** A stream's
   generation holds `consentstore4meetingus.MaxEvents` = 1000 events. An
   answer whose events do not fit, or one on an invalid generation, starts
   a new generation that holds nothing of the earlier one in force (every
   earlier "yes" is void, fail closed; the person can consent again), with
   the held entries and the answer as its first events; the earlier
   generation stays for audit. "Yes" answers are rate-limited and
   reductions that change nothing append nothing, so reaching the bound
   takes sustained deliberate effort. `basedOnSeq` is
   `generation × 1 000 000 + head + held entries that block the meeting`
   (opaque to the client).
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
      may not record now (`MayRecordNow`'s answer: a cancelled meeting, a
      held entry or an unsafe gate included). Otherwise it is `off`. An
      empty safety set (a room not open yet) never records, so it shows
      `waiting`.
    - **The view matches the gate for held entries** (follow-up, 2026-11-13).
      While a held entry blocks the meeting (decision 7), the person's own
      `mine` is that reduction, never the yes it may later leave in force:
      the view applies every relevant held entry, the ones that will be
      audited and ones already stored included.
11. **The safety set (`MayRecordNow`).** It covers:
    - every unretired credential, superseded ones included;
    - every open admission;
    - every live connection the gate can map to a person.

    A live connection the gate cannot map, or `RecordingUnsafe`, makes the
    room unsafe. An unsafe room never records, whatever the answers. A
    person with a hold entry that blocks the meeting (decision 7) or an
    invalid generation blocks. Any read failure is an error and grants
    nothing. The blocking count is server only. `MayRecordNow` reads the
    room record: an epoch that is not the current one is
    `ErrEpochNotCurrent`, and a cancelled meeting is never recorded (PR 81
    m2). It reads the safety set's holds in every path past the gate (a
    cancelled meeting and a disclosure outage included, so a concurrent hold
    conflicts with the recording command's transaction), and two summary
    documents per person, whatever their streams' lengths (PR 81 m5); so
    does a view poll.

    **Credentials count until retired** (PR 81 product-owner item 6): the
    ruling here is "per credential until `RetiredAt`", stricter than plan
    r3's "until expiry + 30 s". Pending product-owner confirmation.
12. **Reason-only views.** `not_found` (a stranger, an unknown product, or a
    product without a disclosure source) and `consent_unavailable` carry only
    their reason. A not-modified view is `{"notModified":true}`.
13. **Membership end.** The withdrawal's cause is the system with code
    `membership_ended`. Its command id is derived from the host's
    `RequestID`, so retries replay, and one that changes nothing in force
    appends nothing. It reads the head summary only and rolls a full or
    invalid generation over like an answer (decision 7a). `WithdrawInTx` runs in the caller's
    transaction, before any of the caller's writes on the same records. It
    accepts every series id the consent store accepts (the same
    `consentstore4meetingus.ValidKey`), and every failure, invalid input
    included, wraps `ErrBlockingNotPersisted` (PR 81 M3). A schedule whose
    series id the store cannot key makes consent unavailable for that
    series (`ErrInvalidSeries`).

    **Not a member any more (PR 81 product-owner item 5).** A person the
    authority no longer authorises gets `not_found` from every endpoint and
    cannot withdraw through the API (`not_found` is an answer, not an
    outage, so nothing is held for them). Until the host wires the membership-end
    withdrawer, a removed member's series yes survives in the stream and
    would count again if they rejoined. Ruling pending: either accept
    withdrawals from anyone with a stream, or withdraw on rejoin. The host
    must call `Withdraw`/`WithdrawInTx` when membership ends.
14. **Rate limits** (per user, per minute): `consent` 60,
    `consent_request` 6, `consent_answer` 30 (yes only), `consent_members`
    12
    (`room4meetingus.DefaultRateLimits`). Refusals and withdrawals are never
    limited (decision 7).
15. **Logs.** A reduction that cannot be stored is logged by a digest of its
    command id, never with the person or the choice (PR 81 m3). An invalid
    disclosure is logged at most once per `LogInterval` = 1 min per room
    (per process), with the count held back.
16. **Per-member status (follow-up A6, product-owner decision 2026-11-13).**
    Verbatim: "We don't need to show on screen who consented and who not
    but it can be on member profile or behind tooltip on consent/recording
    status." / "Should not be in face but should be available". It is a
    separate read, `room_consent_members` (below); the per-viewer view
    (`room_consent`) is unchanged, and decision 10 still holds for it
    (tested: its bytes are the same with the policy on and off).
    - **Policy.** `ProductBinding.ConsentMemberStatusVisible` (default
      false) with `ProductBinding.Roster` (`contract4meetingus.SessionRosterSource`:
      the session's expected members and its mentor, each with contact id,
      user id and kind; required with the flag, `room4meetingus.New` refuses
      the binding otherwise). The endpoint is mounted only when some binding
      sets the flag; for every other product it answers `not_found`.
    - **Who may read it.** A person the entry authority admits to the
      session **and** who is on that roster with the same contact id and
      kind (members and the mentor); everyone else gets the same
      `not_found`.
    - **What it says.** For every roster person, in contact-id order,
      `agreed` exactly when `MayRecordNow` would count them for this call
      (a series or call yes under a current disclosure, no held reduction
      that blocks the meeting, a stream that is not closed, a meeting that
      is not cancelled), else `not_agreed`. Two states only: refused,
      unanswered, withdrawn, stale and held are indistinguishable (tested:
      byte-identical lists and etags). No counts, no reasons, no times.
    - **Bounds.** It reads, per person, three small documents (the stream
      head, the call summary and the hold: the hold is needed for "not
      held"), never an event; the roster is capped at `MaxListedMembers` =
      64. A roster that is too long or invalid (bad or duplicate ids, a kind
      other than member or mentor), or no valid disclosure, is
      `consent_unavailable`; a roster, schedule or authority failure is 503
      `service_unavailable`. Rate limit `consent_members` 12/min per user. An
      `etag` and `notModified` as for the view. It never writes.
    - Rulings pending confirmation: the three reads per person (the brief
      said two; fail closed needs the hold), the cap of 64, the rate limit,
      and that a cancelled meeting lists everyone as `not_agreed`.

    **Planned, not built (attorney-gated).** Product decisions 2026-11-13,
    all pending legal review: a group may require recording as a join
    condition; a person without consent is not admitted to the call; at the
    door the person chooses "this session", "permanently" or "refuse"; a
    withdrawal applies from the next session not yet committed that is
    more than 24 h away. None of this is implemented; the room's entry does
    not consult consent.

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
| (none) | `occurrence {id, revision, start}` (top level, UTC, microseconds) | **Added** (B1; `revision` round 2): the call the view is about; a `yes_call` echoes it. |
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
| (none) | `disclosure.textDigest`, `request.disclosure.textDigest` (omitted when the product gives no `TextDigests`) | **Added** (A7): the product's digest for the object's locale. The hash covers it, so a client recomputes every hash from the view alone (plus the view's `occurrence` for a call request's). Golden `testdata/consent-view-text-digest-wire.json`; `testdata/consent-view-hash-vectors.json` is computed by node (`testdata/gen_view_hash_vectors.mjs`) from that golden alone and checked against the Go encoding. An answer's `disclosure` needs no `textDigest`: the server compares the hash. |
| (none) | `mineHeld` (omitted when false) | **Added** (7b): a choice made in another meeting could not be stored and its series is unknown; ask the person to confirm their choice here. `mine` already shows it. The brief named it `mine.held`; `mine` is a string on the wire, so it is a sibling field (ruling, pending confirmation). |
| `IMeetingConsentAnswer {answer, scope{kind, occurrenceId}, occurrenceStart, disclosure}` and `IMeetingConsentWithdrawal` | `room_consent_answer {requestId, choice, basedOnSeq, disclosure, occurrence{id, revision, start}}` | **Differs.** `choice` is flat. |
| Choice ids (yes, series scope) `series` / `call` | `yes_series` / `yes_call` | **Mapping.** |
| `no` | `no_series` (series request) or `no_call` (call request) | **Mapping.** |
| `withdraw-series` / `withdraw-call` | `withdraw_series` / `withdraw_call` | **Mapping.** |

The server takes the occurrence from the room, never from the body: the
body's `occurrence` is only checked against it (a `yes_call` whose echo
differs is `state_changed`).

**Client behaviours the server keeps accepting (A7).** Pinned by
`testdata/consent-client-wire.json` (`TestWireClientBehavioursGolden`);
changing either is a wire break:

- A `withdraw_call` (or `no_call`) sent while no request is open, echoing
  the view's top-level (series) disclosure. A refusal or withdrawal is never
  refused for its disclosure: it is stored and in force. A blocking answer
  matches either the series hash or the call hash of its locale, so this
  body is recorded **without** `mismatch` (`mismatch` is set only when the
  echo matches neither, or no disclosure is current; the client's echo is
  then stored in the annex). The coordinator's note said "stored with
  `mismatch`"; the code and the golden say otherwise, and this paragraph
  records what the code does.
- A `yes_call` answered to a **series** request, echoing that request's
  (series) disclosure and the view's `occurrence`. It is recorded as a call
  yes (`mine: yes_call`); the series request's hash is the one it must
  echo (a series request has no call hash).

The same golden carries an ask with a `locale` (`de`; the view's
disclosure is in that locale) and a `recordedAs` answer (a call refusal
without a known call is recorded as `no_series`; the endpoints always know
their call, so the HTTP path sends it only in that case).

### Bodies

- `room_consent`: `{product, spaceID, meetingID, locale?, etag?}`. Answers
  with the view; the `ETag` header is set.
- `room_consent_request`: `{product, spaceID, meetingID, requestID, scope,
  locale?}`. `requestID` is the client's idempotency key (16 to 64
  characters). Answers with `{outcome: requested|refused, reason?, view}`.
- `room_consent_answer`: `{product, spaceID, meetingID, requestId?, choice,
  basedOnSeq, disclosure{wordingId, locale, version, hash, kind},
  occurrence{id, revision, start}}`. Answers with `{outcome: recorded|replayed|refused,
  reason?, recordedAs?, mismatch?, view}`.
- `room_consent_members`: `{product, spaceID, meetingID, etag?}`. Answers
  with `{members: [{contactId, status: agreed|not_agreed}], etag}` (the
  `ETag` header is set), `{"notModified":true}`, or
  `{"reason":"not_found"|"consent_unavailable"}`. Golden
  `testdata/consent-members-wire.json`.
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

## Obligations of the recording interlock (F25)

F25 wires `MayRecordNow` into the recording command. It must also honour
what the consent service cannot do on its own (PR 81 round 2 m6):

- **Any `not_persisted` answer of a connected person stops their
  recording**, `held` true or false, and blocks starting one until a retry
  of the same body is stored. `held:true` means the room's own gate blocks
  as well (until the hold is stored); `held:false` means **nothing on the
  server does** (the database is down or no room knows the person), so
  only the interlock and the client stand between the person and a
  recording they refused. Call `StopsRecording(err)`: it is true for every
  error that wraps `consent4meetingus.ErrBlockingNotPersisted`
  (`*NotPersistedError` included).
- Call `MayRecordNow` inside the transaction that writes the recording
  command (start and every continue), never from a cached answer: it reads
  the holds and summaries the conflict detection needs.
- Treat every `MayRecordNow` error as "do not record" (stop if recording).
- The client must keep retrying a `not_persisted` body until it is stored,
  in the meeting it was made in (that is where an entry of unknown scope is
  stored).

## Before F25 ships (PR 81 round 3 m2)

Both items are done (follow-ups 2026-11-13):

- The view matches the gate for held entries (decision 10).
- A repair path for entries of unknown scope (decision 7b).

## Not here yet

- Wiring `MayRecordNow` into the recording command (F25).
- The recording transport, playback and deletion.
- The `starting`, `recording`, `stopping` and `failed` states.
- Calling the membership-end withdrawer from the product's membership flow
  (the host wires it).
