package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// review7aFiles are the whole frames of A's own journal as a power cut left them.
func review7aFiles(w *powerWorld) map[string]bool { return filesOfNode(w, roleA) }

// filesOfNode is review7aFiles for the own journal of any node.
func filesOfNode(w *powerWorld, role int) map[string]bool {
	w.t.Helper()
	last := w.lineage[len(w.lineage)-1]
	hash, err := record.NormalAuthorityHash(last)
	if err != nil {
		w.t.Fatal(err)
	}
	l := &diskLook{root: w.disks[role], node: w.nodes[role].launch.Node, authorities: w.lineage}
	if err := l.walk(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	out := map[string]bool{}
	for _, s := range l.streams[hash] {
		dir := segment.OriginDirectory(s)
		entries, err := readEntries(w.t.Context(), w.disks[role], dir)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, e := range entries {
			if !strings.HasPrefix(e.Name, "s") {
				continue
			}
			f, err := w.disks[role].Open(w.t.Context(), dir+"/"+e.Name, os.O_RDONLY, 0)
			if err != nil {
				w.t.Fatal(err)
			}
			info, err := f.(vfs.Statter).Stat(w.t.Context())
			if err != nil {
				w.t.Fatal(err)
			}
			raw := make([]byte, info.Size)
			if _, err := f.ReadAt(w.t.Context(), raw, 0); err != nil && !errors.Is(err, io.EOF) {
				w.t.Fatal(err)
			}
			_ = f.Close()
			if _, err := record.DecodeNormal(raw); err == nil {
				out[string(raw)] = true
			}
		}
	}
	return out
}

// Whatever sync of A the power goes at, and however the disk loses, A has every frame that B's seal gives of it.
func TestReview7aAHasWhatBSealed(t *testing.T) {
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for order := range 2 {
			cuts, held := 0, 0
			step := 9 // of some 130; HOMELABFS_ALL_CUTS=1 takes every one
			if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
				step = 1
			}
			for at := 1 + order; ; at += step {
				w := newPowerWorld(t, uint64(9300+at), loss)
				w.power[roleA].at = at
				ok := w.begin()
				if order == 0 {
					ok = ok && w.work(1)
				}
				if ok {
					if own, sent := w.own("own"); sent {
						_ = w.accepted(own)
					}
					ok = !w.dark()
				}
				if order == 1 && ok {
					ok = w.work(1)
				}
				w.power[roleA].cut()
				w.net.settle() // what A sent before the power went still comes to B
				w.cut(false)
				var frames [][]byte // none if the power went before B had its roles
				if n := len(w.sealed); n > 0 {
					frames = w.sealed[n-1].Frames
				}
				has := review7aFiles(w)
				for _, raw := range frames {
					ref, err := record.NormalReference(raw)
					if err != nil {
						t.Fatal(err)
					}
					held++
					if !has[string(raw)] {
						t.Errorf("loss %v, order %d, sync %d: B holds frame %d of kind %d, which A's disk does not have", loss, order, at, ref.Sequence, ref.Kind)
					}
				}
				if ok {
					break
				}
				cuts++
			}
			t.Logf("loss %v, order %d: %d cuts, %d frames", loss, order, cuts, held)
			if cuts < 5 || held == 0 {
				t.Fatal("it does not reach the rule")
			}
		}
	}
}

// S4 reads "my RAM is not lost" of B's report as "I never accepted a step of a write of A's own". With kind 34 in B's
// journal that is no longer what it says.
func TestReview7aTheWordOfBAboutAnOwnWrite(t *testing.T) {
	for _, c := range []struct {
		renames int
		own     bool
	}{{0, true}, {1, false}, {1, true}, {0, false}} {
		for _, noOwn := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d transactions, own %v, said to have none %v", c.renames, c.own, noOwn), func(t *testing.T) {
				k := newKeeping(t, 9320, c.renames, c.own)
				r := k.report()
				out, err := r.seal(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				frames, whole := k.kept(r)
				if !whole {
					t.Fatal("no set")
				}
				ofC := k.nodes[roleC].launch
				other, err := survey.Seal(k.old, k.promise, survey.Disk{Reporter: ofC, Lifetimes: []record.Launch{ofC}, LostRAM: true})
				if err != nil {
					t.Fatal(err)
				}
				gone := k.old.Sequencer
				a := survey.Attempt{Authority: k.old, Promise: k.promise, Excluded: []record.Launch{gone}, NoOwnWrites: noOwn}
				proven, err := survey.LostSequencer(a, []record.Launch{gone}, slices.Concat(out.Set.Records, other.Records))
				if len(frames) == 0 {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				t.Logf("S4: %+v, %v", proven, err)
				a.Equivalents = proven
				if err == nil {
					d, err := survey.Decide(a, []survey.Report{out.Report, other})
					t.Logf("the choice: ready %v, quarantined %v, %+v, %v", d.Ready(), d.Quarantined(), d.Blocks, err)
				}
				if err == nil && proven[0].Own == selection.OwnUnaccepted {
					t.Errorf("S4 has it proven that B accepted no step of A's own work, and B's set has %d frames of it", len(frames))
				}
				if noOwn && !errors.Is(err, survey.ErrOwnDenied) {
					t.Errorf("A is said to have had no work of its own, B's set has %d frames of it, and S4 takes the word: %v", len(frames), err)
				}
			})
		}
	}
}

// Who holds the journal's lock without an append (a trim, a checkpoint, a resync does) holds up the report no longer than the
// asker waits, as before kind 34: EndWork and settled wait with its context.
func TestReview7aTheSetWaitsNoLongerThanItsAsker(t *testing.T) {
	k := newKeeping(t, 9330, 0, true)
	r := k.report()
	j, err := k.journals().Journal(t.Context(), k.ownOf())
	if err != nil {
		t.Fatal(err)
	}
	held, let, over := make(chan struct{}), make(chan struct{}), make(chan error, 2)
	go func() { over <- j.Exclusive(context.Background(), func() error { close(held); <-let; return nil }) }()
	<-held
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	sealed := make(chan error, 1)
	go func() { _, err := r.seal(ctx); sealed <- err }()
	select {
	case err := <-sealed:
		if err == nil {
			t.Error("a report beside a held journal")
		}
	case <-time.After(2 * time.Second):
		t.Error("the report still waits, 20 times as long as its asker")
		close(let)
		t.Log(<-sealed)
		t.Log(<-over)
		return
	}
	close(let)
	t.Log(<-over)
}

// A set that the report has no room for is written all the same, and then no later launch of B makes a report either. Without
// the write a new start would have.
func TestReview7aASetWithoutRoomEndsEveryLaterReport(t *testing.T) {
	works := func(d *reportDisk) (n int64) {
		for _, j := range d.disk.Journals {
			for _, raw := range j.Frames {
				n += record.WorkOf(raw)
			}
		}
		return n
	}
	for _, write := range []bool{false, true} {
		k := newKeeping(t, 9340, 1, true)
		r := k.report()
		d, err := r.read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		most := works(d) + 4<<10
		if write {
			r.most = most
			if _, err := r.seal(t.Context()); !errors.Is(err, survey.ErrTooLarge) {
				t.Fatalf("%v", err)
			}
		}
		k.boot(roleB)
		next := k.report()
		next.most = most
		if _, err := next.seal(t.Context()); err != nil {
			t.Errorf("the set was tried %v: the next launch makes no report: %v", write, err)
		}
	}
}
