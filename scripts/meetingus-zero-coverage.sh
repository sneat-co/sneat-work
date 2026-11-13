#!/usr/bin/env bash
# Zero-count coverage gate for the meetingus room, agenda and consent packages.
#
# Runs the packages' tests RUNS times (default 10) with a coverage profile
# and fails when any block has a zero count in any run (summed over the
# packages' own profiles, so a block covered once is never reported). A
# concurrency-dependent branch that is only sometimes taken shows up here.
#
# Usage: scripts/meetingus-zero-coverage.sh [RUNS]
# Load: go test -p 2; check `uptime` (< 4) before running on a shared host.
set -u
runs="${1:-10}"
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root/backend" || exit 2
out="$(mktemp -d)"
m=./pkg/extensions/meetingus
pkgs="$m $m/agenda4meetingus $m/contract4meetingus/... $m/feed4meetingus $m/room4meetingus $m/roomagenda4meetingus $m/api4meetingus
  $m/consent4meetingus/... $m/consentstore4meetingus $m/roomconsent4meetingus"
bad=0
for i in $(seq 1 "$runs"); do
  # shellcheck disable=SC2086 # pkgs is a word list
  if ! go test -p 2 -count=1 -coverprofile="$out/run$i.out" $pkgs >"$out/run$i.log" 2>&1; then
    echo "run $i: tests failed"
    tail -20 "$out/run$i.log"
    bad=1
    continue
  fi
  z=$(awk 'NR>1 {k=$1" "$2; c[k]+=$NF} END {for (k in c) if (c[k]==0) print k}' "$out/run$i.out" | sort)
  if [ -n "$z" ]; then
    echo "run $i: zero-count blocks:"
    echo "$z"
    bad=1
  else
    echo "run $i: no zero-count blocks"
  fi
done
echo "profiles and logs: $out"
exit $bad
