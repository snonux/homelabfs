package receiver

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The origin of a copy left S. An install that did not end changed the copy, and it was opened while
// the root pointer did not read. The pointer reads again and names an older checkpoint. The
// frames between both are missing, so no checkpoint may name the end of the copy.
func TestADepartedCopyIsLookedAtAgainWhenThePointerReads(t *testing.T) {
	t.Parallel()
	l, f := keptLab(t, true)
	f.next() // frame 2 is only in the later checkpoint
	third := f.next()
	policy := f.ref(1)
	policy.Kind = record.NormalReplicaPolicyKind
	in := segment.ResyncInstall{Through: 2, LastHash: f.ref(2).SHA256, Policy: policy, Checkpoint: record.Hash{9}, TempName: newTempName}
	src := l.rcv.streams[f.stream].src
	if _, err := src.InstallResync(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	src, err := segment.OpenRollingOriginSource(t.Context(), l.rcv.copies, f.stream, l.copyLimit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Append(t.Context(), third); err != nil {
		t.Fatal(err)
	}
	l.mustKeep(l.sim, true, origins[0])
	l.rcv.broken = errors.New("the pointer does not read")
	fillOwn(t, l, 17)
	l.flush()
	c := l.rcv.departed[f.stream]
	if c == nil || c.src == nil || c.gated || c.through != 3 {
		t.Fatalf("not opened without the pointer: %+v", c)
	}
	last := f.ref(1)
	l.rcv.reads(t.Context(), &installedRoot{cuts: map[record.OriginStream]record.SourceCut{f.stream: {Stream: f.stream, Through: 1, Last: &last}}})
	l.flush()
	l.wantCheckpoints("the older checkpoint reads", f.stream, 2)
	if !c.gated {
		t.Fatalf("%+v", c)
	}
}
