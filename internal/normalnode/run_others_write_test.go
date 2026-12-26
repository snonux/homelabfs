package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The recovery reads a chosen ordinary write of another origin (r15 slice 5a, first step;
// docs/spec/Transactions/10-one-order-mixed-chain.md, item 2). O is C, and its memory
// holder is A. Real disks; the power of A, or of A and B, is cut behind the write.

// othersInput is the evidence of a recovery by A's roles over the world's disks, with the
// reading of the others' writes as asked.
func (w *powerWorld) othersInput(read bool) origintxn.RecoverInput {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	a := w.nodes[roleA].r.roles
	a.cfg.runs.othersWrites = read
	defer func() { a.cfg.runs.othersWrites = false }()
	_, _, baseline, err := a.captured(w.t.Context(), e.Predecessors[0])
	if err != nil {
		w.t.Fatal(err)
	}
	in, _, _, err := a.runInput(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e, baseline)
	if err != nil {
		w.t.Fatal(err)
	}
	return in
}

// A write of C that went its whole way is read by its choice in C's journal, with A's power
// cut alone and with B's too: one write, of C's launch, a COMMIT with the grant's redo.
// Without the reading it is refused by the old name.
func TestTheRecoveryReadsAWriteOfAnotherOrigin(t *testing.T) {
	for _, both := range []bool{false, true} {
		w := newPowerWorld(t, 501, vfs.Lose)
		if !w.begin() {
			t.Fatal("dark")
		}
		c := w.nodes[roleC].launch
		w.create("three")
		if !strings.Contains(w.names(), "three") {
			t.Fatalf("C's write is not shown: %q", w.names())
		}
		w.cut(both)
		if _, err := origintxn.Recover(w.othersInput(false)); !errors.Is(err, origintxn.ErrUnsupported) || !strings.Contains(err.Error(), "ordinary operation") {
			t.Fatalf("both %v, without the reading: %v", both, err)
		}
		r, err := origintxn.Recover(w.othersInput(true))
		if err != nil {
			t.Fatalf("both %v: %v", both, err)
		}
		got := r.OthersWrites()
		if len(got) != 1 || got[0].Origin != c || !got[0].Commit || got[0].Volume != w.authority.Volumes[0].Volume || got[0].Serial == 0 {
			t.Fatalf("both %v: the recovery read %+v", both, got)
		}
		if len(r.OwnWrites()) != 0 || len(r.Effects()) != 0 {
			t.Fatalf("both %v: own writes %d, effects %d", both, len(r.OwnWrites()), len(r.Effects()))
		}
	}
}

// Until a view applies them (5b), no successor begins over a history with a write of
// another origin: the history's builder refuses it by name, and so does the install, which
// leaves the node without an authority. Nothing is lost in silence.
func TestNoSuccessorBeginsOverAnothersWriteYet(t *testing.T) {
	w := newPowerWorld(t, 502, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	w.create("three")
	w.cut(true)
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.othersWrites = true
	}
	w.lineage = append(w.lineage, w.authority)
	err := w.nodes[roleA].r.Install(w.authority)
	if !errors.Is(err, fsservice.ErrOthersWritesRead) || !errors.Is(err, fsapi.Unsupported) || strings.Contains(err.Error(), "ordinary operation") {
		t.Fatalf("the successor: %v", err)
	}
	if w.nodes[roleA].r.Installed() {
		t.Fatal("A has an authority")
	}
}
