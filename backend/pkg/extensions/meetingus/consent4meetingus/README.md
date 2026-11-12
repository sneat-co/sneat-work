# consent4meetingus

Pure, storage-agnostic recording-consent domain for the reusable group video
room (plan r3 task F24). Standard library only; no clock (`time.Now` is
forbidden and tested); no Firestore. Persistence is a later task: implement
`Store`/`ReadWriter`. `consenttest.Memory` is an in-memory `Store` for tests
only, simulating transactions (a transaction commits only if every stream it
read or appended to is unchanged).

Sources: spec `reusable-group-video-room` (REQ:consent-and-control,
REQ:recording-access, ACs consent-scopes, consent-race,
late-join-recording-wait, recording-audience), consent wording draft v1,
plan r3 section (b), founder decisions of 2026-11-12 (FD), and the
independent review of PR 76 (blockers/majors/minors, rulings below).

## Governing principle: fail closed

Any doubt about input means NOT consented. A refusal or withdrawal is never
rejected for a technical reason (clock skew, missing ask, retry, concurrency,
malformed scope): it is recorded, widened if need be, or the caller gets
`ErrBlockingNotPersisted` and must treat consent as unknown.

## Rules and where they live

| Rule | Source | Code |
|---|---|---|
| Record only if EVERYONE who is or may be in the call has effective consent. | FD; spec "Everyone present consents"; plan "Start" | `MayRecord` |
| The population is supplied by the caller (the room's safety set). Empty population: no. Duplicates count once. | plan r3 "Recording safety set" | `MayRecord` |
| Scopes: series, one named call, none. A series prompt offers all calls / only that call (yes) / no; a single-call prompt offers yes/no. | REQ:consent-and-control; AC:consent-scopes | `Scope`, `checkYes` |
| No answer = no. | REQ | `ReasonNoAnswer` |
| A refusal/withdrawal for a call ALWAYS overrides series consent for that call, whatever the order; only a later "yes" for that same call revives it. | FD "a call refusal overrides series consent"; coordinator ruling | `Effective` |
| Withdrawal is always allowed, immediate, recorded; recording cannot restart until everyone has agreed again. | REQ; AC:consent-race | `Apply`, `Submit` retry, `ReasonWithdrawn` |
| Consent is tied to a disclosure with a per-series **Version** and a hash; a consent counts only if Version AND Hash AND Kind equal the current ones. A to B to A never revives (B bumps the version; return to A's content gets a higher version). The package is safe even if no `superseded` event is ever appended. | REQ "fresh consent"; plan C5; review major 1 | `Disclosure`, `Effective` |
| The hash covers viewers, missed-member setting, who set it (hash of an opaque ref), grant routes, retention, prompt wording and locale. | REQ; review minor 2 | `HashDisclosure` |
| One-to-one is a distinct kind with its own variant (no missed-member sharing, setting actor or grant routes). | FD; REQ | `KindOneToOne`, `Validate` |
| Minimal data: user, purpose (`recording`), scope, answer, disclosure version+hash, instants, cause (enum + fixed code), command id (bounded token). No free text. | FD; REQ purpose=`recording` | `Event`, `validToken` |
| Participants never learn who blocks or why. | REQ:recording-access; attorney Q2 | `MayRecord` returns a count; `BlockingDetail` is server-only |

## Gate validation (Effective / MayRecord)

The gate validates its input itself: events are sorted by Seq; Seq must run
1..n; every event must belong to the stream's user (the `MayRecord` map key);
purpose `recording`; known type; well-formed scope, disclosure and cause;
bounded command id. Anything wrong gives `invalid_stream` (not consented).
An empty occurrence id or zero start gives `invalid_request`. `at` limits only
which "yes" events count; every stored refusal, withdrawal and supersede
counts whatever its timestamp says (Seq is the order of record).

## Occurrences and rescheduling

`OccurrenceID` is an OPAQUE, stable, immutable id (e.g. the meeting/session
id), never a date or time string. Call-level asks and answers record the
call's scheduled start (`OccurrenceStart`). `Effective` takes the current
`Occurrence{ID, Start}`: a call-level yes counts only while the start is
unchanged; a call-level refusal or withdrawal persists across reschedules.

## Disclosure Version

`Disclosure.Version` is the per-series revision: increases on EVERY change
(setting, who set it, wording, locale) and is never reused. Whoever changes
any `DisclosureFields` value must issue a new higher Version. After a change,
people who refused may be asked again; their refusal stands until they answer.

## Hash encoding

`HashDisclosure` is SHA-256 (lowercase hex) of a canonical text (v2): version
line, then version, kind, sharing, actor, actorref (SHA-256 of the opaque
ref), routes, viewers, retention, wording, locale; strings length-prefixed,
booleans 1/0, lists counted and sorted. A golden test pins the encoding;
changing it needs a new encoding line and a new Version.

## Event model and commands

Per user per series, append-only, `Seq` from 1: `asked`, `answered`,
`withdrawn`, `superseded` (informational only). `Apply(events, command)`
returns the event to append or a typed error (`errors.Is`), never panics.
Times are clamped (`At = max(previous, claimed)`; `ClaimedAt` keeps the
claim). Replay of a command id returns the original when the meaning (user,
type, scope, answer, disclosure, start) is the same whatever the timestamps.

* "Yes" is strict: pending ask, exact disclosure (version, hash, kind), asked
  occurrence and start, the person themself as cause.
* "No" and withdrawal are never refused for ask/time/scope reasons: a "no"
  needs no ask; a call "no" without an occurrence becomes a series "no"; a
  malformed withdrawal scope becomes a series withdrawal. Causes: a "no" and a
  "yes" come from the person only; a withdrawal from the person or the system
  with code `membership_ended`; nobody else (no moderators).
* A stream that is gapped, foreign or malformed is an error for `Apply` and
  blocks recording on its own, so a failing `Apply` never leaves consent in force.

## Store contract (atomic interlock)

`Store.RunTx(ctx, fn(ctx, ReadWriter))`; `ReadWriter` = `Head`, `Load`,
`Append(expectedSeq)`. Every stream has a head (last seq) document written in
the same atomic operation as `Append`; reads are served inside the
transaction, which commits only if every stream it read or wrote is unchanged
(`ErrSequenceConflict`). **The recording gate must read every member's stream
(`LoadStreams`) inside the same transaction that writes the recording
command**; a concurrent withdrawal then conflicts with it. `StreamKey` has
`Space` and never a disclosure hash. `Submit` retries blocking commands on
conflict up to `MaxBlockingAttempts`; if still not persisted it returns an
error wrapping `ErrBlockingNotPersisted`: the caller MUST treat consent as
UNKNOWN: stop any recording and forbid starting one.

## Product rulings 2026-11-12, pending founder/attorney confirmation

1. Rescheduled call: a call-level yes lapses (the wording names the date and
   time); a call-level refusal/withdrawal persists; series consent applies.
2. System withdrawal on membership end (code `membership_ended`) is the only
   non-person withdrawal.
3. A wording change (or locale change) changes the hash and bumps the Version.
4. No expiry of series consent in MVP.
5. Participants see only "Waiting for everyone to agree": never who, never
   refused versus unanswered (`MayRecord` returns a count only).
6. Series withdrawal revokes every earlier grant of that user (series and
   single-call yeses); a call withdrawal revokes only that call.
7. A "no" in a series prompt is `ScopeNone`+`AnswerNo` (`refused_series`).
8. Refusals do not expire when the disclosure changes.

## Reason codes

`no_answer`, `refused_call`, `refused_series`, `withdrawn`, `stale_disclosure`,
`consented_series`, `consented_call`, plus `invalid_stream` and
`invalid_request` (fail-closed; review blocker 1).

## Not in this package

The safety set, credential gate, stop/ban orchestration, quarantine,
audience/grants, the Firestore store under
`spaces/{s}/ext/meetingus/recordingConsents/{digest}`, consent-record
retention beyond the 30-day media rule (privacy runbook). The consent wording
draft v1 still says a settings change "applies to calls that have not started
yet", which contradicts immediate withdrawal; fix it before attorney review
(it lives outside this repository).
