package origintxn

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Exercise the source check directly so selection cannot mask a duplicate
// by refusing the empty end first. A disk other than the origin cannot
// contribute that end.
func TestReviewMixedEmptyEndFirst(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	for _, s := range v.Streams {
		if len(s.Frames) == 0 {
			continue
		}
		ref, err := record.NormalReference(s.Frames[0])
		if err != nil {
			t.Fatal(err)
		}
		m := record.ClosureCheckpoint{Sources: []record.SourceCut{{Stream: s.Stream, Anchor: 1, Through: 1, Last: &ref}}}
		empty := selection.End{Stream: s.Stream}
		full := selection.End{Stream: s.Stream, First: 1, Through: 1, Frames: map[uint64]record.NormalRef{1: ref}}
		c := lineage{authority: v.Authority, disks: []selection.Disk{
			{Node: id(244), Ends: []selection.End{empty}},
			{Node: s.Stream.Origin, Ends: []selection.End{full}},
		}}
		if ends, err := c.checkpointSources(m); err != nil || !ends.contains(ref) {
			t.Fatalf("one own end: %v", err)
		}
		c.disks[1].Ends = []selection.End{empty, full}
		if _, err := c.checkpointSources(m); !errors.Is(err, ErrContradiction) {
			t.Fatalf("empty then full: %v", err)
		}
		m.Sources[0].Through, m.Sources[0].Last = 0, nil
		c.disks[1].Ends = []selection.End{empty, empty}
		if _, err := c.checkpointSources(m); !errors.Is(err, ErrContradiction) {
			t.Fatalf("two empty ends: %v", err)
		}
		return
	}
	t.Fatal("no source frames")
}
