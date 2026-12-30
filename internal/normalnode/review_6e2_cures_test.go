package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (w *cutWorld) frame6e2(of *SharedJournal, n uint64) (raw []byte) {
	w.t.Helper()
	if err := eachFrame(w.t.Context(), CheckpointStream{Stream: of.Stream(), Source: of}, func(b []byte, ref record.NormalRef) (bool, error) {
		if ref.Sequence == n {
			raw = slices.Clone(b)
		}
		return raw == nil, nil
	}); err != nil || raw == nil {
		w.t.Fatal(n, err)
	}
	return raw
}

// C lost its power within the first frames of the successor, and a node looks at the disks for that same successor
// again, without a record of the takeover. Nobody reads the successor's own journals then, so no disk can show that frame.
// Red before the cure.
func TestReview6e2ACutCopyOfTheSuccessor(t *testing.T) {
	w := newCutWorld(t, 6203, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(3)
	of := w.svc[roleA].current().own.Stream()
	w.stop2()
	w.cut(true)
	w.recovered()
	before := w.left("", 1, vfs.Keep)
	if _, err := w.recoveredFrom(before); err != nil {
		t.Fatal(err)
	}
	of.Epoch, of.Journal = w.authority.Volumes[0].Epoch, record.UUID{77}
	of.Generation, of.Configuration = w.authority.Volumes[0].Generation, w.authority.Volumes[0].Configuration
	o := w.left("", 1, vfs.Keep)
	putFile(t, o.disks[roleC], copyFrame(of, 1), nil)
	if _, err := w.recoveredFrom(o); err != nil {
		t.Error(err)
	}
}

// C lost its power while it copied a frame of A's, and a part of what it had written in the middle never came to its disk. The receiver
// set that end aside when C came back, and A sent the frame again. Everything is whole, and nothing is left to
// wait for. Red before the cure: a cut end needs a whole header alone, and atOrigin wants each byte of it.
func TestReview6e2AnEndWithAHoleWasSetAside(t *testing.T) {
	w := newCutWorld(t, 6204, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(3)
	w.passes(1)
	w.rounds()
	of := w.svc[roleA].current().own
	last := w.svc[roleC].current().receiver.Status(of.Stream()).Through
	half := w.frame6e2(of, last)
	half = half[:len(half)*3/4]
	w.stop2()
	w.cut(true)
	look5cOn(w.powerWorld)
	clear(half[len(half)/2 : len(half)/2+100])
	for _, aside := range []bool{true, false} {
		o := w.left("", 1, vfs.Keep)
		if aside {
			putFile(t, o.disks[roleC], fmt.Sprintf("%s%s/s%020d.00.partial", replicaAside, strings.TrimPrefix(copyDirectory(of.Stream()), "replica-v3/"), last), half)
		}
		if _, err := w.recoveredFrom(o); err != nil {
			t.Errorf("set aside %v: %v", aside, err)
		}
	}
}

// The power goes at a sync of one node while the others copy its frames: that of one node, or of all. What was not synced is
// lost, torn or kept at random. No recovery says that a disk is in an older state, and each one that goes on has
// every write that was answered by then. Red before the cure, for ends with a hole.
func TestReview6e2PowerCutsWhileFramesAreCopied(t *testing.T) {
	for victim := range roles {
		t.Run(fmt.Sprint(victim), func(t *testing.T) {
			t.Parallel()
			w := newCutWorld(t, 6206+uint64(victim), vfs.Lose)
			w.serve()
			if !w.work(1) {
				t.Fatal("dark")
			}
			w.known(3)
			w.trimmedAll(nil)
			type at struct {
				outage
				done int64
			}
			var done atomic.Int64
			var cuts []at
			done.Store(int64(w.writes))
			p := w.power[victim]
			p.mu.Lock()
			from := p.syncs
			p.each = func(sync int) {
				n := sync - from
				if len(cuts) >= 60 {
					return
				}
				loss := []vfs.LossMode{vfs.Tear, vfs.Random}[n%2]
				nodes := [][]int{{victim}, {roleA, roleB, roleC}, {roleB, roleC}}[n%3]
				cuts = append(cuts, at{w.left(fmt.Sprintf("sync %d, mode %d, nodes %v", n, loss, nodes), uint64(10*n+victim), loss, nodes...), done.Load()})
			}
			p.mu.Unlock()
			for range 3 {
				w.more()
				done.Store(int64(w.writes))
				w.passes(1)
			}
			p.mu.Lock()
			p.each = nil
			p.mu.Unlock()
			w.stop2()
			w.cut(true)
			look5cOn(w.powerWorld)
			good, why := 0, map[string]int{}
			for _, o := range cuts {
				got, err := w.recoveredFrom(o.outage)
				if err != nil {
					key := "other: " + err.Error()
					for _, s := range []string{"WAITING(disk)", "was cut off", "not read whole"} {
						if strings.Contains(err.Error(), s) {
							key = s
						}
					}
					why[key]++
					if key == "WAITING(disk)" || !errors.Is(err, origintxn.ErrWaiting) {
						t.Errorf("%s: %v", o.what, err)
					}
					continue
				}
				good++
				names := names6e2(got)
				for i := range o.done {
					for _, name := range []string{fmt.Sprint("own ", i+1), fmt.Sprint("theirs ", i+1)} {
						if !slices.Contains(names, name) {
							t.Errorf("%s: without %s", o.what, name)
						}
					}
				}
			}
			t.Log(len(cuts), "cuts,", good, "went on,", why)
		})
	}
}
