# consent4meetingus

Pure, storage-agnostic recording-consent domain for the reusable group video
room (plan r3 task F24). Standard library only; no clock (`time.Now` is
forbidden and tested); no Firestore. Persistence is a later task: implement
`Store`. `consenttest.Memory` is an in-memory `Store` for tests only.

Sources: spec `reusable-group-video-room` (REQ:consent-and-control,
REQ:recording-access, ACs consent-scopes, consent-race,
late-join-recording-wait, recording-audience), consent wording draft v1
(`recording-consent-wording-v1.md`), plan r3 section (b), and founder
decisions of 2026-11-12 (FD).

## Rules and where they live

| Rule | Source | Code |
|---|---|---|
| Record only if EVERYONE who is or may be in the call has effective consent; otherwise no recording. | FD; spec "Everyone present consents"; plan "Start" | `MayRecord` |
| The population is supplied by the caller (the room's safety set: present, connecting, holding a live credential, or waiting). The package never computes it. | plan r3 "Recording safety set" | `MayRecord(population, ...)` |
| Empty population: no. Duplicate ids count once. | decision (safe default) | `MayRecord` |
| Answer scopes: series ("all calls of this group"), one named call, or none. A series prompt offers all calls / only that call (yes) / no; a single-call prompt offers yes/no. | REQ:consent-and-control; AC:consent-scopes | `Scope`, `checkAnswer` (`ErrScopeNotOffered`) |
| Choosing a specific call names it and creates no series consent; answering for another occurrence than the one asked is refused. | REQ "does not create series consent" | `ErrOccurrenceMismatch` |
| No answer = no. | REQ | `ReasonNoAnswer` |
| A "no" for a specific call overrides an earlier series "yes" for that call. | REQ "later explicit call refusal/withdrawal overrides earlier series permission" | `Effective` (call-level refusal/withdrawal always wins over series consent) |
| Withdrawal is always allowed (no ask or prior consent needed), immediate, recorded; recording cannot restart until everyone has agreed again. | REQ; AC:consent-race | `Apply` (`CmdWithdraw`), `ReasonWithdrawn`; a withdrawn user blocks `MayRecord` until a later answer |
| Consent is tied to a disclosure (who can watch, missed-member setting and who set it, both grant routes, 30-day deletion); version + hash; a consent under an older hash does not count once the disclosure changes, and a later revert to the old hash does not revive it. | REQ "audience disclosures not covered by consent require fresh consent"; plan C5 | `Disclosure`, `HashDisclosure`, `EventSuperseded`, `ReasonStaleDisclosure` |
| One-to-one is a distinct kind with its own disclosure variant (no missed-member sharing, no setting actor, no grant routes). | FD "Except one-to-one calls"; REQ "One-to-one omits all group-sharing routes" | `KindOneToOne`, `DisclosureFields.Validate` |
| Minimal personal data: user, scope, answer, disclosure version+hash, instants, cause. No free text. | FD | `Event`, `Cause` (enum only) |
| No exposure of consent answers to other people; `Blocking` is for the server only. | REQ:recording-access | doc on `Blocking`; callers must not forward it |
| A refusal does not prevent joining the unrecorded call. | REQ | not modelled here (room admission); a refusal only blocks `MayRecord` |

## Hash encoding

`HashDisclosure` is SHA-256 (lowercase hex) of a canonical text: a version
line, then version, kind, sharing, actor, routes, viewers, retention in fixed
order; strings are length-prefixed, booleans 1/0, lists counted and sorted
(order-insensitive). A golden test pins the encoding: changing it
invalidates every stored consent, so it needs a new encoding version line.

## Event model

Per user, per product/series, append-only, `Seq` from 1 without gaps:
`asked`, `answered`, `withdrawn`, `superseded` (disclosure changed).
`Apply(events, command)` returns the one event to append or a typed error
(`errors.Is`), never panics; replaying a command id returns the original
event (`Replayed` tells the caller there is nothing to append); the same id
with different content is `ErrCommandIDReused`. `Submit` = load + `Apply` +
`Append(expectedSeq)`; a concurrent writer gives `ErrSequenceConflict`.
`Derive` builds a `Record` (pending ask, last answer, last withdrawal).

## Decisions on ambiguities

1. **A call-level refusal or withdrawal always overrides series consent for
   that call, regardless of order** (coordinator ruling 2026-11-12; founder:
   "a call refusal overrides series consent", when in doubt no recording). A
   later series "yes" never revives it; only a later explicit "yes" for the
   same call does. Otherwise the most recent applicable event wins (a series
   answer/withdrawal applies to every occurrence, a call one only to its call).
2. **Series withdrawal revokes every earlier grant** of that user (series and
   single-call yeses). A call withdrawal revokes only that call (including
   series permission for it); the series "yes" still holds for other calls.
3. **"No" in a series prompt is `ScopeNone` + `AnswerNo`** and means
   `refused_series`; `ScopeSeries` + `AnswerNo` is rejected, as is a call "no"
   to a series prompt (the spec offers no such choice there).
4. **Refusals do not expire** when the disclosure changes (they stay no).
5. **A superseded event cancels any pending ask**, so the person must be
   asked again under the new disclosure. The caller must append a superseded
   event to streams when the disclosure changes (the hash compare alone
   already catches A to B; only the event stops A to B to A reviving old consent).
6. **Answering requires a pending ask**, and the answer's disclosure must
   equal the asked one exactly (`ErrDisclosureMismatch`). Only the person can
   answer for themselves (`CauseUser`, `By == User`).
7. **For an ask, `Scope.Occurrence` is the call the prompt is about** for both
   prompt kinds (series prompt: the call offered as "only this call").
8. **`at` filters by event instant** (`event.At <= at`); instants may not
   decrease within a stream (`ErrTimeRegression`; replays are exempt).
9. **Empty user id in the population blocks** with `no_answer`; a zero current
   hash makes every consent stale.
10. **Events are assumed ordered by `Seq`** as returned by `Load`.
11. **Reason codes are exactly the seven in the brief**; no extra code was added.

## Not in this package

Computing the safety set, the credential gate, stop/ban orchestration,
quarantine, audience/grants, Firestore storage under
`spaces/{s}/ext/meetingus/recordingConsents/{digest}` (plan paths), retention
of consent records beyond the 30-day media rule (spec: aligns with the privacy
runbook, no duration invented here).
