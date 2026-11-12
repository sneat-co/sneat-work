# attendance4meetingus

Pure, standard-library-only interval maths that turns raw connection evidence for one
meeting into attendance FACTS (spec `reusable-group-video-room` `REQ:attendance-facts`,
ACs `attendance-evidence`, `late-join-recording-wait`; peer-groups `meeting.md`
`REQ:attendance-five-minutes`, `REQ:early-ending`, `REQ:late-arrival-after-early-end`,
`REQ:attendance-values`).

"Product attendance outcomes remain its existing closed set; the generic service returns
facts, not a financial verdict." There are no thresholds and no outcomes here; no
wall-clock call (a test greps the source); no panics.

`Compute(Input) (Result, error)` returns, per participant: merged connected time
clipped to `[Start, End)`, total, first-join/last-leave, join evidence ("others
connected at each join instant"), separately stored waiting time, early-end figures,
and a `NeedsReview` flag with reasons. Helpers `MergeIntervals` and `ClipIntervals`
are exported.

## Semantics

* Intervals are half-open `[start, end)`; touching intervals merge; a nil `End` is
  open-ended. Reversed intervals are dropped and flag `invalid_interval`; zero-length
  ones are dropped silently. Duplicates and ordering change nothing (property-tested).
  "Union intervals per user across devices/reconnects, clip to [scheduled start,
  original scheduled end)". Several `Participant` rows with the same ID are merged;
  completeness flags are AND-ed.
* The window is the ORIGINAL scheduled end: "An approved early end never shortens this
  window". Pre-start and extension time add nothing (clipping).
* Waiting intervals (recording-stop hold) are merged and clipped separately and NEVER
  added to connected time: "A recording-stop waiting interval MUST remain
  distinguishable from provider connection intervals ... do not silently add lobby time
  to connected time". Any waiting time inside the window raises `waiting_in_window`.
* Review, not "missed": "Missing duration/analytics produces under-review rather than
  missed". Zero-value completeness flags (nothing known complete) give review. Reasons:
  `events_incomplete`, `analytics_missing`, `open_ended_connection`,
  `open_ended_waiting`, `invalid_interval`, `waiting_in_window`, and for the early end
  `early_end_population_unverified`. Complete evidence with no connection is a plain
  zero fact (no review). The package cannot know a product threshold, so it flags
  review whenever evidence is incomplete even if the product's threshold is already
  met; the product may ignore the flag in that case.

## Ambiguity decisions

1. **Open-ended connection.** No spec sentence. Decision: counted until the window end
   (it is the best evidence of presence), always flagged `open_ended_connection`;
   `RawLastLeave` is nil. The product/reconciler decides.
2. **Join instant.** "others connected at each join instant" (plan F19). Decision: one
   join per merged (unclipped) connection whose start lies inside the window; a
   connection that began before the window start is carried in and is not a join
   (see `RawFirstJoin`). Others connected = participants whose merged connection
   contains the instant (`start <= t < end`; a simultaneous joiner counts as
   connected; open-ended counts). Evidence includes `RemainingToEnd` to the original
   end, the fact needed for "joins at least 5 minutes before the original scheduled
   end".
3. **Early end.** "every member connected at that moment approves". The fact lists
   `ConnectedAtEnd`, `Approvers`, `MissingApprovals`, `ApproversNotConnected` and
   `Unanimous` (all connected approved). It does not decide validity or attendance.
   Per participant: `ConnectedAtEarlyEnd`, `ConnectedAfterEarlyEnd` (time in
   `[EarlyEnd.At, End)`, supports the late-arrival rule). An early end outside
   `[Start, End)` is the error `early_end_outside_window`.
4. **Waiting/connected overlap** is not an error; both are reported as given.
5. **Whole-minute rounding** is not applied: `Connected` is a `time.Duration`.

## Golden vectors

`testdata/vectors.json` (schema string at its top). Instants are integer seconds
relative to the epoch `2026-11-12T19:00:00Z`. `input`: `startSec`, `endSec`,
`participants[]` (`id`, `connections[]`/`waiting[]` of `{startSec, endSec|null}`,
`eventsComplete`, `analyticsComplete`), optional `earlyEnd {atSec, approvers}`.
`expect`: optional `needsReview`, optional `earlyEnd` (`atSec`, `approvers`,
`connectedAtEnd`, `missingApprovals`, `approversNotConnected`, `unanimous`,
`needsReview`, `reasons`), and `participants` keyed by ID, each with `connectedSec`,
`firstJoinSec|null`, `lastLeaveSec|null`, `waitingSec`, `needsReview`, `reasons`,
`joins[] {atSec, others[]; remainingSec?}`, and optional `rawFirstJoinSec`,
`rawLastLeaveSec`, `connectedAtEarlyEnd`, `connectedAfterEarlyEndSec`. Absent optional
keys are not compared; only the listed participants are checked.
