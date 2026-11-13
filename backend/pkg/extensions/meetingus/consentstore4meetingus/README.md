# consentstore4meetingus

The Firestore (dalgo) store of the recording-consent streams of
`consent4meetingus` (plan F24). It passes `consenttest.Conformance` over
dalgo2memory's Firestore profile.

## Paths

| Document | Path |
| --- | --- |
| Head | `spaces/{s}/ext/meetingus/recordingConsents/{digest(product, series, user)}` |
| Event (generation 0) | `spaces/{s}/ext/meetingus/recordingConsents/{digest}/events/{seq}` |
| Event (generation g > 0) | `spaces/{s}/ext/meetingus/recordingConsents/{digest}/events/g{g}.{seq}` |
| Call summary | `spaces/{s}/ext/meetingus/recordingConsents/{digest}/calls/{digest(occurrence)}` |

All live under the client-denied `spaces/{s}/ext/meetingus/**`. The digest
is SHA-256 over the length-prefixed parts, so no id appears in the path. The
head names its product, series and user; a head, call summary or event that
does not match its stream is `ErrCorruptStream`, and so is a missing event
below the head. The stream then cannot be read, so its person never counts
as consenting (fail closed). `ValidKey` checks the space id with
`coretypes.ValidateSpaceID` (building a space key from anything else panics;
PR 81 round 2 m2).

## Rules

- Every Append writes the head, the call summaries it changes and its
  events as whole documents (no field paths) in one transaction.
- Every read comes before every write: the `ReadWriter` refuses a read after
  its own writes (`ErrReadAfterWrite`) and Firestore refuses one after the
  caller's. An Append to a stream not read yet reads its head first, and the
  call summaries it changes unless they were read (`Decisive`).
- `On(tx)` works on the caller's transaction (plan r4 b-2: a withdrawal
  commits together with the caller's own writes); `Store.RunTx` runs one
  attempt of its own (`dal.TxWithAttempts(1)`, the contract's "it does not
  retry"). Contention (`ABORTED`) and a transient `UNAVAILABLE` are
  `ErrSequenceConflict`, so `Submit` retries a blocking command; after an
  ambiguous commit the retry replays. `OnRead(tx)` reads through a read-only
  transaction (a view, the recording interlock); its Append is
  `ErrInvalidAppend`.
- Instants are stored UTC at microsecond precision, and compared with
  `time.Time.Equal` (an adapter may return another location; round 2 m5).

## Generations: no permanent lockout (PR 81 round 2 M3c)

A generation holds at most `MaxEvents` = 1000 events; an Append past that is
`ErrStreamFull`. The writer then calls `StartGeneration`: the next
generation starts numbered from 1 with **nothing of the earlier one in
force** (every "yes" void: fail closed; the person can consent again), and
the earlier generation's events stay for audit under their own ids. An
invalid generation (an event the domain refuses: `Summary.Closed`) counts as
nobody consenting and is followed by a new one the same way. The room makes
the reduction that triggers a rollover the new generation's first event, so
a reduction during a rollover is never lost; "yes" appends are rate-limited
and reductions that change nothing append nothing, so reaching the bound
takes sustained deliberate effort.

## Summaries, kept incrementally (PR 81 m5, round 2 M3b)

A request never loads a whole stream. The head (format `V` =
`SummaryVersion` = 2) carries the generation `Gen` and its `Seq`,
`Invalid`, `Last` (the last event), `LastYes` (the last "yes" of any scope),
`Recent` (the last `RecentIDs` = 32 command ids with their Seq, for
idempotency) and `Decisive` (`consent4meetingus.SeriesDecisive`); one call
summary per occurrence carries `CallDecisive` and its generation (one of an
earlier generation is nothing in force).

An Append keeps them from the previous summaries and the new events alone
(both halves are closed under appending; `Invalid` from
`consent4meetingus.ValidEvent` one event at a time): it reads the head and
the previous call summaries of the occurrences it touches, never the events.
`Decisive(ctx, base, users, occ)` reads two documents per person (head and
call summary, one `GetMulti`); `HeadSummary` the head alone. `Summary.Events`
is what `Effective` decides from (exactly as from the whole generation, the
domain's differential test), `Summary.Base` what `Apply` appends to,
`Summary.Seen` the recent command ids.

`LoadStored` (audit and repair only, never a request's path) loads the
current generation's events and checks the head's summaries against them:
any mismatch is `ErrCorruptStream` (fail closed).

**Heads of earlier formats** (the PR's first version: no `V`/`Last`; its
round-1 fix: `V` = 1, no generation or recent ids) no longer load:
they are corrupt streams (fail closed: the person counts as not consenting
and their next answer cannot be stored, so it is held). F24 has written no
production data, so there is no migration (round 2 m4); a stream written by
round-1 code outside tests must be deleted.

## Annex

`AppendStored`/`LoadStored` carry an `Annex` per event, which the room uses
to keep what the hash covers and what a client sent: `wordingID`, `locale`,
`facts` (the canonical JSON as hashed), `requestID`, `choice`, `recordedAs`
(when a refusal or withdrawal was widened), `mismatch` and `client` (the
disclosure reference the client sent, for a refusal or withdrawal accepted
against a stale or mismatched disclosure), `askedAt` (an ask event: when
the request was made; the event's `OccurrenceStart` is the call it showed)
and `held` (a reduction the room held first and stored later; its
`ClaimedAt` is when it was made). The domain never reads the annex.
