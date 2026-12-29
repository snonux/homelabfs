package normalnode

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Task 9d5, slice 6c5b, condition 6 of Core-client-release.md: what the current closure
// checkpoint covers of a stream counts as confirmed. No receiver checkpoint names any frame
// here, so the closure checkpoint is the only word about A's copies.

// coveredWorld is A with its journals, copies and checkpoint store on one disk, as in the
// daemon, and a checkpoint over three slots.
type coveredWorld struct {
	*retireWorld
	c       *CatchUp
	covered record.NormalRef // the last frame of C's stream that the checkpoint has
	root    string           // the store's directory
}

func newCoveredWorld(t *testing.T, seed uint64, edit ...func(*RoleConfig)) *coveredWorld {
	t.Helper()
	w := &coveredWorld{retireWorld: newRetireWorld(t, seed, 3, edit...)}
	w.disk = w.copies.disk
	w.again()
	w.c = w.copies.lifetime(151)
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(t, w.p)
	ref, err := coveredBy(t.Context(), w.disk, w.authority, w.copies.streamOfC())
	if err != nil || ref == nil {
		t.Fatal(ref, err)
	}
	w.covered, w.root = *ref, closurestore.Root+"/"+w.authority.Cluster.String()+"/"+w.authority.Closure.String()+"/"
	return w
}

// whole makes A's copy of C's stream end at frame n, with half of the next one if cut is set,
// and opens it in a new lifetime. It returns the files of before.
func (w *coveredWorld) whole(n uint64, cut bool) map[string]string {
	w.t.Helper()
	w.copies.drops(n+1, w.copies.rcv.Status(w.copies.streamOfC()).Through)
	if cut {
		w.copies.cutCopy(n + 1)
	}
	before := diskFiles(w.t, w.disk)
	w.nodes[roleA].r.retired = retiredState{} // it is in RAM
	w.c = w.copies.lifetime(152)
	return before
}

// refuses wants the copy to be closed, and unchanged.
func (w *coveredWorld) refuses(before map[string]string, reason string) {
	w.t.Helper()
	if st := w.copies.rcv.Status(w.copies.streamOfC()); st.State != receiver.StateFailed {
		w.t.Fatalf("%+v", st)
	}
	w.unchanged(before, reason)
}

// noted wants the note that A lost frames of its copy of C's stream.
func (w *coveredWorld) noted() {
	w.t.Helper()
	name := "replica-lost-v3" + strings.TrimPrefix(segment.OriginDirectory(w.copies.streamOfC()), "origin-v3") + "/lost"
	if _, err := w.disk.Stat(w.t.Context(), name); err != nil {
		w.t.Fatal("no note of the loss: ", err)
	}
}

// unchanged wants the copy to be unknown for reason, and no byte on the disk to have changed
// but for the note of a loss.
func (w *coveredWorld) unchanged(before map[string]string, reason string) {
	w.t.Helper()
	if aside := w.copies.rcv.SetAside(); len(aside) != 0 {
		w.t.Fatalf("set aside %v", aside)
	}
	w.copies.unknown("a copy that nobody may rest on", w.c, reason)
	after := diskFiles(w.t, w.disk)
	for name := range after {
		if _, had := before[name]; !had && strings.HasPrefix(name, "origin-v3/") {
			delete(after, name) // the empty own stream of the new lifetime
		}
	}
	for _, files := range []map[string]string{before, after} {
		maps.DeleteFunc(files, func(name, _ string) bool { return strings.HasPrefix(name, "replica-lost-v3") })
	}
	if !maps.Equal(before, after) {
		w.t.Fatal("the disk was changed")
	}
}

