package diskfill

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// Attacks of the independent review (docs/reviews/REVIEW-jr3-ordinary-starts.md).

func (w *world) plain(name string, launches ...byte) {
	w.t.Helper()
	for _, l := range launches {
		w.launch(name, nodeC, l)
	}
}

func (w *world) another(name string) {
	w.t.Helper()
	w.disk(name, nodeC, w.authority)
	w.ok(os.RemoveAll(filepath.Join(w.dirs[name], "incarnations")), os.Mkdir(filepath.Join(w.dirs[name], "incarnations"), 0o700))
	w.has(name, stream(nodeC), w.frames(stream(nodeC), 1, 1)...)
}

func (w *world) starts(name string) Input {
	in := w.input()
	in.Starts = w.dirs[name]
	return in
}

func (w *world) knows(l byte) bool {
	return here(filepath.Join(w.dirs["older"], "incarnations", id(l).String()+".json"))
}

// A fill ended and recorded starts without a place. A later fill, with newer pictures and without the disk of then, has to end too.
func TestReviewASecondFillBehindAnEndedOne(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.chain("older", 23)
	w.chain("c", 23)
	w.plain("c", 24, 25)
	if _, err := w.fill(w.starts("c"), nil); err != nil {
		t.Fatal(err)
	}
	w.has("a", stream(nodeA), w.frame(stream(nodeA), 21, 6))
	if _, err := w.fill(w.input(), nil); err != nil {
		t.Errorf("the second fill, never stopped: %v", err)
	}
	if err := cluster.CheckNotShut(w.dirs["older"]); err != nil {
		t.Errorf("no daemon starts: %v", err)
	}
	if _, err := w.fill(w.input(), nil); err != nil {
		t.Errorf("the same command again: %v", err)
	}
}

// An earlier fill gave the one ordinary start its place. C then ran on an older disk by mistake and gave its word there. Neither disk can be filled.
func TestReviewAMistakeBehindAnEarlierFill(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.chain("older", 23)
	w.another("disk1")
	w.chain("disk1", 23)
	w.plain("disk1", 24)
	if _, err := w.fill(w.starts("disk1"), nil); err != nil {
		t.Fatal(err)
	}
	w.plain("older", 25) // it ran on there
	w.another("mistake")
	w.chain("mistake", 23)
	w.plain("mistake", 26)
	w.put("mistake", promise.Directory+"/one", []byte("x"))
	_, err := w.fill(w.input("mistake"), nil)
	if err == nil || !strings.Contains(err.Error(), "fill that one") {
		t.Fatal(err)
	}
	w.dirs["older"], w.dirs["mistake"] = w.dirs["mistake"], w.dirs["older"]
	if _, err := w.fill(w.input("mistake"), nil); err != nil {
		t.Errorf("that one: %v", err)
	}
}

// A new disk has no chain. Its starts are on a disk that is named, but are not taken from there.
func TestReviewADiskWithoutAChainIsNamed(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.chain("older", 23)
	w.another("new")
	w.plain("new", 23, 24, 30)
	if _, err := w.fill(w.starts("new"), nil); err != nil {
		t.Error(err)
	}
}

// A disk whose chain has a place for a start without its record. Old: refused. It is the last trace of start 24.
func TestReviewAnUnsoundChainIsNotSkipped(t *testing.T) {
	for _, older := range [][]byte{nil, {26}} {
		w := newWorld(t)
		w.usual()
		w.chain("older", 23)
		w.plain("older", older...)
		w.chain("c", 23, 24)
		w.ok(os.Remove(filepath.Join(w.dirs["c"], "incarnations", id(24).String()+".json")))
		if p, err := w.fill(w.starts("c"), nil); err == nil && !w.knows(24) {
			t.Errorf("older has %v: start 24 is forgotten, and nobody is told: %+v", older, p.Launches)
		}
	}
}

// The mark is written again with fewer starts. The place of 24 is forgotten behind two stops, though behind one it is refused.
func TestReviewTwoStops(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.chain("older", 23)
	w.chain("c", 23, 24)
	for _, at := range []string{"launch", "begun"} {
		if _, err := w.fill(w.starts("c"), func(what string) error {
			if what == at {
				return errStop
			}
			return nil
		}); !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		_, err := func() (Plan, error) {
			h, err := Hold(t.Context(), w.input())
			w.ok(err)
			defer func() { w.ok(h.Close()) }()
			return h.Plan(t.Context())
		}()
		if !errors.Is(err, ErrRefused) {
			t.Errorf("without the disk of --starts behind a stop at %s: %v", at, err)
		}
	}
}

