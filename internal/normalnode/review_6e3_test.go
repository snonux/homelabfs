package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

// remove has every node remove what is over.
func (w *cutWorld) remove6e3() {
	w.t.Helper()
	for m := range w.nodes {
		w.aside(m)
		if err := w.svc[m].removeEnded(w.t.Context(), w.svc[m].current()); err != nil {
			w.t.Fatal(m, err)
		}
	}
}

// The power of A goes at any sync of the authorities before, with a slot open and grants that nobody chose. The journals of those
// authorities go behind a start of a later one. The next successor has the history of the full replay, and counts
// from the same serial.
func TestReview6e3AuthoritiesThatEndedWithinASlot(t *testing.T) {
	for i := range 2 * review6e3Worlds() {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(63, i))
			w := newEndedWorld(t, 6300+i)
			var before []record.NormalAuthority
			lives := 1 + rng.IntN(2)
			for range lives {
				w.serve()
				p := w.power[roleA]
				p.mu.Lock()
				p.at = p.syncs + 5 + rng.IntN(70)
				p.mu.Unlock()
				if w.work(3) {
					t.Log("it did all")
				}
				before = append(before, w.authority)
				w.stop2()
				w.cut(rng.IntN(2) == 0)
				w.stop()
			}
			w.serve()
			if !w.work(3) {
				t.Fatal("dark")
			}
			w.known(3)
			w.trimmedAll(nil)
			w.remove6e3()
			for _, a := range before {
				if !w.allEndedGone(a) {
					t.Fatal("something is left")
				}
			}
			w.stop2()
			w.cut(true)
			got, whole := w.recovered()
			sameHistory(t, "after the removal", got, whole)
			w.stop()
			w.serve()
			w.more()
		})
	}
}

// The list of authorities lacks the first one, as a list that somebody took from the journals does. While the disks
// have a journal of it, the recovery refuses the list by that. Behind the removal it still does, by the history.
func TestReview6e3AListThatLacksARemovedAuthority(t *testing.T) {
	w := newEndedWorld(t, 6310)
	first := w.second()
	w.quiet()
	was := w.left("before", 1, vfs.Keep)
	w.remove6e3()
	if !w.allEndedGone(first) {
		t.Fatal("something is left")
	}
	w.stop2()
	w.cut(true)
	w.recovered()
	now := w.left("behind", 1, vfs.Keep)
	for _, o := range []outage{was, now} {
		_, err := w.find(func(e *runEvidence) {
			e.Starts, e.Copies, e.Predecessors = nil, nil, e.Predecessors[1:]
			for i := range e.Disks {
				e.Disks[i].Root = o.disks[i]
			}
		})
		t.Log(o.what, err)
		if err == nil || !strings.Contains(err.Error(), "that the control root does not name") {
			t.Errorf("%s: %v", o.what, err)
		}
	}
}

// One own journal of an authority that is over is damaged. That one cannot be judged, and stays. The others go.
// The pass ended at the first one that it could not judge (D1).
func TestReview6e3ADamagedJournalHoldsTheOthers(t *testing.T) {
	w := newEndedWorld(t, 6320)
	first := w.second()
	m := roleA
	w.aside(m)
	own := segment.OriginDirectory(w.svc[m].current().own.Stream())
	node := own[:strings.LastIndex(own, "/")]
	node = node[strings.LastIndex(node, "/"):]
	var ofA []string
	for _, name := range w.under(w.disksOf(m), first) {
		if strings.HasPrefix(name, "origin-v3/") && strings.Contains(name, node) && strings.HasSuffix(name, ".hfsn") {
			ofA = append(ofA, name)
		}
	}
	slices.Sort(ofA)
	raw := append([]byte(nil), w.was[m][ofA[len(ofA)/2]]...)
	raw[len(raw)/2] ^= 1
	if err := w.disksOf(m).Unlink(t.Context(), ofA[len(ofA)/2]); err != nil {
		t.Fatal(err)
	}
	(&begunWorld{powerWorld: w.powerWorld}).put(w.disksOf(m), ofA[len(ofA)/2], raw)
	for range 3 {
		if err := w.svc[m].removeEnded(t.Context(), w.svc[m].current()); err == nil || !strings.Contains(err.Error(), "cannot be read whole, and stays") {
			t.Errorf("the damaged journal is not reported: %v", err)
		}
	}
	for _, name := range w.under(w.disksOf(m), first) {
		if !strings.HasPrefix(name, ofA[0][:strings.LastIndex(ofA[0], "/")]) {
			t.Fatalf("%s stays too", name)
		}
	}
}

