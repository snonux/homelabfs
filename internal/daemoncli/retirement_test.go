package daemoncli

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Task 9d5, slice 6c2: with all_origin_retirement the memory role of A, in three real
// daemons over real sockets and disks, releases what A's own copies have. Without the
// key the same writes stay held.
func TestRetirementReleasesTheMemoryRole(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			s := newCheckpointCluster(t)
			for m := range s.configs {
				s.configs[m].AllOriginRetirement = on
				writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
			}
			s.run(everyFourSlots())
			a := s.serves[0].node.Replication()
			file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
			for n := range 7 {
				s.must(1+n%2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprint(n))})
			}
			results := map[int]uint64{1: s.lastResult(1), 2: s.lastResult(2)}
			for m, through := range results {
				s.converged(m, s.own(m), through)
			}
			if on {
				s.await("the releases", func() bool { return a.HeldResults() == 0 })
			}
			s.await("a checkpoint", func() bool { return s.checkpoints(0).Published >= 1 })
			if !on && a.HeldResults() != 8 {
				t.Fatalf("A holds %d results, want all 8", a.HeldResults())
			}
			if got := s.must(1, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 8}).Data; string(got) != "6" {
				t.Fatalf("B reads %q", got)
			}
			s.must(2, createCommand(s.root(2), "after"))
			streams := map[int]record.OriginStream{1: s.own(1), 2: s.own(2)}
			s.stop()
			for m, stream := range streams { // the frames of the released slots: A's copy and the origin's own
				copied, own := s.framesOf(0, stream), s.framesOf(m, stream)
				if uint64(len(copied)) < results[m] || uint64(len(own)) < results[m] {
					t.Fatalf("daemon %d: %d frames, A's copy %d, want %d", m, len(own), len(copied), results[m])
				}
				for n := range results[m] {
					if string(copied[n]) != string(own[n]) {
						t.Fatalf("daemon %d, frame %d differs in A's copy", m, n+1)
					}
				}
			}
		})
	}
}
