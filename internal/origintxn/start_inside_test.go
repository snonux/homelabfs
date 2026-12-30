package origintxn

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The trace of a node below a start inside an authority counts like one that is read: against
// an old fence of that node, and in what the next start says of the authority.
func TestAStartInsideAnAuthorityRefutesAnOldFence(t *testing.T) {
	w := newSyncWorld(scenarios[0].begin(t))
	a, node := w.a, w.lc.Node
	c := &lineage{authority: a, hash: record.Hash{7}}
	c.all = []*lineage{c}
	in := RecoverInput{Equivalents: []Equivalent{{Authority: c.hash, Holder: a.OwnerPartner, Missing: node, Fence: a.FenceLineage[0]}}}
	if !c.fencedBefore(in, node) {
		t.Fatal("a node without a trace is not fenced")
	}
	before := len(c.traces().Nodes)
	c.from = &inside{alive: []record.UUID{node}}
	if c.fencedBefore(in, node) {
		t.Error("the trace below the start does not refute the fence")
	}
	if got := len(c.traces().Nodes); got != before+1 {
		t.Errorf("%d nodes alive, want %d", got, before+1)
	}
	stranger := record.UUID{0xfe}
	c.from.alive = append(c.from.alive, stranger)
	if got := len(c.traces().Nodes); got != before+2 {
		t.Errorf("a node that was not admitted is lost: %d nodes alive, want %d", got, before+2)
	}
}

// The source cuts of a start count as read: a choice may depend on a frame below them.
func TestAStartInsideAnAuthorityCoversWhatLiesBelow(t *testing.T) {
	stream := record.OriginStream{Origin: record.UUID{1}}
	last := record.NormalRef{Stream: stream, Sequence: 7, SHA256: record.Hash{1}}
	c := &lineage{through: map[record.OriginStream]record.NormalRef{}}
	c.begins(&inside{sources: map[record.OriginStream]record.SourceCut{stream: {Stream: stream, Through: 7, Last: &last}, {}: {}}})
	if len(c.through) != 1 || c.through[stream] != last || len(c.ends) != 1 || c.ends[0].Through != 7 {
		t.Fatalf("covered %v, ends %v", c.through, c.ends)
	}
}

// A copy that is handed on has each frame that is there once: its own, those of the journal that
// it lacks, and those behind the cuts.
func TestAStartInsideAnAuthorityHandsOnWhatIsThere(t *testing.T) {
	node := record.UUID{1}
	b := &inside{dropped: map[record.UUID][][]byte{node: {{1}, {2}}, {2}: {{9}}}}
	if got := b.whole(node, [][]byte{{2}, {3}}, [][]byte{{4}}); !reflect.DeepEqual(got, [][]byte{{2}, {3}, {1}, {4}}) {
		t.Fatalf("%v", got)
	}
}