// badSync fails one SyncDir.
type badSync struct {
	*vfs.Simulator
	fail string
}

func (b *badSync) SyncDir(ctx context.Context, name string) error {
	if name == b.fail {
		return errors.New("killed")
	}
	return b.Simulator.SyncDir(ctx, name)
}

// The process dies between the move and the sync of the parents, and the next start empties what it finds. Then the
// power goes. No part of a journal comes back.
func TestReview6e3AMoveThatWasNotSynced(t *testing.T) {
	w := newEndedWorld(t, 6330)
	first := w.second()
	w.stop2()
	c := w.svc[roleC]
	disk := w.disksOf(roleC)
	c.journals.backend = disk
	streams, err := c.endedStreams(t.Context(), first, w.authority)
	if err != nil || len(streams) == 0 {
		t.Fatal(err)
	}
	parts := 0
	for i, e := range streams {
		o := w.left("", uint64(i), vfs.Keep)
		d := o.disks[roleC]
		dir := e.directory()
		was := 0
		w.files(d, dir, func(string) bool { was++; return false }, nil)
		if err := e.moveAway(t.Context(), &badSync{d, dir[:strings.LastIndex(dir, "/")]}); err == nil {
			t.Fatal("no error")
		}
		// The next start empties it, and the power goes before the sync of that.
		if err := emptyTrash(t.Context(), &badSync{d, reclaimDirectory + "/" + endedTrash + fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))}); err == nil {
			t.Fatal("no error")
		}
		for seed := range uint64(40) {
			d, err := d.Crashed(vfs.Config{Seed: seed, DataLoss: vfs.Lose, NamespaceLoss: vfs.Random})
			if err != nil {
				t.Fatal(err)
			}
			left := 0
			if _, err := d.Stat(t.Context(), dir); err == nil {
				w.files(d, dir, func(string) bool { left++; return false }, nil)
			}
			if left != 0 && left != was {
				parts++
				t.Logf("%s has %d of %d files", dir, left, was)
			}
		}
	}
	if parts > 0 {
		t.Errorf("%d disks have a part of a journal in its place", parts)
	}
}

// Random writes, starts and trims of random nodes over three authorities, each cut anywhere between them. After each, a recovery
// from every part of the stores of starts either has the history of the full replay or waits: for a start by name, or for what B gave up below one.
func TestReview6e3RandomRemovals(t *testing.T) {
	for i := range review6e3Worlds() {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(631, i))
			w := newEndedWorld(t, 6400+i)
			waited, went, removed := 0, 0, 0
			var before []record.NormalAuthority
			for life := range 3 {
				w.serve()
				if !w.work(life + 1) {
					t.Fatal("dark")
				}
				w.rounds()
				if rng.IntN(4) > 0 || life == 0 {
					w.known(2)
				}
				for range 6 + rng.IntN(10) {
					switch m := rng.IntN(roles); rng.IntN(4) {
					case 0:
						if w.writes < 17 {
							w.more()
						}
					case 1:
						w.svc[m].step(t.Context())
						w.carry()
					default:
						if err := w.trim(m); err != nil && !errors.Is(err, errTrimNoStart) {
							t.Fatal(m, err)
						}
					}
				}
				for _, a := range before {
					for m := range w.nodes {
						if len(w.under(w.disksOf(m), a)) == 0 {
							removed++
						}
					}
				}
				before = append(before, w.authority)
				w.stop2()
				w.cut(rng.IntN(2) == 0)
				got, whole := w.recovered()
				sameHistory(t, fmt.Sprintf("life %d", life), got, whole)
				for part := range 7 {
					got, err := w.find(func(e *runEvidence) {
						e.Starts = nil
						for m, s := range w.stores {
							if part&(1<<m) != 0 {
								e.Starts = append(e.Starts, s)
							}
						}
					})
					// Since 6f2 B gives up in memory what lies below the start that it knows, so without its store the evidence can lack that.
					if errors.Is(err, errNoStart) || errors.Is(err, origintxn.ErrWaiting) && part&(1<<roleB) == 0 {
						waited++
						continue
					}
					if err != nil {
						t.Fatalf("life %d, stores %03b: %v", life, part, err)
					}
					went++
					sameHistory(t, fmt.Sprintf("life %d, stores %03b", life, part), got, whole)
				}
				w.stop()
			}
			t.Logf("%d writes, %d of 9 removals, %d waited, %d went on", w.writes, removed, waited, went)
		})
	}
}

