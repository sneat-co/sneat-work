package roomconsent4meetingus

import (
	"context"
	"slices"
	"strconv"
	"time"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
)

// writer decides and appends one person's events from their stream summary
// alone (PR 81 round 2 M3: a request never loads the whole stream). Apply
// decides over the summary's base (consentstore4meetingus.Summary.Base),
// which it decides exactly as over the whole generation; the events it
// returns are renumbered after the stream's head.
//
// A fresh writer starts a new generation (StartGeneration): nothing of the
// earlier one is in force (every "yes" is void, fail closed). The room
// starts one when the generation is invalid or an append would take it past
// consentstore4meetingus.MaxEvents.
type writer struct {
	user    consent.UserID
	sum     consentstore4meetingus.Summary // as read (stored Seqs)
	fresh   bool
	first   int             // the stored Seq before the first new event (0: fresh)
	base    []consent.Event // what Apply decides over (Seq 1..k)
	known   []consent.Event // the summary's events with their stored Seqs (none: fresh)
	out     []consent.Event // to store (stored Seqs)
	annexes []consentstore4meetingus.Annex
	lastYes *consent.Event
	recent  []consentstore4meetingus.RecentRecord
}

func newWriter(sum consentstore4meetingus.Summary, user consent.UserID, fresh bool) *writer {
	w := &writer{user: user, sum: sum, fresh: fresh}
	if fresh {
		return w
	}
	w.first, w.base, w.lastYes, w.recent = sum.Seq, sum.Base(), sum.LastYes, sum.Recent
	w.known = append(append([]consent.Event{}, sum.Series...), sum.Call...)
	if sum.Last != nil {
		w.known = append(w.known, *sum.Last)
	}
	return w
}

// gen is the generation the writer appends to.
func (w *writer) gen() int {
	if w.fresh {
		return w.sum.Gen + 1
	}
	return w.sum.Gen
}

// head is the stored Seq of the last event, the new ones included.
func (w *writer) head() int { return w.first + len(w.out) }

// stamp is a command id suffix no event of the generation has (it names
// the position the event is appended at).
func (w *writer) stamp() string { return ":" + strconv.Itoa(w.gen()) + "." + strconv.Itoa(w.head()) }

// seen is the stored Seq of command id among the generation's events the
// writer knows of (the summary, the head's recent ids, the new events).
func (w *writer) seen(id string) (int, bool) {
	for _, e := range w.out {
		if e.CommandID == id {
			return e.Seq, true
		}
	}
	for _, r := range w.recent {
		if r.CommandID == id {
			return r.Seq, true
		}
	}
	for _, e := range w.known {
		if e.CommandID == id {
			return e.Seq, true
		}
	}
	return 0, false
}

// unique is id, made unique in the generation when it may be in it already
// beyond what the writer knows (older than the head's recent ids).
func (w *writer) unique(id string) string {
	if _, ok := w.seen(id); ok || w.head() >= consentstore4meetingus.RecentIDs {
		return id + w.stamp()
	}
	return id
}

// yesAfter: a "yes" (of any scope) follows the event with stored Seq seq.
func (w *writer) yesAfter(seq int) bool { return w.lastYes != nil && w.lastYes.Seq > seq }

func (w *writer) last(pred func(consent.Event) bool) *consent.Event {
	var d *consent.Event
	for _, evs := range [][]consent.Event{w.known, w.out} {
		for i := range evs {
			if pred(evs[i]) && (d == nil || evs[i].Seq > d.Seq) {
				d = &evs[i]
			}
		}
	}
	return d
}

// decisive is the event in force at choice's level: the series-level one,
// or the call-level one of occ.
func (w *writer) decisive(seriesLevel bool, occ consent.OccurrenceID) *consent.Event {
	if seriesLevel {
		return w.last(consent.SeriesLevel)
	}
	return w.last(func(e consent.Event) bool { return consent.CallLevel(e, occ) })
}

// inForce: a reduction at this level changes nothing in force for its
// scope, so it appends nothing (PR 81 round 2 M3). A series reduction is in
// force when the series-level event is a reduction with no "yes" of any
// scope after it (a later call "yes" would be revoked by a new one); a call
// reduction when the call's own event is a reduction.
func (w *writer) inForce(seriesLevel bool, occ consent.OccurrenceID) bool {
	d := w.decisive(seriesLevel, occ)
	return d != nil && consent.Reduction(*d) && (!seriesLevel || !w.yesAfter(d.Seq))
}

