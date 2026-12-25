package sequencer_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Several authorities in a row end anywhere, most of them in the run that protects again
// what the one before left open. The last one finishes everything.
func TestCrashesInTheRunOfASuccessor(t *testing.T) {
	resumed := make([]int, 12)
	for seed := range resumed {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(uint64(seed), 43)) //nolint:gosec // a seeded history
			w := beginCrash(t, simulated(t, uint64(seed), vfs.Random), []int{inO1, inA}[seed%2])
			decided := map[uint64]bool{}
			for range 1 + r.IntN(4) {
				for range r.IntN(90) {
					w.move()
				}
				for _, n := range w.nodes[:4] {
					if r.IntN(2) == 0 {
						w.crash(n)
					}
				}
				for number, commit := range w.decisions() {
					if old, ok := decided[number]; ok && old != commit {
						t.Fatalf("request %d was decided twice", number)
					}
					decided[number] = commit
				}
				next := r.Perm(2)
				if err := w.takeover(next[0], next[1]); err != nil {
					t.Fatal(err)
				}
				if w.seq.Resuming() {
					resumed[seed]++
				}
			}
			w.finish(decided)
		})
	}
	n := 0
	for _, x := range resumed {
		n += x
	}
	if n < 12 {
		t.Fatalf("only %d successors had something open", n)
	}
}

// A sync of a node's journal fails, and the frame may be on the disk or not. The node says
// nothing that rests on it, for good. After a restart the disk decides, and that agrees
// with all that anybody was told.
func TestAFailedSyncInARun(t *testing.T) {
	for at, name := range map[int]string{inO1: "origin", inA: "A as sequencer and memory", inA + 10: "A as origin"} {
		origin := inO1
		if at >= 10 {
			at, origin = at-10, inA
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			every := shortStride(max(1, crashEvery(t)/2))
			for k := 1 + origin%every; ; k += every {
				loss := []vfs.LossMode{vfs.Lose, vfs.Keep}[k/every%2] // a torn frame: TestLook4d3ATornFrameInARun
				w := beginCrash(t, simulated(t, uint64(k), loss), origin)
				n := w.nodes[at]
				n.disk.fail = k
				w.settle()
				if !n.disk.hit {
					if k < 30 {
						t.Fatalf("a rename has only %d syncs here", k)
					}
					break
				}
				told := w.told[2].Outcome != nil
				if at == inA && w.seq.Err() == nil && !told {
					t.Fatalf("sync %d of A failed and its engine goes on", k)
				}
				before := len(w.slots())
				w.rename(w.nodes[inO2], 3)
				w.settle()
				if !told && (w.done(3) || len(w.slots()) != before) {
					t.Fatalf("sync %d: a run after it", k)
				}
				w.crash(n)
				decided := w.decisions()
				if err := w.takeover(inA, inB); err != nil {
					t.Fatalf("sync %d: %v", k, err)
				}
				w.finish(decided)
			}
		})
	}
}

