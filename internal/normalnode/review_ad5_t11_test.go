package normalnode

// Attacks of the independent review of T11 (docs/reviews/REVIEW-ad5-t11.md).

import (
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The power leaves the name of the recovery and only a part of its bytes, or none, at one node. The attempt is over. The next one, by
// the next launch, seals without a mark, chooses the same history and writes a recovery of its own at both.
func TestReviewT11TheNameOfARecoveryWithoutItsBytes(t *testing.T) {
	for victim := range 2 {
		for _, part := range []int64{0, 1, 100, 2} { // 2: a half
			t.Run(fmt.Sprintf("node %d, %d", victim, part), func(t *testing.T) {
				x := aWorld(t, 970)
				if err := x.selects(); err != nil {
					t.Fatal(err)
				}
				var says record.ReportChosen
				for i := range victim + 1 {
					var err error
					if says, err = x.says(record.ReportRecover, i); err != nil {
						t.Fatal(err)
					}
				}
				n := x.nodes[victim]
				name := fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(says.At.Stream), says.At.Sequence)
				f, err := n.disk.Open(t.Context(), name, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				info, err := n.disk.Stat(t.Context(), name)
				if err != nil {
					t.Fatal(err)
				}
				size := part
				if part == 2 {
					size = info.Size / 2
				}
				if err := f.Truncate(t.Context(), size); err != nil {
					t.Fatal(err)
				}
				if err := f.Sync(t.Context()); err != nil {
					t.Fatal(err)
				}
				_ = f.Close()
				first := *x.q.Agreed
				for _, n := range x.nodes {
					n.crash()
				}
				next, ok := x.w.chooses(x.nodes[0], x.nodes[1], 2)
				if !ok {
					t.Fatal("the certificate is gone")
				}
				if err := next.toM4(); err != nil {
					t.Fatal(err)
				}
				next.holds()
				if next.q.Agreed.History != first.History {
					t.Fatal("another history")
				}
			})
		}
	}
}

// Part 19 and resolved.Recovery say that no disk has a closed graph, as an acceptance of B was only ever in its memory. That is not the
// reason: for a write of B or C it is A that accepts, in its own journal, and the copies at B and C have each acceptance that a
// certificate there names. B accepts only writes of A's own clients, which no cut has today. The graph is not closed because Recovery
// names only its ends.
func TestReviewT11TheAcceptancesAreOnTheDisk(t *testing.T) {
	x := aWorld(t, 970)
	if err := x.toM4(); err != nil {
		t.Fatal(err)
	}
	frames := map[record.NormalRef][]byte{}
	b, err := x.at(0).pair(t.Context(), x.q.Survey)
	if err != nil {
		t.Fatal(err)
	}
	acceptances, work := map[bool]int{}, int64(0)
	var named []record.NormalRef
	for _, j := range b.disk.disk.Journals {
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			frames[ref] = raw
			if work += record.WorkOf(raw); ref.Kind == record.NormalAcceptanceKind && ref.Creator != x.w.authority.Sequencer {
				t.Fatal("an acceptance by another launch than A")
			}
			if s, ok := f.Payload.(record.SlotSelection); ok {
				named = append(named, s.Acceptance)
			}
		}
	}
	for _, ref := range named {
		acceptances[frames[ref] != nil]++
	}
	t.Logf("%d slots take %d bytes of work: %d of them fit into the limit of the plan", x.q.Agreed.Through, work, record.MaxReportWork*int64(x.q.Agreed.Through)/work) //nolint:gosec // small
	var r record.NormalRecovery
	for _, raw := range x.nodes[0].frames() {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := f.Payload.(record.NormalRecovery); ok {
			r = p
		}
	}
	err = record.VerifyNormalGraph(r, frames)
	t.Logf("of the acceptances that certificates name %d are on the disk, %d are not. %d frames in the graph: %v", acceptances[true], acceptances[false], len(r.Graph), err)
	if err == nil || acceptances[true] == 0 || acceptances[false] > 0 {
		t.Fatal("what the review says of it is not so")
	}
}