// laterYes is the "yes" in force at the entry's level that the person gave
// after the held entry was made (it must not be revoked by it; m1). "After"
// needs BOTH the stream's order and the server clock (PR 81 round 3 m1:
// instances' clocks may be skewed; round 4 m1: a yes that committed during
// the failed attempt is past what that attempt read): the yes's position
// (generation, Seq) is past the stream head the hold recorded (BasedOnGen,
// BasedOnSeq, read when the hold was written) AND it was claimed after the
// entry was made (At). When they disagree, or the head is unknown
// (BasedOnSeq -1), no yes counts as later and the reduction is applied: fail
// closed (a lost withdrawal is worse than asking again).
func (w *writer) laterYes(seriesLevel bool, occ consent.OccurrenceID, e HoldEntry) *consent.Event {
	d := w.decisive(seriesLevel, occ)
	if d == nil || d.Type != consent.EventAnswered || d.Answer != consent.AnswerYes || e.BasedOnSeq < 0 || !d.ClaimedAt.After(e.At) {
		return nil
	}
	if g := w.gen(); g > e.BasedOnGen || g == e.BasedOnGen && d.Seq > e.BasedOnSeq {
		return d
	}
	return nil
}

// apply applies cmd and records its events with annex; replayed: cmd's id
// is the summary's already (nothing is added).
func (w *writer) apply(cmd consent.Command, annex consentstore4meetingus.Annex) (consent.Event, bool, error) {
	o, err := consent.Apply(w.base, cmd)
	if err != nil {
		return consent.Event{}, false, err
	}
	if consent.Replayed(w.base, o) {
		return o[0], true, nil
	}
	w.base = append(w.base, o...)
	for _, e := range o {
		e.Seq = w.head() + 1
		w.out, w.annexes = append(w.out, e), append(w.annexes, annex)
		w.recent = append(w.recent, consentstore4meetingus.RecentRecord{CommandID: e.CommandID, Seq: e.Seq})
		if e.Type == consent.EventAnswered && e.Answer == consent.AnswerYes {
			yes := e
			w.lastYes = &yes
		}
	}
	return o[0], false, nil
}

// heldOutcome is what applying the held entries did.
type heldOutcome struct {
	remaining []HoldEntry       // the entries still held
	audits    []HoldAuditRecord // entries not applied: a later "yes" came first
	stored    int               // entries the transaction stores or found in force
}

// held applies the person's held entries relevant to st's meeting, in the
// order they were made: the ones this transaction stores (all: every
// relevant one, for a view, which never writes). A relevant entry this
// transaction cannot store (a call of a meeting of unknown series) counts
// as a series withdrawal (it blocks everything). An entry already stored,
// already in force, or older than a "yes" in its scope given later, adds
// nothing when stored. A view (all) applies every relevant entry, the
// audited and the stored ones included: while an entry is held it blocks
// MayRecordNow, so the viewer's own state is the reduction, never the yes
// it may later leave in force (the view matches the gate).
func (w *writer) held(st *state, all bool, now time.Time) (heldOutcome, error) {
	var out heldOutcome
	here := string(st.occ.ID)
	for _, e := range st.hold.Entries {
		storable := e.storable(st.series, here)
		if !e.relevant(st.series, here) || !storable && !all {
			out.remaining = append(out.remaining, e)
			continue
		}
		choice := e.Choice
		if e.elsewhere(here) && !e.seriesLevel() {
			choice = WithdrawSeries // an unknown call blocks the series
		}
		switch {
		case !storable:
			out.remaining = append(out.remaining, e)
		case e.elsewhere(here):
			// unresolved: stored here as a series withdrawal and kept for
			// every other series (follow-up A3)
			out.stored++
			kept := e
			kept.AppliedIn = append(slices.Clone(e.AppliedIn), st.series)
			out.remaining = append(out.remaining, kept)
		default:
			out.stored++
		}
		level := choice == NoSeries || choice == WithdrawSeries
		id := e.CommandID
		if all {
			id = w.unique(id) // a view applies it even when stored already
		} else if _, ok := w.seen(id); ok {
			continue // stored already
		} else if y := w.laterYes(level, st.occ.ID, e); y != nil {
			out.audits = append(out.audits, HoldAuditRecord{Product: string(st.key.Product), UserID: string(st.key.User), Series: st.series, Entry: e,
				Gen: w.gen(), LaterYesSeq: y.Seq, DecidedAt: now})
			continue
		}
		if w.inForce(level, st.occ.ID) {
			continue
		}
		if _, _, err := w.apply(reductionCommand(id, choice, w.user, st.occ, e.At, consent.Disclosure{}),
			consentstore4meetingus.Annex{Choice: string(e.Choice), Held: true}); err != nil {
			return heldOutcome{}, err
		}
	}
	return out, nil
}

// store appends the new events (a new generation when fresh).
func (w *writer) store(ctx context.Context, rw *consentstore4meetingus.ReadWriter, key consent.StreamKey, at time.Time) error {
	if w.fresh {
		return rw.StartGeneration(ctx, key, w.sum.Seq, w.out, w.annexes, at)
	}
	return rw.AppendStored(ctx, key, w.sum.Seq, w.out, w.annexes, at)
}

// full: the new events would take a generation past its bound.
func (w *writer) full() bool { return !w.fresh && w.head() > consentstore4meetingus.MaxEvents }
