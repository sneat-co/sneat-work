#!/usr/bin/env bash
# The C locale FIRST: under a UTF-8 locale bash's bracket ranges ([a-z] in
# the =~ checks below) also match non-ASCII letters.
export LC_ALL=C
# Refuse xtrace before any secret is expanded: under bash -x (or SHELLOPTS=xtrace) every expansion
# below would print the API key and the stream key to stderr.
case "$-" in *x*) echo "refusing to run with xtrace on (it would print the secrets)" >&2; exit 2 ;; esac
case ":${SHELLOPTS:-}:" in *:xtrace:*) echo "refusing to run with xtrace on (it would print the secrets)" >&2; exit 2 ;; esac
# Real-account probe for the PROVISIONAL live-streaming questions 34-43 in
# README.md. Tests and CI never run it against an account: they run it only
# against a fake curl on PATH (probe_script_test.go). It is executed against
# the real test account once, by hand, with a TEST Daily key.
#
# Required environment:
#   DAILY_API_KEY   test account API key (read from the environment only)
#   RTMP_URL        ingest URL of a test destination, without the key
#   RTMP_KEY        a VALID stream key for RTMP_URL
# Optional (the in-call steps need a call that is ALREADY in progress, started
# separately; the #3585 script does not keep one open, it deletes its room. To
# start one: create a grouptest-* room (for example with the Daily dashboard or
# POST /rooms), open its URL in two browsers or tabs with camera and microphone
# on (A and B), read each provider session id from the page's participants()
# output, then set CALL_ROOM, SESSION_A and SESSION_B. The steps need an
# interactive terminal, because an operator records the evidence):
#   CALL_ROOM       a grouptest-* room with a call in progress; it must match
#                   ^grouptest-[a-z0-9-]{1,40}$ (it is put into URL paths)
#   SESSION_A       provider session id of test camera A in that call
#                   (^[A-Za-z0-9-]{1,64}$, as is SESSION_B)
#   SESSION_B       provider session id of test camera B in that call
#                   (A and B must be told apart by picture AND sound, for
#                   example each holds up and says its letter)
#   CLIP_SESSION    optional: provider session id of the host page that plays
#                   a 20-second clip into the call with startCustomTrack
#                   (VIDEO_QUESTIONS_SHEET.md Sheet V6, owner decision 6);
#                   when set, the V6 step runs after the q34 phases
#   OBSERVE_HINT    optional free text shown at each observation prompt
#
# Output: for every call, ONLY the label, the HTTP status and the provider's
# `error` code when it is one of Daily's documented error types (else
# "unlisted", or "-" when absent). No response body is ever printed,
# so an echoed destination or key cannot leak in any encoding. Secrets never
# reach the process list: request bodies are built by jq from $ENV and piped
# to curl, and curl's headers come from a process-substitution config file.
# The probe exits nonzero on an incomplete or unexpected response, a negative
# operator observation, or unconfirmed cleanup. Every request has a timeout.
# Starts send "maxDuration": 600 except the diagnostic that tests its omission.
# The EXIT trap stops a possibly live CALL_ROOM stream and deletes the probe room.
set -euo pipefail

: "${DAILY_API_KEY:?}" "${RTMP_URL:?}" "${RTMP_KEY:?}"
export DAILY_API_KEY RTMP_URL RTMP_KEY
# A newline or CR would split the curl config line (and curl's warning would
# echo part of the value).
for v in "$DAILY_API_KEY" "$RTMP_URL" "$RTMP_KEY"; do
	case $v in *$'\n'* | *$'\r'*) echo "DAILY_API_KEY, RTMP_URL and RTMP_KEY must be one line each" >&2; exit 2 ;; esac
done
command -v jq >/dev/null || { echo "jq is required" >&2; exit 2; }
API="https://api.daily.co/v1"
BAD_KEY="probe-invalid-key-$RANDOM$RANDOM"
MAX_DURATION=600

# STATUS and ERR hold the outcome of the last call.
STATUS="" ERR=""
OBSERVATION_FAILED=0

