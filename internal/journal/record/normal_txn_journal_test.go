package record

import (
	"maps"
	"slices"
	"testing"
)

// journalWorld is a transaction and two owner grants (O=A, M=B), as the journals have it:
// without the frames that drop names. Its recovery keeps what the other frames depend on.
func journalWorld(t *testing.T, drop func(NormalRef, NormalRecord) bool) (NormalRecovery, map[NormalRef][]byte) {
	t.Helper()
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	buildHomeAndLifetime(t, w)
	maps.DeleteFunc(w.nodes, func(ref NormalRef, _ RecoveryNode) bool { return drop(ref, w.records[ref]) })
	maps.DeleteFunc(w.frames, func(ref NormalRef, _ []byte) bool { return drop(ref, w.records[ref]) })
	return w.recovery(), w.frames
}

func phaseOf(r NormalRecord) uint8 {
	m, _ := r.Payload.(MemoryAcceptance)
	return m.Phase
}

// Journals lack every acceptance of B. The strict check refuses that, the one over journals
// does not; each kind of acceptance may be there or not.
func TestJournalGraphWithoutTheWordOfB(t *testing.T) {
	b := newTxnWorld(t).a.OwnerPartner
	for name, drop := range map[string]func(NormalRecord) bool{
		"none":            func(NormalRecord) bool { return false },
		"all of B":        func(NormalRecord) bool { return true },
		"of the grants":   func(r NormalRecord) bool { return phaseOf(r) == 1 },
		"of the choices":  func(r NormalRecord) bool { return phaseOf(r) == 2 },
		"of the results":  func(r NormalRecord) bool { return phaseOf(r) == 3 },
		"all but results": func(r NormalRecord) bool { return phaseOf(r) != 3 },
	} {
		recovery, frames := journalWorld(t, func(_ NormalRef, r NormalRecord) bool { return r.Creator == b && drop(r) })
		nodes := len(recovery.Graph)
		if err := VerifyJournalTxnGraph(recovery, frames); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(recovery.Graph) != nodes || len(frames) != nodes {
			t.Errorf("%s: the check changed its input", name)
		}
		if err := VerifyTxnGraph(recovery, frames); (err == nil) != (name == "none") {
			t.Errorf("%s, all frames wanted: %v", name, err)
		}
	}
}

// No other frame that one names may be absent: no acceptance of A as the holder of another
// origin, and none of any other kind. For a result, which only B's acceptance names, see
// TestReviewAnOwnResultBelowALaterGrantIsWanted.
func TestJournalGraphStillWantsEveryOtherFrame(t *testing.T) {
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	buildHomeAndLifetime(t, w)
	named := map[NormalRef]bool{}
	for _, r := range w.records {
		for _, ref := range normalDependencies(r.Payload) {
			named[ref] = true
		}
	}
	for ref, r := range w.records {
		if r.Creator == w.a.OwnerPartner || !named[ref] {
			continue
		}
		recovery, frames := journalWorld(t, func(x NormalRef, _ NormalRecord) bool { return x == ref })
		if err := VerifyJournalTxnGraph(recovery, frames); err == nil {
			t.Errorf("a graph without the %T at %d of %v was taken", r.Payload, ref.Sequence, ref.Creator.Node)
		}
	}
	a := w.a.Sequencer
	recovery, frames := journalWorld(t, func(_ NormalRef, r NormalRecord) bool { return r.Creator == a && phaseOf(r) == 3 })
	if err := VerifyJournalTxnGraph(recovery, frames); err == nil {
		t.Error("results that A accepted for another origin were taken without A's word")
	}
}

// again writes one frame again with another payload; nothing may name it.
func (w *txnWorld) again(t *testing.T, ref NormalRef, payload any) {
	t.Helper()
	r := w.records[ref]
	r.Payload = payload
	raw, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	next, err := NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	delete(w.frames, ref)
	delete(w.nodes, ref)
	w.frames[next], w.nodes[next] = raw, RecoveryNode{next, txnSortedRefs(normalDependencies(payload))}
	if w.prev != nil && w.prev.Certificate == ref {
		w.prev.Certificate = next
	}
}

// An absent acceptance counts only where a frame of A names one of B's, and for one phase.
func TestJournalGraphRefusesAnotherAbsentName(t *testing.T) {
	for name, edit := range map[string]func(w *txnWorld, s *SlotSelection){
		"of another node": func(w *txnWorld, s *SlotSelection) {
			s.Acceptance.Creator, s.Acceptance.Stream = w.o, w.oStream(txnV2)
		},
		"of another launch": func(_ *txnWorld, s *SlotSelection) { s.Acceptance.Creator.Incarnation[0] ^= 1 },
		"of the prepared phase": func(w *txnWorld, s *SlotSelection) {
			s.Acceptance = *w.records[s.Choice].Payload.(OriginChoice).Prepared
		},
		"of another choice": func(w *txnWorld, s *SlotSelection) {
			for ref, r := range w.records {
				if c, ok := r.Payload.(OriginChoice); ok && c.Grant != s.Grant && r.Creator == w.a.Sequencer {
					s.Choice = ref
				}
			}
		},
	} {
		w := newTxnWorld(t)
		buildTxn(t, w, nil)
		buildHomeAndLifetime(t, w)
		// The last slot: its result names the certificate and is left out too.
		last := w.prev.Certificate
		for ref, r := range w.records {
			n, isResult := r.Payload.(NormalResult)
			if r.Creator == w.a.OwnerPartner || isResult && n.Selected.Certificate == last {
				delete(w.nodes, ref)
				delete(w.frames, ref)
			}
		}
		if err := VerifyJournalTxnGraph(w.recovery(), w.frames); err != nil {
			t.Fatalf("before the edit: %v", err)
		}
		s := w.records[last].Payload.(SlotSelection)
		s.Volumes = slices.Clone(s.Volumes)
		edit(w, &s)
		w.again(t, last, s)
		if err := VerifyJournalTxnGraph(w.recovery(), w.frames); err == nil {
			t.Errorf("a certificate that names an absent acceptance %s was taken", name)
		}
	}
}