func TestCutFrameOfAClosureCheckpoint(t *testing.T) {
	unlink := func(w *coveredWorld, name string) {
		if err := w.disk.Simulator.Unlink(t.Context(), w.root+name); err != nil {
			t.Fatal(err)
		}
	}
	behind := func(w *coveredWorld) { // frames that no checkpoint has
		w.more(2)
		w.net.settle()
		w.copies.feedAll()
	}
	t.Run("a covered frame", func(t *testing.T) {
		w := newCoveredWorld(t, 9980)
		before := w.whole(w.covered.Sequence-1, true)
		if l := w.copies.rcv.Lost(); len(l) != 1 || l[0].Through != w.covered.Sequence-1 || l[0].Confirmed != w.covered.Sequence || !l[0].Cut {
			t.Fatalf("lost %+v", l)
		}
		w.unchanged(before, "it lost frames that it had")
		w.noted()
		w.copies.feedAll()
		if l, aside := w.copies.rcv.Lost(), w.copies.rcv.SetAside(); len(l) != 0 || len(aside) != 1 || aside[0].Sequence != w.covered.Sequence {
			t.Fatalf("lost %+v, set aside %+v", l, aside)
		}
		if err := w.copies.rcv.Holds(t.Context(), w.covered); err != nil {
			t.Fatal(err)
		}
		w.copies.knows("the next lifetime", w.copies.lifetime(153), w.covered.Sequence)
	})
	t.Run("the frame behind the covered ones", func(t *testing.T) {
		w := newCoveredWorld(t, 9981)
		behind(w)
		w.whole(w.covered.Sequence, true)
		if aside := w.copies.rcv.SetAside(); len(aside) != 1 || aside[0].Sequence != w.covered.Sequence+1 {
			t.Fatalf("set aside %+v", aside)
		}
		w.copies.knows("the covered frames", w.c, w.covered.Sequence)
		w.copies.feedAll()
	})
	t.Run("a covered frame that is gone", func(t *testing.T) {
		w := newCoveredWorld(t, 9982)
		w.whole(w.covered.Sequence-1, false)
		if st := w.copies.rcv.Status(w.copies.streamOfC()); st.State != receiver.StateOK {
			t.Fatalf("%+v", st)
		}
		reason := fmt.Sprintf("ended at %d when it was opened, and this node had confirmed %d", w.covered.Sequence-1, w.covered.Sequence)
		w.copies.unknown("a copy that ends before it", w.c, reason)
		w.noted()
		if refused := w.c.refusedCopies(w.c.round); len(refused) != 1 || !strings.Contains(refused[0].Err.Error(), reason) {
			t.Fatalf("the status has %+v", refused)
		}
		w.copies.feedAll()
		w.copies.unknown("it came again, unproven", w.c, reason)
		w.copies.knows("the next lifetime", w.copies.lifetime(153), w.covered.Sequence)
	})
	t.Run("a copy that was made again", func(t *testing.T) {
		w := newCoveredWorld(t, 9987)
		w.copies.drops(1, w.covered.Sequence)
		dir := strings.TrimSuffix(w.copies.copyFile(1), "/s00000000000000000001.hfsn")
		if err := w.disk.Simulator.Rename(t.Context(), dir, dir+"-gone"); err != nil {
			t.Fatal(err)
		}
		w.nodes[roleA].r.retired = retiredState{} // it is in RAM
		c := w.copies.lifetime(152)
		w.copies.unknown("no copy", c, "no copy of it is open")
		w.noted()
		if _, err := w.copies.rcv.Need(t.Context(), w.copies.streamOfC()); err != nil {
			t.Fatal(err)
		}
		w.copies.unknown("an empty copy", c, "a closure checkpoint covers it up to frame")
		w.copies.feedAll()
		w.copies.knows("the covered frame, with its hash", c, w.covered.Sequence)
	})
	for i, k := range []struct {
		name string
		ruin func(w *coveredWorld)
	}{
		{"CURRENT is damaged", func(w *coveredWorld) { damage(t, w.disk.Simulator, w.root+"CURRENT", nil) }},
		{"CURRENT is lost", func(w *coveredWorld) { unlink(w, "CURRENT") }},
		{"the manifest is damaged", func(w *coveredWorld) { damage(t, w.disk.Simulator, w.root+"manifest-", nil) }},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := newCoveredWorld(t, 9983+uint64(i))
			behind(w)
			k.ruin(w)
			if _, err := coveredBy(t.Context(), w.disk, w.authority, w.copies.streamOfC()); !errors.Is(err, closurestore.ErrCorrupt) {
				t.Fatal(err)
			}
			through := w.copies.rcv.Status(w.copies.streamOfC()).Through
			w.whole(through, false)
			if st := w.copies.rcv.Status(w.copies.streamOfC()); st.State != receiver.StateOK || st.Through != through {
				t.Fatalf("a whole copy: %+v", st)
			}
			w.copies.unknown("a whole copy", w.c, "closure checkpoint cannot be read")
			w.refuses(w.whole(w.covered.Sequence, true), "closure checkpoint cannot be read")
		})
	}
	t.Run("no store", func(t *testing.T) {
		w := newCoveredWorld(t, 9986)
		for name := range diskFiles(t, w.disk) {
			if strings.HasPrefix(name, w.root) && !strings.HasSuffix(name, "/") {
				unlink(w, strings.TrimPrefix(name, w.root))
			}
		}
		w.whole(w.covered.Sequence-1, true)
		if aside := w.copies.rcv.SetAside(); len(aside) != 1 {
			t.Fatalf("set aside %+v", aside)
		}
		w.copies.knows("no store", w.c, w.covered.Sequence-1)
	})
}