// The same on a real file system, where a crash ends the process only: A dies in the middle
// of a run, once by a failed sync of its own journal, and the next authority goes on from
// the files. The sweeps above run on a simulated disk, which loses what was not synced.
func TestACrashInARunOnRealFiles(t *testing.T) {
	for _, c := range []struct{ origin, victim, moves, fail int }{{inO1, inA, 45, 0}, {inA, inB, 45, 0}, {inO1, inO1, 1000, 9}, {inO1, inA, 1000, 14}, {inA, inA, 1000, 23}} {
		t.Run(fmt.Sprint(c), func(t *testing.T) {
			w := beginCrash(t, func(int) *crashDisk {
				d, err := vfs.NewOS(t.Context(), t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				return &crashDisk{Backend: d}
			}, c.origin)
			n := w.nodes[c.victim]
			n.disk.fail = c.fail
			for range c.moves {
				if !w.move() {
					break
				}
			}
			if c.fail > 0 && !n.disk.hit {
				t.Fatal("no sync failed")
			}
			if w.told[2].Outcome != nil {
				t.Fatal("the run ended before the crash")
			}
			w.crash(n)
			decided := w.decisions()
			if err := w.takeover(inA, inB); err != nil {
				t.Fatal(err)
			}
			w.finish(decided)
		})
	}
}

// Until slice 5 no history with an ordinary slot is resumed: whichever node crashed and
// however far the write or a run behind it was. Nobody is told anything new.
func TestAMixedChainIsNotResumed(t *testing.T) {
	for _, victim := range []int{inA, inB, inO1} {
		for _, k := range []int{0, 40, 1000} {
			w := newCrashWorld(t, simulated(t, uint64(k), vfs.Lose))
			w.settle()
			w.setup(w.nodes[inO1])
			w.settle()
			w.write(w.nodes[inO2])
			w.settle()
			w.rename(w.nodes[inO1], 1)
			for range k {
				if !w.move() {
					break
				}
			}
			w.crash(w.nodes[victim])
			told := len(w.told)
			// A's phase role alone sealed its copy here: without the ordinary role's it is not whole.
			if err := w.takeover(inA, inB); !errors.Is(err, origintxn.ErrUnsupported) && (victim == inA || !errors.Is(err, origintxn.ErrWaiting)) {
				t.Fatalf("node %d after %d messages: %v", victim, k, err)
			}
			if len(w.told) != told {
				t.Fatal("somebody was told something")
			}
		}
	}
}

// With the reading of A's own writes switched on (part 9 of the transactions, slice 3a), a
// chain with a chosen ordinary write of another origin than A stays refused by the same
// name: the recovery reads own writes only (item 5).
func TestAnOrdinaryWriteOfAnotherOriginStaysRefused(t *testing.T) {
	for _, k := range []int{0, 40, 1000} {
		w := newCrashWorld(t, simulated(t, uint64(k), vfs.Lose))
		w.settle()
		w.setup(w.nodes[inO1])
		w.settle()
		w.write(w.nodes[inO2])
		w.settle()
		w.rename(w.nodes[inO1], 1)
		for range k {
			if !w.move() {
				break
			}
		}
		w.crash(w.nodes[inA])
		told := len(w.told)
		w.ownWrites = true
		if err := w.takeover(inA, inB); !errors.Is(err, origintxn.ErrUnsupported) || !strings.Contains(err.Error(), "ordinary operation") {
			t.Fatalf("after %d messages: %v", k, err)
		}
		if len(w.told) != told {
			t.Fatal("somebody was told something")
		}
	}
}

// A node that is no holder restarts while nothing is open: the same authority goes on,
// also with runs of its own, at the next position of its journal. B restarts: the runs of
// other nodes go on. One of A's own gets its grant and then holds the closure, as the one
// B of this authority is gone; nothing comes behind it, and the next authority aborts it or goes on.
func TestRestartsUnderTheSameAuthority(t *testing.T) {
	w := beginCrash(t, simulated(t, 5, vfs.Lose), inO1)
	w.settle()
	restart := func(n *crashNode) {
		t.Helper()
		w.crash(n)
		w.settle()
		n.boot()
		n.join()
		for _, x := range w.nodes {
			if x != n && x.launch != w.authority.OwnerPartner && n.launch.Node != w.authority.OwnerPartner.Node {
				if err := x.repl.ExpectIncarnation(n.launch); x.at != n.at && err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	o := w.nodes[inO1]
	restart(o)
	w.connect(w.nodes[inA], o)
	w.settle()
	w.rename(o, 3)
	w.settle()
	if w.told[3].State != origintxn.Committed {
		t.Fatalf("a run of the restarted origin: %+v, engine %v, %s", w.told[3], w.seq.Err(), w.errs())
	}

	b := w.nodes[inB]
	w.crash(b)
	w.rename(o, 4)
	w.settle()
	if w.told[4].State != origintxn.Committed {
		t.Fatalf("a run without B: %+v", w.told[4])
	}
	b.boot()
	if b.launch == w.authority.OwnerPartner {
		t.Fatal("the same launch")
	}
	before := len(w.slots())
	w.rename(w.nodes[inA], 5)
	w.rename(o, 6)
	w.write(o)
	w.settle()
	if got := w.slots(); len(got) != before+1 || w.done(5) || w.done(6) {
		t.Fatalf("behind a run of A's own without B: %v", got)
	}
	decided := w.decisions()
	if err := w.takeover(inA, inB); err != nil {
		t.Fatal(err)
	}
	w.finish(decided)
}

// A session ends at any message of a run and comes again: A sends its messages of the
// open slot again, and the run goes to its end with one answer.
func TestASessionBreaksInARun(t *testing.T) {
	for _, origin := range []int{inO1, inA} {
		peer := origin
		if origin == inA {
			peer = inB
		}
		every := crashEvery(t)
		for k := origin % every; ; k += every {
			w := beginCrash(t, simulated(t, uint64(k), vfs.Lose), origin)
			ended := false
			for range k {
				ended = ended || !w.move()
			}
			w.connect(w.nodes[inA], w.nodes[peer]) // it replaces the old one, with all that was under way there
			w.settle()
			if w.told[2].State != origintxn.Committed || w.seq.Err() != nil {
				t.Fatalf("origin %d, broken after message %d: %+v, engine %v, %s", origin, k, w.told[2], w.seq.Err(), w.errs())
			}
			if got := w.slots(); len(got) != 3+2*12 || slices.Contains(got, record.NormalGrantKind) {
				t.Fatalf("%d slots", len(got))
			}
			if ended {
				break
			}
		}
	}
}

// A restarts: the authority of its old launch never has a Machine again, and one that
// gave out a slot of a run says so.
func TestAMachineOfARunIsSpent(t *testing.T) {
	w := beginCrash(t, simulated(t, 7, vfs.Lose), inO1)
	if !w.machine.Spent() || !w.machine.GaveRun() {
		t.Fatal("a run was given out")
	}
	w.crash(w.nodes[inA])
	w.nodes[inA].boot()
	if a, err := w.nodes[inA].repl.Authorizer().Advertise(); err == nil {
		t.Fatalf("a restarted A speaks for an authority: %x", a)
	}
	if err := w.nodes[inA].repl.Install(w.authority); err != nil {
		t.Fatal(err)
	}
	if w.nodes[inA].repl.Authorizer().Permitted(w.nodes[inA].launch) != 0 {
		t.Fatal("the new launch of A's node has a role under the old authority")
	}
	if _, err := origintxn.NewSequencer(origintxn.Config{Authority: w.authority, Streams: w.nodes[inA].streams, Journals: w.journal, Planner: w.plans,
		Domains: []origintxn.Domain{{ID: uid(81), Kind: record.TxnDomainReader}}, Order: w.machine, Gate: &gate{}}); err == nil {
		t.Fatal("an engine of the new launch under the old authority")
	}
}
