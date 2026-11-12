# Provider fixtures (PROVISIONAL)

No Daily account existed when these were written. Every fixture is marked
`"provisional": true`: it was built from the frozen `daily4commitius` seed code
and its tests plus Daily's public documentation as remembered, NOT captured
from the live API. Secrets are stripped (the key is never in a fixture; the token
is the fake's `fake-token-1`). Real captures from the live verification task
replace these files; until then they pin only what the client sends and the
fake serves.

Format: `{provisional, name, request{method,path,body}, response{status,body}}`.
Paths are under the base URL `https://api.fake.test/v1`.

## PROVISIONAL assumptions (each is a question for live verification)

1. Create-room body: are `name`, `privacy`, `properties.{exp, max_participants,
   eject_at_room_exp, enforce_unique_user_ids, enable_recording}` the accepted
   names, and is a JSON boolean `false` accepted for `enable_recording` (the
   documented values are strings such as "cloud")?
2. Does GET room echo `config.enable_recording` as `""` (or `false`) when it was
   set to false, or omit it? The client fails closed (absent/null/other = recording
   on, so EnsureRoom reports a profile mismatch).
3. Does GET room always include `config.exp`, `config.max_participants` and
   `config.eject_at_room_exp`, and does it omit `enforce_unique_user_ids` when
   false (the client reads absent as false)?
4. Is a duplicate room name answered with 400 or 409 (client reads both back)?
5. Is `max_participants: 12` enforced as connections (a 13th connection refused),
   and does one `user_id` joined from two devices count as two connections when
   `enforce_unique_user_ids` is false?
6. Does `exp` with `eject_at_room_exp: true` eject everyone at the instant, and
   does an expired room then answer 404 on GET and DELETE?
7. Meeting token body: are `room_name`, `user_id`, `nbf`, `exp`, `is_owner`,
   `enable_recording`, `enable_recording_ui`, `start_cloud_recording`,
   `auto_start_transcription` and `permissions` accepted, and is the token
   returned as `{"token": ...}`? Is the `user_id` length/charset limit compatible
   with 1-128 chars of `[A-Za-z0-9_-]`?
8. Is a token valid only inside `[nbf, exp)` for join, and is omitting
   `eject_at_token_exp` / `eject_after_elapsed` correct so token expiry does not
   eject a connected participant?
9. Is a token minted for a room that does not (yet) exist accepted, and is a token
   for another room refused at join?
10. Does `GET /presence` return `{room: [{id, userId, room, joinTime,
    mtgSessionId}]}` with ISO-8601 `joinTime`, for all rooms, without paging at
    our scale? Is `GET /rooms/:name/presence` the better call?
11. Does `DELETE /rooms/:name` answer 200 `{deleted, name}` and 404 when absent?
12. Is 429 accompanied by an integer-seconds `Retry-After` header?
13. Do 401 and 403 both mean a bad key? Are there other statuses (408, 5xx) for
    unknown outcome beyond those handled?
