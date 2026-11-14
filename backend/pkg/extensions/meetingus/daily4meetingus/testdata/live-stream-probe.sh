#!/usr/bin/env bash
# Real-account probe for the PROVISIONAL live-streaming questions 34-38, 40-42
# in README.md. NOT run by tests or CI: it is executed once by the
# sneat-apps#3585 real-account run, with a TEST Daily key.
#
# Required environment:
#   DAILY_API_KEY   test account API key (read from the environment only)
#   RTMP_URL        ingest URL of a test destination, without the key
#   RTMP_KEY        a VALID stream key for RTMP_URL
# Optional (for the in-call steps, from a call the #3585 script keeps open):
#   CALL_ROOM       a grouptest-* room with a call in progress
#   SESSION_IDS     comma-separated provider session ids in that call to put ON
#                   air; keep at least one OTHER camera in the call off air and
#                   confirm on the received stream that it is absent (q34)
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

# instance id exactly as the client derives it (UUIDv5, URL namespace)
instance() { python3 -c 'import sys,uuid; print(uuid.uuid5(uuid.NAMESPACE_URL, "meetingus-live-stream:" + sys.argv[1]))' "$1"; }
eps() { local out="" t; for t in "$@"; do out+="${out:+,}{\"endpoint\":\"$t\"}"; done; printf '[%s]' "$out"; }
start_body() { # start_body ROOM PARTICIPANTS_JSON_OR_EMPTY TARGET...
	local r=$1 parts=$2; shift 2
	printf '{"instanceId":"%s","endpoints":%s,"layout":%s}' "$(instance "$r")" "$(eps "$@")" "$(layout "$parts")"
}
stop_body() { printf '{"instanceId":"%s"}' "$(instance "$1")"; }

target="${RTMP_URL%/}/$RTMP_KEY"
bad_target="${RTMP_URL%/}/$BAD_KEY"

room="grouptest-probe-$(date +%s)"
call "create $room" POST /rooms "{\"name\":\"$room\",\"privacy\":\"private\",\"properties\":{\"exp\":$(($(date +%s) + 900))}}"
trap 'call "delete $room" DELETE "/rooms/$room"' EXIT

echo "== Q37/Q40/Q41/Q42: no call in progress"
call "Q37/Q42 start, no call, no participants" POST "/rooms/$room/live-streaming/start" "$(start_body "$room" "" "$target")"
call "Q34 start, no call, WITH participants" POST "/rooms/$room/live-streaming/start" "$(start_body "$room" '["x"]' "$target")"
call "Q37 update, no call" POST "/rooms/$room/live-streaming/update" "{\"instanceId\":\"$(instance "$room")\",\"layout\":$(layout "")}"
call "Q40/Q41 stop with instanceId, no stream" POST "/rooms/$room/live-streaming/stop" "$(stop_body "$room")"
call "Q40 stop without body, no stream" POST "/rooms/$room/live-streaming/stop"
call "Q36 start on an absent room" POST "/rooms/grouptest-absent-$RANDOM/live-streaming/start" "$(start_body "grouptest-absent" "" "$target")"

if [ -n "${CALL_ROOM:-}" ] && [ -n "${SESSION_IDS:-}" ]; then
	case $CALL_ROOM in grouptest-*) ;; *) echo "CALL_ROOM must be grouptest-*" >&2; exit 2 ;; esac
	ids="[\"${SESSION_IDS//,/\",\"}\"]"
	inst=$(instance "$CALL_ROOM")
	echo "== Q34/Q35/Q42: in call $CALL_ROOM — CHECK the received stream: only SESSION_IDS visible/audible, overlay shown"
	call "Q34/Q42 start WITH participants (endpoints form)" POST "/rooms/$CALL_ROOM/live-streaming/start" "$(start_body "$CALL_ROOM" "$ids" "$target")"
	call "Q41 second start, same instance" POST "/rooms/$CALL_ROOM/live-streaming/start" "$(start_body "$CALL_ROOM" "$ids" "$target")"
	call "Q34/Q39 update, same selection" POST "/rooms/$CALL_ROOM/live-streaming/update" "{\"instanceId\":\"$inst\",\"layout\":$(layout "$ids")}"
	call "Q41 stop with instanceId (CHECK the stream ends)" POST "/rooms/$CALL_ROOM/live-streaming/stop" "$(stop_body "$CALL_ROOM")"
	call "stop without body (cleanup)" POST "/rooms/$CALL_ROOM/live-streaming/stop"
	echo "== Q42 fallback only if the endpoints form was refused: rtmpUrl form"
	call "Q42 start, rtmpUrl form" POST "/rooms/$CALL_ROOM/live-streaming/start" "{\"instanceId\":\"$inst\",\"rtmpUrl\":[\"$target\"],\"layout\":$(layout "$ids")}"
	call "stop" POST "/rooms/$CALL_ROOM/live-streaming/stop" "$(stop_body "$CALL_ROOM")"
	echo "== Q38: bad key (watch the webhook log for streaming.error / streaming.warning)"
	call "Q38 start, bad key" POST "/rooms/$CALL_ROOM/live-streaming/start" "$(start_body "$CALL_ROOM" "$ids" "$bad_target")"
	call "stop" POST "/rooms/$CALL_ROOM/live-streaming/stop" "$(stop_body "$CALL_ROOM")"
	call "Q38 start, good + bad key" POST "/rooms/$CALL_ROOM/live-streaming/start" "$(start_body "$CALL_ROOM" "$ids" "$target" "$bad_target")"
	call "stop" POST "/rooms/$CALL_ROOM/live-streaming/stop" "$(stop_body "$CALL_ROOM")"
else
	echo "== skipped in-call steps (set CALL_ROOM and SESSION_IDS)"
fi