func review6e3Worlds() uint64 {
	if n, err := strconv.ParseUint(os.Getenv("HOMELABFS_REVIEW_6E3"), 10, 32); err == nil {
		return n
	}
	return 2
}

// What journal-repair-tail asks of the disks. It refuses every repair on a node of whose own journals another disk has more than its own
// does (journalPlan.shorter), or which has less of a copy than it confirmed (Result.Short): that disk lost data. A removal is no loss.
// It leaves a mark, and the scan refuses such a disk by that: it took the removal for a loss, or for a word that nobody has the frame (W1).
func TestReview6e3TheWitnessOfARepairAndARemoval(t *testing.T) {
	w := newEndedWorld(t, 6340)
	w.serve()
	for life := range 2 { // no trims, since the scan refuses a disk with one
		if !w.work(life + 1) {
			t.Fatal("dark")
		}
		w.known(2)
		w.quiet()
		if life == 0 {
			w.stop2()
			w.cut(true)
			w.stop()
			w.serve()
		}
	}
	scan := func(m int, q tornwitness.Question) tornwitness.Result {
		t.Helper()
		r, err := tornwitness.Scan(t.Context(), w.disksOf(m), q, nil)
		if err != nil {
			t.Fatal(m, err)
		}
		return r
	}
	// The question is about the running authority, or about the end of A's journal in the one that is over.
	now := tornwitness.Question{Stream: w.svc[roleA].current().own.Stream(), Sequence: 1 << 30}
	over := now
	for _, name := range sortedKeys6e3(scan(roleB, now).Journals) {
		s, err := tornwitness.ParseStream(name)
		if err != nil {
			t.Fatal(err)
		}
		if s.Origin == now.Stream.Origin && s.Epoch < now.Stream.Epoch {
			over.Stream, over.Sequence = s, scan(roleB, now).Journals[name]
		}
	}
	lost := func(when string) {
		t.Helper()
		var all [roles]tornwitness.Result
		for m := range w.nodes {
			all[m] = scan(m, now)
			for _, c := range all[m].Short {
				t.Errorf("%s: node %d has a copy up to frame %d and confirmed %d: a loss", when, m, c.Held, c.Confirmed)
			}
		}
		for m, n := range w.nodes {
			for x := range w.nodes {
				for name, last := range all[x].Journals {
					if s, _ := tornwitness.ParseStream(name); s.Origin == n.launch.Node && all[m].Journals[name] < last {
						t.Errorf("%s: node %d has its own journal of epoch %d up to frame %d, and node %d up to %d: a loss", when, m, s.Epoch, all[m].Journals[name], x, last)
					}
				}
			}
		}
	}
	lost("before")
	was := scan(roleB, over)
	if was.Clear() {
		t.Fatal("B does not name the frame")
	}
	w.aside(roleA)
	if err := w.svc[roleA].removeEnded(t.Context(), w.svc[roleA].current()); err != nil {
		t.Fatal(err)
	}
	refused := func(when string, nodes ...int) {
		t.Helper()
		for _, m := range nodes {
			for _, q := range []tornwitness.Question{now, over} {
				if _, err := tornwitness.Scan(t.Context(), w.disksOf(m), q, nil); !errors.Is(err, tornwitness.ErrUnread) || !strings.Contains(err.Error(), segment.EndedMark) {
					t.Errorf("%s: node %d is a witness: %v", when, m, err)
				}
			}
		}
	}
	refused("A removed, the others not yet", roleA)
	w.remove6e3()
	refused("all removed", roleA, roleB, roleC)
}

func sortedKeys6e3(m map[string]uint64) []string { return slices.Sorted(maps.Keys(m)) }
