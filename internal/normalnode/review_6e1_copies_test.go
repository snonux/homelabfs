package normalnode

import (
	"fmt"
	"testing"
)

// L1: the copies alone are trimmed, the power goes within that, and no store of the starts is handed in. The own journals
// have everything, so the recovery has the history of the untrimmed disks, also where B released slots whose frames
// are gone from its copy, or both wait.
func TestReview6e1TrimmedCopiesWithoutAStart(t *testing.T) {
	for seed := range uint64(4) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := newReview6e1World(t, 6700+seed)
			w.life()
			for role := range w.nodes {
				k, ok := w.p[role].starts.Last()
				if !ok {
					continue
				}
				s, _, ok, err := w.p[role].starts.LoadDigest(t.Context(), k.Digest)
				if err != nil || !ok {
					t.Fatal(ok, err)
				}
				for _, c := range s.Checkpoint.Manifest.Sources {
					if dir := copyDirectory(c.Stream); !w.missing(role, dir) {
						w.trimSome(role, dir, c.Stream, c.Through)
					}
				}
			}
			w.given = nil
			gone := 0
			for _, g := range w.gone {
				gone += len(g)
			}
			want, refused := w.full()
			got, err := w.recovered(tries)
			if (refused == nil) != (err == nil) {
				t.Fatalf("the full replay says %v, over trimmed copies %v", refused, err)
			}
			t.Logf("%d gone, %v", gone, err)
			if err == nil {
				sameHistory(t, "trimmed copies", got, want)
			}
		})
	}
}
