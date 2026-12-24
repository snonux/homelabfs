package origintxn

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func (f *forged) unseen(head record.SelectedRef, visible *record.SelectedRef) error {
	return record.VerifyTxnUnseen(f.from.hash, f.from.cfg.Authority.Sequencer, head, visible, f)
}

// every returns the cut of each slot, by serial from 1, with the kind of its grant.
func (f *forged) every() (cuts []record.SelectedRef, kinds []uint16) {
	seen := map[uint16]int{}
	for _, grant := range f.from.Issued() {
		seen[grant.Kind]++
		cuts, kinds = append(cuts, f.cut(grant.Kind, seen[grant.Kind])), append(kinds, grant.Kind)
	}
	return cuts, kinds
}

// commits are the kinds that change the image, or say so.
var commits = []uint16{record.TxnDecisionKind, record.TxnInstallKind, record.TxnCompleteKind}

// From every visible cut to every head after it: refused exactly if one of the slots
// between is a commit's decision, install or COMPLETE. An aborted transaction with a
// declined phase, setup records and floors hide nothing.
func TestUnseenSlotsHaveNoEffect(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	declined := false
	r.hold = func(m Message) bool {
		if m.Kind == MsgGrant && !m.Memory && m.Grant.Kind == record.TxnBeginKind && !declined {
			declined, r.org[r.lw].Decline = true, 1
		}
		return m.Kind == MsgGrant && m.Grant.Kind == record.TxnPreparedKind
	}
	aborted := r.execute(r.lw, 1, "b")
	r.run()
	if !r.seq.Cancel(aborted) {
		t.Fatal("not cancelled")
	}
	r.release()
	r.run()
	end := len(r.seq.Issued())
	without := map[int]bool{} // the slots of the second transaction that O declined, by index
	seen := map[uint16]bool{}
	r.hold = func(m Message) bool {
		if k := m.Grant.Kind; m.Kind == MsgGrant && !m.Memory && (k == record.TxnDecisionKind || k == record.TxnInstallKind) && !seen[k] {
			seen[k], r.org[r.lw].Decline = true, 1
			without[len(r.seq.Issued())-1] = true
		}
		return false
	}
	r.execute(r.lw, 2, "c")
	r.run()
	r.clean()
	if len(without) != 2 {
		t.Fatalf("declined %v", without)
	}
	f := forge(t, r.seq, nil)
	cuts, kinds := f.every()
	if !declined || !slices.Contains(kinds[:end], record.TxnCompleteKind) || !slices.Contains(kinds[end:], record.TxnCompleteKind) {
		t.Fatalf("kinds %v", kinds)
	}
	checked := 0
	for from := range len(cuts) {
		for to := from; to < len(cuts); to++ {
			var visible *record.SelectedRef // from slots are visible
			if from > 0 {
				visible = &cuts[from-1]
			}
			first := max(from, end) // only the second transaction commits
			hidden := false
			for i := first; i <= to; i++ {
				hidden = hidden || slices.Contains(commits, kinds[i]) && !without[i]
			}
			if err := f.unseen(cuts[to], visible); (err != nil) != hidden || errors.Is(err, record.ErrTxnEvidence) {
				t.Fatalf("%d visible, head %d of kinds %v: %v", from, to+1, kinds, err)
			}
			checked++
		}
	}
	t.Logf("%d pairs of %d slots", checked, len(cuts))
}

// What is missing is unknown, what is wrong is refused, and the walk ends exactly at the
// visible cut.
func TestUnseenSlotsNeedTheirEvidence(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	f := forge(t, r.seq, nil)
	cuts, _ := f.every()
	head := cuts[2]
	used := &recorder{forged: f, frames: map[record.NormalRef]bool{}, grants: map[record.NormalRef]bool{}}
	check := func(frames record.TxnFrames) error {
		return record.VerifyTxnUnseen(r.seq.hash, r.la, head, &cuts[0], frames)
	}
	if err := check(used); err != nil || len(used.grants) != 2 {
		t.Fatalf("%v, looked at %d slots of 2", err, len(used.grants))
	}
	for ref := range used.frames {
		raw := f.frames[ref]
		delete(f.frames, ref)
		if err := check(f); !errors.Is(err, record.ErrTxnEvidence) {
			t.Errorf("without a frame of kind %d: %v", ref.Kind, err)
		}
		for other, bytes := range f.frames {
			if other.Kind == ref.Kind {
				f.frames[ref] = bytes
				break
			}
		}
		if err := check(f); err == nil {
			t.Errorf("other bytes for a frame of kind %d were accepted", ref.Kind)
		}
		f.frames[ref] = raw
	}
	for grant := range used.grants {
		accept := f.accepted[grant]
		delete(f.accepted, grant)
		if err := check(f); !errors.Is(err, record.ErrTxnEvidence) {
			t.Errorf("kind %d without its RESULT_ACCEPT: %v", grant.Kind, err)
		}
		f.accepted[grant] = accept
	}
	fork, foreign, other := cuts[0], cuts[0], head
	fork.Certificate = cuts[1].Certificate
	foreign.Slot.Authority[0]++
	other.Certificate = cuts[1].Certificate
	for name, c := range map[string]struct {
		head    record.SelectedRef
		visible *record.SelectedRef
	}{
		"another certificate at the visible serial": {head, &fork},
		"a visible cut of another authority":        {head, &foreign},
		"a visible cut above the head":              {cuts[1], &head},
		"another certificate at the head":           {other, &cuts[0]},
		"a head of another authority":               {foreign, nil},
	} {
		if err := f.unseen(c.head, c.visible); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := record.VerifyTxnUnseen(r.seq.hash, r.lb, head, &cuts[0], f); err == nil {
		t.Error("another sequencer was accepted")
	}
	if s := r.seq.Session(fsapi.SessionID(r.session)); !s.Open {
		t.Fatal("no session")
	}
}