// 26 was before 24 or behind it, nobody knows. A later fill says it was behind.
func TestReviewAnOrderThatNobodyKnows(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.chain("older", 23, 24)
	w.another("mistake")
	w.chain("mistake", 23)
	w.plain("mistake", 26)
	if _, err := w.fill(w.input("mistake"), nil); err != nil {
		t.Fatal(err)
	}
	w.another("third")
	w.chain("third", 23)
	w.dirs["older"], w.dirs["last"] = w.dirs["third"], w.dirs["older"]
	if _, err := w.fill(w.starts("last"), nil); err != nil {
		t.Fatal(err)
	}
	w.put("older", "cluster.json", []byte(fmt.Sprintf(`{"format_version":1,"cluster_id":"%s","node_id":"%s"}`+"\n", id(1), id(nodeC))))
	l, err := cluster.StartOrdered(t.Context(), w.dirs["older"], id(1), id(nodeC))
	if err == nil {
		t.Errorf("an ordered start goes on, and says the order was %v", l.Earlier())
		w.ok(l.Close())
	}
}

// Random disks, stops and sets of named disks. What is accepted has every start that a named disk, a join record or a mark knew, ends, and is Empty
// when given again; a stopped one goes on with the same disks.
func TestReviewRandomStarts(t *testing.T) { randomStarts(t, 1) }

// The same with a second fill behind the one that ended, with a newer picture of A. And nothing is refused whose starts are all on the named disks.
func TestReviewRandomSecondFills(t *testing.T) { randomStarts(t, 2) }

func randomStarts(t *testing.T, rounds int) {
	accepted, refusedN, stoppedN := 0, 0, 0
	for seed := range int64(80) {
		r := rand.New(rand.NewSource(seed))
		w := newWorld(t)
		w.usual()
		w.another("c2")
		w.ok(os.Remove(filepath.Join(w.dirs["c"], "incarnations", id(23).String()+".json")))
		about := ""
		had := map[string][]byte{}
		for _, name := range []string{"older", "c", "c2"} {
			chain := []byte{23}
			for _, l := range []byte{24, 25}[:r.Intn(3)] {
				chain = append(chain, l)
			}
			w.chain(name, chain...)
			had[name] = slices.Clone(chain)
			about += fmt.Sprintf("%s %v", name, chain)
			for _, l := range []byte{24, 25, 26, 27} {
				if !slices.Contains(chain, l) && r.Intn(3) == 0 {
					w.plain(name, l)
					had[name] = append(had[name], l)
					about += fmt.Sprint("|", l)
				}
			}
			about += "; "
		}
		known := map[byte]bool{}
		note := func(all []byte) {
			for _, l := range all {
				known[l] = true
			}
		}
		if r.Intn(2) == 0 {
			l := byte(24 + r.Intn(4))
			w.join("a", nodeC, l, 1)
			note([]byte{l})
			about += fmt.Sprintf("a knows %d; ", l)
		}
		ended, frame := 0, uint64(5)
		for range 4 * rounds {
			names := [][]string{nil, {"c"}, {"c2"}, {"c", "c2"}}[r.Intn(4)]
			in := w.input(names...)
			if len(names) > 0 && r.Intn(2) == 0 {
				in.Own, in.Starts = in.Own[:len(in.Own)-1], in.Own[len(in.Own)-1]
			}
			stop, n := r.Intn(9), 0
			_, err := w.fill(in, func(what string) error {
				if n++; n > stop {
					return fmt.Errorf("%s: %w", what, errStop)
				}
				return nil
			})
			about += fmt.Sprintf("%v stop %d: %v; ", names, stop, err)
			if errors.Is(err, ErrRefused) {
				if n > 0 {
					t.Fatalf("seed %d: refused behind %d writes: %s", seed, n, about)
				}
				refusedN++
				all := true
				for l := range known {
					on := w.knows(l)
					for _, name := range names {
						on = on || slices.Contains(had[name], l)
					}
					all = all && on
				}
				if all && len(names) > 0 && rounds > 1 && !strings.Contains(err.Error(), "was stopped began") { // that one wants the disks of then
					t.Errorf("seed %d: refused, and the named disks have all: %s", seed, about)
				}
				continue
			}
			for _, name := range names { // its starts are in the mark
				note(had[name])
			}
			if errors.Is(err, errStop) {
				stoppedN++
				if r.Intn(2) == 0 {
					continue // the next one has other disks
				}
				if _, err = w.fill(in, nil); err != nil {
					t.Errorf("seed %d: again: %v: %s", seed, err, about)
					break
				}
			} else if err != nil {
				t.Errorf("seed %d: %v: %s", seed, err, about)
				break
			}
			accepted++
			for l := range known {
				if !w.knows(l) {
					t.Errorf("seed %d: start %d is forgotten: %s", seed, l, about)
				}
			}
			if p, err := w.fill(in, nil); err != nil || !p.Empty() {
				t.Errorf("seed %d: once more: %v: %s", seed, err, about)
			}
			if ended++; ended == rounds {
				break
			}
			frame++
			w.has("a", stream(nodeA), w.frame(stream(nodeA), 21, frame))
		}
	}
	t.Logf("%d accepted, %d refused, %d stopped", accepted, refusedN, stoppedN)
}
