package recovery_test

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func serialHistory(w *world) recovery.SerialHistory {
	h := recovery.SerialHistory{Authority: w.authority, Stream: w.aStream, Origin: w.previous(), Continuous: true,
		Frontiers: &recovery.SerialFrontiers{Next: w.aNext, Issued: uint64(len(w.claims))},
		Frames:    make([]recovery.Frame, len(w.aFrames)), Assertions: w.durable}
	for ref, raw := range w.aFrames {
		h.Frames[ref.Sequence-1] = recovery.Frame{Ref: ref, Raw: raw}
	}
	for _, c := range w.claims {
		if c.published {
			h.Frontiers.Published = &record.SelectedRef{Slot: c.grant.Slot, Certificate: *c.selection}
		}
	}
	return h
}

// The model knows A's decisions independently of its frame store. Include
// the interval after RESULT_ACCEPT and before the visible publication.
func TestSerialHistoryAcrossBoundaries(t *testing.T) {
	for last := phaseGrant; last <= phaseReplied; last++ {
		t.Run(last.String(), func(t *testing.T) {
			w, _ := crashedAt(t, last)
			sub := w.submission()
			want := recovery.Reconcile(w.ledger(w.previous()), sub)
			if got := serialHistory(w).Reconcile(sub); !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v %q %v, want %v %q %v", got.Hold, got.Reason, got.Verdicts, want.Hold, want.Reason, want.Verdicts)
			}
		})
	}
}

func TestSerialHistoryJointBudget(t *testing.T) {
	w, _ := crashedAt(t, phasePrepared)
	s := w.submission()
	h := serialHistory(w)
	h.Frames = make([]recovery.Frame, 4096)
	h.Frontiers.Next = 4097
	if got := h.Reconcile(s); got.Hold != recovery.Waiting || got.Reason != recovery.ReasonUnknownBoundary {
		t.Fatalf("read a frame before counting the reported fragment: %v %q", got.Hold, got.Reason)
	}
}

func TestSerialHistoryNoPartialProof(t *testing.T) {
	cases := map[string]func(*recovery.SerialHistory){
		"lost continuity":          func(h *recovery.SerialHistory) { h.Continuous = false },
		"unknown publication":      func(h *recovery.SerialHistory) { h.Frontiers = nil },
		"wrong origin":             func(h *recovery.SerialHistory) { h.Origin.Incarnation = uid(90) },
		"wrong journal":            func(h *recovery.SerialHistory) { h.Stream.Journal = uid(89) },
		"missing grant":            func(h *recovery.SerialHistory) { h.Frames = h.Frames[1:] },
		"unknown tail":             func(h *recovery.SerialHistory) { h.Frontiers.Next++ },
		"other issue count":        func(h *recovery.SerialHistory) { h.Frontiers.Issued++ },
		"changed publication":      func(h *recovery.SerialHistory) { h.Frontiers.Published.Certificate.SHA256[0]++ },
		"out of order":             func(h *recovery.SerialHistory) { h.Frames[1], h.Frames[2] = h.Frames[2], h.Frames[1] },
		"bytes":                    func(h *recovery.SerialHistory) { h.Frames[0].Raw[1]++ },
		"reference":                func(h *recovery.SerialHistory) { h.Frames[0].Ref.SHA256[0]++ },
		"published without result": func(h *recovery.SerialHistory) { h.Frames = h.Frames[:len(h.Frames)-1]; h.Frontiers.Next-- },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			w, _ := crashedAt(t, phasePublished)
			sub := w.submission()
			h := serialHistory(w)
			change(&h)
			if got := h.Reconcile(sub); got.Hold == recovery.Running || got.Seal.State != 0 || len(got.Verdicts) != 0 {
				t.Fatal("released incomplete history")
			}
		})
	}
}

func TestSerialHistoryPublishedThenDecline(t *testing.T) {
	w := newWorld(t)
	first, second := w.newClaim(0x31, false), w.newClaim(0x32, true)
	if err := w.runTo(first, phasePublished); err != nil {
		t.Fatal(err)
	}
	if err := w.runTo(second, phaseSelected); err != nil {
		t.Fatal(err)
	}
	w.crash()
	h, sub := serialHistory(w), w.submission()
	r := h.Reconcile(sub)
	if r.Hold != recovery.Running || r.Verdicts[first.grantRef].Treatment != recovery.TreatKeep || r.Verdicts[second.grantRef].Treatment != recovery.TreatNoEffect {
		t.Fatalf("lost ordered decisions: %v %q", r.Hold, r.Reason)
	}
	h.Frontiers.Published = nil
	if h.Reconcile(sub).Hold == recovery.Running {
		t.Fatal("issued another grant before publication")
	}
}
