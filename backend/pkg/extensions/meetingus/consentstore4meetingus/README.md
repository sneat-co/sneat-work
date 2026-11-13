# consentstore4meetingus

The Firestore (dalgo) store of the recording-consent streams of
`consent4meetingus` (plan F24). It passes `consenttest.Conformance` over
dalgo2memory's Firestore profile.

## Paths

| Document | Path |
| --- | --- |
| Head | `spaces/{s}/ext/meetingus/recordingConsents/{digest(product, series, user)}` |
| Event | `spaces/{s}/ext/meetingus/recordingConsents/{digest}/events/{seq}` |

Both live under the client-denied `spaces/{s}/ext/meetingus/**`. The digest
is SHA-256 over the length-prefixed parts, so no id appears in the path. The
head names its product, series and user; a head or event that does not match
its stream is `ErrCorruptStream`, and so is a missing event below the head.
The stream then cannot be loaded, so its person never counts as consenting
(fail closed).

## Rules

- Every Append writes the head and its events as whole documents (no field
  paths) in one transaction.
- Every read comes before every write: the `ReadWriter` refuses a read after
  its own writes (`ErrReadAfterWrite`) and Firestore refuses one after the
  caller's. An Append to a stream not read yet reads its head first.
- `On(tx)` works on the caller's transaction (plan r4 b-2: a withdrawal
  commits together with the caller's own writes); `Store.RunTx` runs one
  attempt of its own (`dal.TxWithAttempts(1)`, the contract's "it does not
  retry"). Contention (`ABORTED`) and a transient `UNAVAILABLE` are
  `ErrSequenceConflict`, so `Submit` retries a blocking command; after an
  ambiguous commit the retry replays. `OnRead(tx)` reads through a read-only
  transaction (a view, the recording interlock); its Append is
  `ErrInvalidAppend`.
- Instants are stored UTC at microsecond precision.
- Bounds: a stream holds at most `MaxEvents` = 1000 events of which any is
  not blocking; a refusal or withdrawal may take it to `HardMaxEvents` = 2000.
  Past that even a withdrawal fails (`ErrStreamFull`), which the caller treats
  as `ErrBlockingNotPersisted`: consent unknown, no recording.

## Annex

`AppendStored`/`LoadStored` carry an `Annex` per event, which the room uses
to keep what the hash covers and what a client sent: `wordingID`, `locale`,
`facts` (the canonical JSON as hashed), `requestID`, `choice`, `recordedAs`
(when a refusal or withdrawal was widened), `mismatch` and `client` (the
disclosure reference the client sent, for a refusal or withdrawal accepted
against a stale or mismatched disclosure). The domain never reads the annex.
