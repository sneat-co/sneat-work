#!/usr/bin/env bash
# Real-account probe for the PROVISIONAL live-streaming questions 34-38 and 40
# in README.md. NOT run by tests or CI: it is executed once by the
# sneat-apps#3585 real-account run, with a TEST Daily key.
#
# Required environment:
#   DAILY_API_KEY   test account API key (read from the environment only)
#   RTMP_URL        ingest URL of a test destination, without the key
#   RTMP_KEY        a VALID stream key for RTMP_URL
# Optional (for the in-call steps, from a call the #3585 script keeps open):
#   CALL_ROOM       a grouptest-* room with a call in progress
#   SESSION_IDS     comma-separated provider session ids in that call
#
# Secrets never reach the process list (curl reads its header and body on
# stdin) and every printed answer has RTMP_URL, RTMP_KEY and the API key
# replaced by [redacted]. Rooms it creates are named grouptest-* and deleted.
set -euo pipefail

: "${DAILY_API_KEY:?}" "${RTMP_URL:?}" "${RTMP_KEY:?}"
API="https://api.daily.co/v1"
BAD_KEY="probe-invalid-key-$RANDOM$RANDOM"

redact() {
	local s=$1 x
	for x in "$DAILY_API_KEY" "$RTMP_KEY" "$RTMP_URL" "$BAD_KEY"; do
		s=${s//"$x"/[redacted]}
	done
	printf '%s\n' "$s"
}

# call LABEL METHOD PATH [BODY]: prints "LABEL -> status body" (redacted).
call() {
	local label=$1 method=$2 path=$3 body=${4:-} out
	out=$({
		printf 'header = "Authorization: Bearer %s"\n' "$DAILY_API_KEY"
		printf 'header = "Content-Type: application/json"\n'
		printf 'request = "%s"\n' "$method"
		printf 'url = "%s%s"\n' "$API" "$path"
		printf 'write-out = " [HTTP %%{http_code}]"\n'
		printf 'silent\n'
		if [ -n "$body" ]; then
			# the body is passed as a config string; escape \ and "
			local esc=${body//\\/\\\\}
			esc=${esc//\"/\\\"}
			printf 'data = "%s"\n' "$esc"
		fi
	} | curl --config - || true)
	redact "$label -> $out"
}

layout() { # layout PARTICIPANTS_JSON_OR_EMPTY
	local parts=""
	[ -n "$1" ] && parts=",\"participants\":{\"video\":$1,\"audio\":$1}"
	printf '{"preset":"custom","composition_id":"daily:baseline","composition_params":{"showTextOverlay":true,"text.content":"🎙️ AskStage.tv  @probe","text.align_vertical":"bottom"}%s}' "$parts"
}

target="${RTMP_URL%/}/$RTMP_KEY"
bad_target="${RTMP_URL%/}/$BAD_KEY"

room="grouptest-probe-$(date +%s)"
call "create $room" POST /rooms "{\"name\":\"$room\",\"privacy\":\"private\",\"properties\":{\"exp\":$(($(date +%s) + 900))}}"
trap 'call "delete $room" DELETE "/rooms/$room"' EXIT

echo "== Q37/Q40: no call in progress"
call "Q37 start, no call, no participants" POST "/rooms/$room/live-streaming/start" "{\"rtmpUrl\":[\"$target\"],\"layout\":$(layout "")}"
call "Q34 start, no call, WITH participants" POST "/rooms/$room/live-streaming/start" "{\"rtmpUrl\":[\"$target\"],\"layout\":$(layout '["x"]')}"
call "Q37 update, no call" POST "/rooms/$room/live-streaming/update" "{\"layout\":$(layout "")}"
call "Q40 stop, no stream" POST "/rooms/$room/live-streaming/stop"
call "Q40 stop again" POST "/rooms/$room/live-streaming/stop"
call "Q36 start on an absent room" POST "/rooms/grouptest-absent-$RANDOM/live-streaming/start" "{\"rtmpUrl\":[\"$target\"],\"layout\":$(layout "")}"

if [ -n "${CALL_ROOM:-}" ] && [ -n "${SESSION_IDS:-}" ]; then
	case $CALL_ROOM in grouptest-*) ;; *) echo "CALL_ROOM must be grouptest-*" >&2; exit 2 ;; esac
	ids="[\"${SESSION_IDS//,/\",\"}\"]"
	echo "== Q34/Q35: in call $CALL_ROOM (watch the stream for the overlay)"
	call "Q34 start WITH participants" POST "/rooms/$CALL_ROOM/live-streaming/start" "{\"rtmpUrl\":[\"$target\"],\"layout\":$(layout "$ids")}"
	call "Q37 second start while streaming" POST "/rooms/$CALL_ROOM/live-streaming/start" "{\"rtmpUrl\":[\"$target\"],\"layout\":$(layout "$ids")}"
	call "Q39 update layout only" POST "/rooms/$CALL_ROOM/live-streaming/update" "{\"layout\":$(layout "$ids")}"
	call "stop" POST "/rooms/$CALL_ROOM/live-streaming/stop"
	echo "== Q34 fallback: start WITHOUT participants (if the WITH form was 400)"
	call "Q34 start without participants" POST "/rooms/$CALL_ROOM/live-streaming/start" "{\"rtmpUrl\":[\"$target\"],\"layout\":$(layout "")}"
	call "stop" POST "/rooms/$CALL_ROOM/live-streaming/stop"
	echo "== Q38: bad key (watch the webhook log for streaming.error / streaming.warning)"
	call "Q38 start, bad key" POST "/rooms/$CALL_ROOM/live-streaming/start" "{\"rtmpUrl\":[\"$bad_target\"],\"layout\":$(layout "$ids")}"
	call "stop" POST "/rooms/$CALL_ROOM/live-streaming/stop"
	call "Q38 start, good + bad key" POST "/rooms/$CALL_ROOM/live-streaming/start" "{\"rtmpUrl\":[\"$target\",\"$bad_target\"],\"layout\":$(layout "$ids")}"
	call "stop" POST "/rooms/$CALL_ROOM/live-streaming/stop"
else
	echo "== skipped in-call steps (set CALL_ROOM and SESSION_IDS)"
fi
