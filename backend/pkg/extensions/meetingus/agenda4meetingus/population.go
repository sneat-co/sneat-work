package agenda4meetingus

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"time"
)

// EvidenceAt returns the evidence as it was known at instant at: an interval
// whose join was received after at is dropped, and a leave received after at
// is removed (the interval is open-ended as far as at knows). The input is not
// modified; ids left without evidence are omitted.
func EvidenceAt(conns map[string][]Interval, at time.Time) map[string][]Interval {
	out := map[string][]Interval{}
	for id, ivs := range conns {
		for _, iv := range ivs {
			if iv.JoinReceived().After(at) {
				continue
			}
			if lr, ok := iv.LeaveReceived(); ok && lr.After(at) {
				iv.End, iv.EndReceivedAt = nil, nil
			}
			out[id] = append(out[id], iv)
		}
	}
	return out
}

// PresentAtStart returns, sorted, the participants present at the scheduled
// start (plan R3 (b) "Agenda", review Astra-M4, R4 b-4): connected at start
// per the evidence received by start+grace. A participant is present when
// some interval has its provider join at or before start, that join received
// by start+grace, and no leave at or before start received by start+grace
// (intervals are half-open: a leave exactly at start is not connected).
// Zero-length and reversed intervals are ignored, as Compute ignores them. A
// zero grace means DefaultGrace. The result depends only on evidence received
// by start+grace, so it is final from then on; a caller evaluating earlier
// must first apply EvidenceAt(conns, now).
func PresentAtStart(conns map[string][]Interval, start time.Time, grace time.Duration) []string {
	if grace == 0 {
		grace = DefaultGrace
	}
	by := start.Add(grace)
	out := []string{}
	for id, ivs := range conns {
		for _, iv := range ivs {
			if iv.End != nil && !iv.End.After(iv.Start) {
				continue
			}
			if iv.Start.After(start) || iv.JoinReceived().After(by) {
				continue
			}
			if lr, ok := iv.LeaveReceived(); ok && !lr.After(by) && !iv.End.After(start) {
				continue
			}
			out = append(out, id)
			break
		}
	}
	sort.Strings(out)
	return out
}

// ShuffleKey is the sort key of id in the speaking-order shuffle seeded by
// seed: hex(SHA-256("speaking-order\x00" + seed + "\x00" + id)). Any client can
// recompute it (testdata/speaking-order.json has vectors computed with
// Python's hashlib, not with this code).
func ShuffleKey(seed, id string) string {
	h := sha256.Sum256([]byte("speaking-order\x00" + seed + "\x00" + id))
	return hex.EncodeToString(h[:])
}

// SpeakingOrder orders the members present at the start (peer-groups
// REQ:speaking-order): the members of saved, in saved order (the product's
// saved order; ids not present are skipped, a repeat counts once), then every
// other present member in the deterministic shuffle seeded by seed (the
// session id): ascending ShuffleKey. Adding or removing one member
// never changes the relative order of the others.
func SpeakingOrder(present, saved []string, seed string) []string {
	in := map[string]bool{}
	for _, id := range present {
		in[id] = true
	}
	out := []string{}
	used := map[string]bool{}
	for _, id := range saved {
		if in[id] && !used[id] {
			used[id] = true
			out = append(out, id)
		}
	}
	var rest []string
	for id := range in {
		if !used[id] {
			rest = append(rest, id)
		}
	}
	// distinct ids have distinct keys, so the order is total
	sort.Slice(rest, func(i, j int) bool { return ShuffleKey(seed, rest[i]) < ShuffleKey(seed, rest[j]) })
	return append(out, rest...)
}