# cfgq S: S quoted as a curl config string (\ and " escaped).
cfgq() {
	local s=${1//\\/\\\\}
	printf '"%s"' "${s//\"/\\\"}"
}

# safe_code BODY: the provider's `error` field if it is one of Daily's
# documented REST error types, "unlisted" for any other value, "-" when there
# is none. A response body must be exactly one JSON object. An allowlist keeps
# arbitrary provider values out of diagnostics.
safe_code() {
	local code
	code=$(printf '%s' "$1" | jq -ers '
		if length != 1 or (.[0] | type) != "object" then error("invalid response")
		elif (.[0].error | type) == "string" then .[0].error else "" end' 2>/dev/null) || return 1
	case $code in
	"") printf -- '-' ;;
	authentication-error | authorization-error | json-parsing-error | invalid-request-error | not-found | rate-limit-error | server-error)
		printf '%s' "$code" ;;
	*) printf 'unlisted' ;;
	esac
}

# Paths are built only from validated parts; call() refuses anything else
# (no "..", "?", "#", "%" or spaces can reach a URL).
SAFE_PATH='^(/[A-Za-z0-9_-]+)+$'
ROOM_NAME='^grouptest-[a-z0-9-]{1,40}$'
SESSION_ID='^[A-Za-z0-9-]{1,64}$'


# call LABEL METHOD PATH [BODY_FUNCTION ARGS...]: sends the request (the body
# is the stdout of BODY_FUNCTION) and prints "LABEL -> HTTP status error=code".
call() {
	local label=$1 method=$2 path=$3 cfg body out transport_failed=0
	local -a curl_args=(--disable --connect-timeout 3 --max-time 8)
	shift 3
	[[ $path =~ $SAFE_PATH ]] || { echo "unsafe request path refused" >&2; exit 2; }
	STATUS="000" ERR="-"
	cfg=$(
		printf 'header = %s\n' "$(cfgq "Authorization: Bearer $DAILY_API_KEY")"
		printf 'header = "Content-Type: application/json"\n'
		printf 'request = %s\n' "$(cfgq "$method")"
		printf 'url = %s\n' "$(cfgq "$API$path")"
		printf 'write-out = "\\n%%{http_code}"\n'
		printf 'silent\n'
	)
	if [ $# -gt 0 ]; then
		if ! body=$("$@" 2>/dev/null); then
			printf '%s: could not build request body\n' "$label" >&2
			return 1
		fi
		out=$(printf '%s' "$body" | curl "${curl_args[@]}" --config <(printf '%s\n' "$cfg") --data-binary @- 2>/dev/null) || transport_failed=1
	else
		out=$(curl "${curl_args[@]}" --config <(printf '%s\n' "$cfg") </dev/null 2>/dev/null) || transport_failed=1
	fi
	if [ "$transport_failed" -ne 0 ] || [[ $out != *$'\n'* ]]; then
		printf '%s -> HTTP 000 error=- (no complete response)\n' "$label" >&2
		return 1
	fi
	STATUS=${out##*$'\n'}
	case $STATUS in
	[1-5][0-9][0-9]) ;;
	*)
		STATUS="000"
		printf '%s -> HTTP 000 error=- (invalid status)\n' "$label" >&2
		return 1
		;;
	esac
	body=${out%$'\n'*}
	if [ "$STATUS" != 204 ] || [ -n "$body" ]; then
		if ! ERR=$(safe_code "$body"); then
			printf '%s -> HTTP %s error=- (invalid response body)\n' "$label" "$STATUS" >&2
			return 1
		fi
	fi
	printf '%s -> HTTP %s error=%s\n' "$label" "$STATUS" "$ERR"
	# 400 and 404 are intentional observations for the negative probes. The
	# callers that need a successful mutation check for 2xx separately.
	case $STATUS in
	2?? | 400 | 404) return 0 ;;
	*) printf '%s: unexpected HTTP status\n' "$label" >&2; return 1 ;;
	esac
}

successful_call() {
	call "$@" || return 1
	case $STATUS in
	2??) return 0 ;;
	*) printf '%s: successful response required before observation\n' "$1" >&2; return 1 ;;
	esac
}

diagnostic_start() {
	call "$@" || return 1
	case $STATUS in
	2?? | 400) return 0 ;;
	*) printf '%s: active-call start outcome cannot be observed\n' "$1" >&2; return 1 ;;
	esac
}

