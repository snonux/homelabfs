package normalnode

import (
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of "A recovery from whole disks asks the seal at the end of a copy".

// sealIt puts the true seal of the last instance of node m's copy of of at its end, or the first n bytes of it aside. It wants the
// copy to end where an instance is full, as a real seal does, or takes the instance as it is.
func (w *cutWorld) sealIt(m int, d *vfs.Simulator, of record.OriginStream, last uint64, n int, aside bool) string {
	w.t.Helper()
	var frames [][]byte
	index := (last - 1) / 4
	for at := index*4 + 1; at <= last; at++ {
		raw := w.was[m][copyFrame(of, at)]
		if raw == nil {
			w.t.Fatalf("node %d has no frame %d", m, at)
		}
		frames = append(frames, raw)
	}
	seal, dir := sealOf(int(index), int(index*4+1), frames), copyDirectory(of)
	if n > 0 {
		seal = seal[:n]
	}
	name := fmt.Sprintf("%s/x%020d.seal", dir, index)
	if aside {
		name = fmt.Sprintf("%s%s/x%020d.%x.partial", replicaAside, strings.TrimPrefix(dir, "replica-v3/"), index, sha256.Sum256(seal))
	}
	putFile(w.t, d, name, seal)
	return name
}

func (w *cutWorld) nodeOf(of record.OriginStream) int {
	return slices.IndexFunc(w.nodes[:], func(n *simNode) bool { return n.launch.Node == of.Origin })
}

// The seal is at B's or C's copy of each origin, of every length that a cut leaves, in the copy or aside, behind real trims. With
// whole disks it changes nothing, and with the disk of the origin in an older state nobody gives a history.
func TestReview8aEachSealOfEachCopy(t *testing.T) {
	w := newCutWorld(t, 701, vfs.Lose)
	w.serve()
	w.known(4)
	w.trimmedAll(nil)
	w.more()
	w.rounds()
	type end struct {
		m    int
		of   record.OriginStream
		last uint64
	}
	var ends []end
	for _, m := range []int{roleB, roleC} {
		for o := range w.nodes {
			if o == m {
				continue
			}
			of := w.svc[o].current().own.Stream()
			ends = append(ends, end{m, of, w.svc[m].current().receiver.Status(of).Through})
		}
		w.aside(m)
	}
	w.more()
	ends = slices.DeleteFunc(ends, func(e end) bool { // no true seal without a next frame at the origin
		next := false
		w.files(w.disksOf(w.nodeOf(e.of)), segment.OriginDirectory(e.of), func(name string) bool { return strings.HasSuffix(name, ".hfsn") }, func(name string, _ []byte) {
			next = next || fileNumber(name) > e.last
		})
		return !next
	})
	if len(ends) < 3 {
		t.Fatalf("%d copies to look at", len(ends))
	}
	w.stop2()
	w.cut(true)
	got, whole := w.recovered()
	sameHistory(t, "no seal", got, whole)
	for _, e := range ends {
		for _, n := range []int{0, 1, 20, 39, 40, 60} {
			for _, aside := range []bool{false, true} {
				if n == 0 && aside {
					continue
				}
				what := fmt.Sprintf("node %d, copy of %x to %d, %d bytes, aside %v", e.m, e.of.Origin[:2], e.last, n, aside)
				o := w.left(what, 1, vfs.Keep)
				w.olderIn(o.disks[e.m], copyDirectory(e.of), e.last) // the copy ends at the seal
				w.sealIt(e.m, o.disks[e.m], e.of, e.last, n, aside)
				got, err := w.recoveredFrom(o)
				if err != nil {
					t.Errorf("%s: %v", what, err)
					continue
				}
				sameHistory(t, what, got, whole)
				// Now nobody else has more, and the origin is in an older state.
				o = w.left(what, 2, vfs.Keep)
				for m := range o.disks {
					if n := w.nodes[m].launch.Node; n == e.of.Origin {
						w.older(o.disks[m], e.of, e.last)
					} else {
						w.olderIn(o.disks[m], copyDirectory(e.of), e.last)
					}
				}
				w.sealIt(e.m, o.disks[e.m], e.of, e.last, n, aside)
				if _, err := w.recoveredFrom(o); err == nil {
					t.Errorf("%s, origin in an older state: a history without that frame", what)
				}
			}
		}
	}
}

// The birth record of a journal root is no data, but only as a directory of that name at the root. Anything else of that name is
// looked at as ever.
func TestReview8aOnlyTheBirthTreeIsSkipped(t *testing.T) {
	w := newCutWorld(t, 702, vfs.Lose)
	w.serve()
	w.more()
	w.rounds()
	w.stop2()
	w.cut(true)
	_, whole := w.recovered()
	for name, waits := range map[string]bool{"birth-v1/x/launch": false, "birth-v1": true, "origin-v3/birth-v1/x": true, "birth-v2/x": true} {
		o := w.left(name, 1, vfs.Keep)
		d := o.disks[roleA]
		for i := range name {
			if name[i] == '/' {
				if err := d.Mkdir(t.Context(), name[:i], 0o700); err != nil && !os.IsExist(err) {
					t.Log(err)
				}
			}
		}
		putFile(t, d, name, []byte("anything"))
		got, err := w.recoveredFrom(o)
		if (err != nil) != waits {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil {
			sameHistory(t, name, got, whole)
		}
	}
}
