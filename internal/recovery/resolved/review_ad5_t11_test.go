package resolved

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// How many journals with a frame a recovery takes. The plan lets a node have about 205 of its own launches write, so B and C
// have about 410 together. Of A's node nobody counts them.
func TestReviewT11HowManyJournalsFit(t *testing.T) {
	old, p, pair := closed(t)
	next, err := Successor(old, p, id(77), pair, []record.Hash{{7}})
	if err != nil {
		t.Fatal(err)
	}
	fits := func(n int) error {
		r := record.NormalRecovery{Authority: next, Predecessors: []record.NormalAuthority{old}, IssuedThrough: 1}
		for i := range n {
			l := record.Launch{Node: old.Sequencer.Node, Incarnation: id(9)}
			v := old.Volumes[0]
			s := record.OriginStream{Cluster: old.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: l.Node, Journal: id(1)}
			binary.BigEndian.PutUint32(s.Journal[:4], uint32(i+1))
			last := record.NormalRef{Stream: s, Sequence: 1, Creator: l, Kind: record.NormalFrontierKind, SHA256: sha256.Sum256(s.Journal[:])}
			r.Sources = append(r.Sources, record.SourceCoverage{Stream: s, Holder: next.Sequencer, Through: 1, Last: last})
			r.Graph = append(r.Graph, record.RecoveryNode{Frame: last})
		}
		_, err := encode(&r)
		return err
	}
	low, high := 1, 5000
	for low+1 < high {
		mid := (low + high) / 2
		if err := fits(mid); err == nil {
			low = mid
		} else if errors.Is(err, ErrTooLarge) {
			high = mid
		} else {
			t.Fatal(err)
		}
	}
	t.Logf("%d journals fit", low)
	if low < 2*410 {
		t.Fatal("B and C within the plan do not fit")
	}
}