# instance ROOM: the instance id exactly as the client derives it.
instance() { python3 -c 'import sys,uuid; print(uuid.uuid5(uuid.NAMESPACE_URL, "meetingus-live-stream:" + sys.argv[1]))' "$1"; }

# layout_jq: a jq expression for the layout; $parts is null (no selection) or
# an array of session ids sent as both the video and the audio allow-list.
# shellcheck disable=SC2016 # jq variables, expanded by jq
layout_jq='{preset: "custom", composition_id: "daily:baseline",
	composition_params: {showTextOverlay: true, "text.content": "🎙️ AskStage.tv  @probe", "text.align_vertical": "bottom"}}
	+ (if $parts == null then {} else {participants: {video: $parts, audio: $parts}} end)'

# target_jq: the joined destination, from the environment (never argv).
# $bad selects the deliberately invalid key, which is not a secret.
# shellcheck disable=SC2016 # jq variables, expanded by jq
target_jq='($ENV.RTMP_URL | rtrimstr("/")) + "/" + (if $bad then $bad_key else $ENV.RTMP_KEY end)'

# parts_json [ID...]: a JSON array of the given session ids, or null.
parts_json() { if [ $# -eq 0 ]; then echo null; else jq -cn '$ARGS.positional' --args "$@"; fi; }

# start_body ROOM FORM PARTS_JSON TARGETS [OMIT]: FORM is "endpoints" or
# "rtmpUrl"; TARGETS is "good", "bad" or "good+bad"; OMIT ("maxDuration" or
# "participants") leaves that one field out, to tell which field a 400 refused.
start_body() {
	jq -cn --arg inst "$(instance "$1")" --arg form "$2" --argjson parts "$3" --arg which "$4" \
		--arg omit "${5:-}" --arg bad_key "$BAD_KEY" --argjson max "$MAX_DURATION" "
		def target(\$bad): $target_jq;
		[ (if \$which != \"bad\" then target(null) else empty end),
		  (if \$which != \"good\" then target(\$bad_key) else empty end) ] as \$t
		| {instanceId: \$inst, maxDuration: \$max, layout: ($layout_jq)}
		+ (if \$form == \"rtmpUrl\" then {rtmpUrl: \$t} else {endpoints: [\$t[] | {endpoint: .}]} end)
		| if \$omit == \"maxDuration\" then del(.maxDuration)
		  elif \$omit == \"participants\" then del(.layout.participants) else . end"
}
update_body() { jq -cn --arg inst "$(instance "$1")" --argjson parts "$2" "{instanceId: \$inst, layout: ($layout_jq)}"; }
stop_body() { jq -cn --arg inst "$(instance "$1")" '{instanceId: $inst}'; }
room_body() { jq -cn --arg name "$1" --argjson exp "$(($(date +%s) + 900))" '{name: $name, privacy: "private", properties: {exp: $exp}}'; }

# observe ID QUESTION: the operator answers y or n after watching the received
# stream; the answer is printed as an EVIDENCE line (README "Evidence").
observe() {
	local answer=""
	while :; do
		printf '\n  OBSERVE %s: %s\n  (watch the RECEIVED stream for at least 20 s; check picture AND sound%s) [y/n]: ' \
			"$1" "$2" "${OBSERVE_HINT:+; $OBSERVE_HINT}" >/dev/tty
		# no answer (end of input): stop here; the EXIT trap stops the stream
		read -r answer </dev/tty || { echo "no answer at $1: aborted" >&2; exit 1; }
		case $answer in y | n) break ;; esac
	done
	printf 'EVIDENCE %s %s: %s\n' "$1" "$2" "$answer"
	[ "$answer" = y ] || OBSERVATION_FAILED=1
}

if [ -n "${CALL_ROOM:-}" ]; then
	[[ $CALL_ROOM =~ $ROOM_NAME ]] || { echo "CALL_ROOM must match $ROOM_NAME" >&2; exit 2; }
	[[ ${SESSION_A:-} =~ $SESSION_ID && ${SESSION_B:-} =~ $SESSION_ID ]] || { echo "SESSION_A and SESSION_B must match $SESSION_ID" >&2; exit 2; }
	if [ -n "${CLIP_SESSION:-}" ] && ! [[ $CLIP_SESSION =~ $SESSION_ID ]]; then
		echo "CLIP_SESSION must match $SESSION_ID" >&2
		exit 2
	fi
	[ "$SESSION_A" != "$SESSION_B" ] || { echo "SESSION_A and SESSION_B must differ" >&2; exit 2; }
	(exec </dev/tty) 2>/dev/null || { echo "the in-call steps need an interactive terminal (an operator records the evidence)" >&2; exit 2; }
fi

# Always try both stop forms. HTTP 400 alone does not confirm cleanup while
# the provider's no-stream response is still provisional (README q40).
stop_stream() {
	local label=$1 target=$2 confirmed=0 failed=0
	local path="/rooms/$target/live-streaming/stop"
	if call "$label with instanceId" POST "$path" stop_body "$target"; then
		case $STATUS in 2?? | 404) confirmed=1 ;; esac
	else
		failed=1
	fi
	if call "$label without body" POST "$path"; then
		case $STATUS in 2?? | 404) confirmed=1 ;; esac
	else
		failed=1
	fi
	if [ "$confirmed" -eq 0 ]; then
		printf '%s: stop could not be confirmed\n' "$label" >&2
		return 1
	fi
	return "$failed"
}

room="grouptest-probe-$(date +%s)-$RANDOM"
in_call=""
cleanup() {
	local rc=$? failed=0
	# A second INT or TERM must not interrupt the bounded cleanup requests.
	trap '' INT TERM
	if [ -n "$in_call" ]; then
		stop_stream "trap: stop $in_call" "$in_call" || failed=1
	fi
	if call "trap: delete $room" DELETE "/rooms/$room"; then
		case $STATUS in 2?? | 404) ;; *) failed=1 ;; esac
	else
		failed=1
	fi
	[ "$failed" -eq 0 ] || echo "FAILED: cleanup could not be confirmed" >&2
	[ "$OBSERVATION_FAILED" -eq 0 ] || echo "FAILED: an operator observation was negative" >&2
	if [ "$rc" -eq 0 ] && { [ "$failed" -ne 0 ] || [ "$OBSERVATION_FAILED" -ne 0 ]; }; then rc=1; fi
	exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

call "create $room" POST /rooms room_body "$room"
[ "${STATUS:0:1}" = 2 ] || { echo "room create failed (HTTP $STATUS error=$ERR): stopping" >&2; exit 1; }

echo "== Q37/Q40/Q41/Q42: no call in progress"
call "Q37/Q42 start, no call, no participants" POST "/rooms/$room/live-streaming/start" start_body "$room" endpoints null good
call "Q34 start, no call, WITH participants" POST "/rooms/$room/live-streaming/start" start_body "$room" endpoints '["x"]' good
call "Q37 update, no call" POST "/rooms/$room/live-streaming/update" update_body "$room" null
call "Q40/Q41 stop with instanceId, no stream" POST "/rooms/$room/live-streaming/stop" stop_body "$room"
call "Q40 stop without body, no stream" POST "/rooms/$room/live-streaming/stop"
absent="grouptest-absent-$RANDOM"
call "Q36 start on an absent room" POST "/rooms/$absent/live-streaming/start" start_body "$absent" endpoints null good

if [ -z "${CALL_ROOM:-}" ]; then
	echo "== skipped in-call steps (set CALL_ROOM, SESSION_A and SESSION_B)"
	exit 0
fi
A=$(parts_json "$SESSION_A") AB=$(parts_json "$SESSION_A" "$SESSION_B") B=$(parts_json "$SESSION_B")
in_call=$CALL_ROOM
s="/rooms/$CALL_ROOM/live-streaming"

echo "== Q34/Q42: in call $CALL_ROOM, start with ONLY A selected (endpoints form)"
form=endpoints
call "Q34/Q42 start, A only, endpoints form" POST "$s/start" start_body "$CALL_ROOM" endpoints "$A" good
if [ "$STATUS" = 400 ]; then
	# The start carries three unproven fields (participants q34, the endpoints
	# form q42, maxDuration q43); any of them can cause a 400. Leave out one
	# at a time before concluding anything. A start that then succeeds names
	# the refused field; production always sends both, so the probe stops
	# there (the EXIT trap stops the stream).
	echo "== 400 ($ERR): retry once without maxDuration, then once without participants"
	call "Q43 start, A only, endpoints form, NO maxDuration" POST "$s/start" start_body "$CALL_ROOM" endpoints "$A" good maxDuration
	if [ "${STATUS:0:1}" = 2 ]; then
		echo "== Q43: maxDuration is REFUSED on start (StartStream always sends it); FAIL CLOSED (README q43)"
		exit 1
	fi
	# a test call: without participants every test camera is broadcast
	call "Q34 start, endpoints form, NO participants" POST "$s/start" start_body "$CALL_ROOM" endpoints "$A" good participants
	if [ "${STATUS:0:1}" = 2 ]; then
		echo "== Q34: layout.participants is REFUSED: who is on air cannot be chosen; FAIL CLOSED (README q34)"
		exit 1
	fi
	# Neither field alone: try the rtmpUrl form, to which Daily's warning on
	# sensitive values applies. Q42 is concluded only if that start succeeds.
	form=rtmpUrl
	call "Q42 start, A only, rtmpUrl form" POST "$s/start" start_body "$CALL_ROOM" rtmpUrl "$A" good
	if [ "${STATUS:0:1}" = 2 ]; then
		echo "== Q42: the endpoints form was refused; the rtmpUrl form with the same fields started"
	fi
fi
if [ "${STATUS:0:1}" != 2 ]; then
	echo "== no stream started (HTTP $STATUS error=$ERR): Q34 is unanswered; FAIL CLOSED (README q34)"
	exit 1
fi
echo "== form in use: $form"
observe Q34-start "the stream is live, A is seen and heard, B is NOT seen and NOT heard"
observe Q35 "the overlay reads exactly '🎙️ AskStage.tv  @probe' at the bottom"
diagnostic_start "Q41 second start, same instance" POST "$s/start" start_body "$CALL_ROOM" "$form" "$A" good
observe Q41-second-start "still exactly one stream at the destination, unchanged"

echo "== Q34/Q39: update adds B"
successful_call "Q34 update, A+B" POST "$s/update" update_body "$CALL_ROOM" "$AB"
observe Q34-update-add "A AND B are both seen and heard"
echo "== Q34: update REMOVES B (the host takes a caller off air)"
successful_call "Q34 update, A only (B removed)" POST "$s/update" update_body "$CALL_ROOM" "$A"
observe Q34-update-remove-B "B is NO LONGER seen and NO LONGER heard; A still is"
echo "== Q34: update swaps to B only (the first-selected person is removed)"
successful_call "Q34 update, B only (A removed)" POST "$s/update" update_body "$CALL_ROOM" "$B"
observe Q34-update-remove-A "A is NO LONGER seen and NO LONGER heard; B is"

if [ -n "${CLIP_SESSION:-}" ]; then
	# Sheet V6 (owner decision 6): the host page plays the clip into the call
	# with startCustomTrack; the on-air list puts that session in the picture.
	echo "== V6: on air = the clip session only (start the 20-second clip on the host page now)"
	C=$(parts_json "$CLIP_SESSION")
	successful_call "V6 update, clip session only" POST "$s/update" update_body "$CALL_ROOM" "$C"
	observe V6-clip "the clip is seen AND heard on the received stream; A and B (backstage) are NOT"
	successful_call "V6 update, back to A" POST "$s/update" update_body "$CALL_ROOM" "$A"
	observe V6-back "the picture is back to A; the clip is NO LONGER seen or heard"
fi

successful_call "Q41 stop with instanceId" POST "$s/stop" stop_body "$CALL_ROOM"
observe Q41-stop "the stream ENDED at the destination"
call "stop without body (cleanup)" POST "$s/stop"

echo "== Q38: bad key (watch the webhook log for streaming.error / streaming.warning)"
diagnostic_start "Q38 start, bad key" POST "$s/start" start_body "$CALL_ROOM" "$form" "$A" bad
stop_stream "Q38 stop after bad key" "$CALL_ROOM"
diagnostic_start "Q38 start, good + bad key" POST "$s/start" start_body "$CALL_ROOM" "$form" "$A" good+bad
stop_stream "Q38 stop after good + bad key" "$CALL_ROOM"
in_call=""
