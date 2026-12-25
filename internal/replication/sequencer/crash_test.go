package sequencer_test

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Without a crash the whole goes through, over the carrier and on the journals.
func TestCrashWorldWithoutACrash(t *testing.T) {
	w := newCrashWorld(t, simulated(t, 1, vfs.Lose))
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	w.write(w.nodes[inO2])
	for i, o := range []int{inO1, inA, inO2, inA} {
		w.rename(w.nodes[o], uint64(i+1))
		w.write(w.nodes[inO1])
		w.settle()
		if w.told[uint64(i+1)].State != origintxn.Committed {
			t.Fatalf("request %d: %+v, engine %v, %s", i+1, w.told, w.seq.Err(), w.errs())
		}
	}
	if n := len(w.slots()); n != 3+5+4*12 {
		t.Fatalf("%d slots: %v", n, w.slots())
	}
}

// errs is what the nodes that live complain about.
func (w *crashWorld) errs() string {
	out := ""
	for i, n := range w.nodes {
		if err := n.carrier.LastError(); err != nil {
			out += fmt.Sprintf("carrier %d: %v; ", i, err)
		}
		if len(n.failed) > 0 {
			out += fmt.Sprintf("roles %d: %v; ", i, n.failed)
		}
	}
	return out
}

// decisions reads the durable chosen decisions off the disks: true is a COMMIT.
func (w *crashWorld) decisions() map[uint64]bool {
	w.t.Helper()
	out := map[uint64]bool{}
	for _, n := range w.nodes {
		if n.down {
			n.sources = map[record.OriginStream]*segment.OriginSource{} // it reads what the crash left
		}
		if n.refused != nil {
			continue
		}
		frames, err := n.frames()
		if err != nil {
			w.t.Fatal(err)
		}
		grants := map[record.NormalRef]record.TxnDecision{}
		for _, raw := range frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			switch p := r.Payload.(type) {
			case record.OriginFragment:
				g, err := record.DecodeNormal(p.GrantBytes)
				if err != nil {
					w.t.Fatal(err)
				}
				if d, ok := g.Payload.(record.TxnDecision); ok {
					ref, err := record.NormalReference(p.GrantBytes)
					if err != nil {
						w.t.Fatal(err)
					}
					grants[ref] = d
				}
			case record.OriginChoice:
				if d, ok := grants[p.Grant]; ok && p.Choice == 1 {
					out[d.ID.Request.Number] = d.Outcome == record.TxnCommit
				}
			}
		}
	}
	return out
}

// finish drives a successor to its end over an ordinary write that waits from the start,
// sends every request again through another node, and checks the whole history.
func (w *crashWorld) finish(decided map[uint64]bool) {
	w.t.Helper()
	open := 0
	for _, x := range w.recovered.Transactions() {
		if x.Outcome == nil {
			open++
		}
	}
	w.write(w.nodes[inO2])
	w.settle()
	kinds := w.slots()
	at := slices.Index(kinds, record.NormalGrantKind)
	count := func(kind uint16) (n int) {
		for _, k := range kinds[:max(at, 0)] {
			if k == kind {
				n++
			}
		}
		return n
	}
	if at < 0 || count(record.TxnResultKind) != open || w.recovered.Affine() && count(record.TxnAffinityKind) != 2 || count(record.TxnSessionKind) != len(w.recovered.Sessions()) {
		w.t.Fatalf("the write is slot %d, %d transactions were open: %v, engine %v, %s", at+1, open, kinds, w.seq.Err(), w.errs())
	}
	if w.seq.Resuming() || w.plans.shut {
		w.t.Fatal("still resuming")
	}
	if !w.seq.SessionOpen(w.session) || !w.seq.AffinityOpen() {
		w.setup(w.nodes[inO2])
		w.settle()
	}
	for number := range w.requests {
		w.rename(w.nodes[inO2], number)
		w.settle()
	}
	for number := range w.requests {
		visible := 0
		for _, n := range w.plans.visible {
			if n == number {
				visible++
			}
		}
		told, ok := w.told[number]
		commit, fixed := decided[number]
		if !ok || (told.State == origintxn.Committed) != (visible == 1) || visible > 1 || fixed && commit != (told.State == origintxn.Committed) {
			w.t.Fatalf("request %d: answer %+v (%v), visible %d times, decided %v (%v); engine %v, %s", number, told, ok, visible, commit, fixed, w.seq.Err(), w.errs())
		}
	}
	w.slots() // one order without a gap; the engine's own graph knows no write
}

// begin is a closure with a session, one finished rename and a second one under way.
func beginCrash(t *testing.T, disk func(int) *crashDisk, origin int) *crashWorld {
	t.Helper()
	w := newCrashWorld(t, disk)
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	w.rename(w.nodes[inO1], 1)
	w.settle()
	w.rename(w.nodes[origin], 2)
	return w
}

// Each node of a run, or A with its B, crashes at every message of a rename. Under the
// same authority nothing goes past the open run. The next authority resumes it before
// any write, keeps each decision and each answer, and shows no effect twice.
func TestACrashAtEveryMessageOfARun(t *testing.T) {
	every, first := shortStride(crashEvery(t)), 0
	for _, origin := range []int{inO1, inA} {
		for _, c := range []struct {
			name    string
			victims []int
		}{{"A", []int{inA}}, {"B", []int{inB}}, {"O", []int{inO1}}, {"A and B", []int{inA, inB}}, {"all", []int{inA, inB, inO1, inO2}}} {
			name, victims := c.name, c.victims
			if origin == inA && name == "O" {
				continue
			}
			first += 2
			from := first % every // of this sub-test: it runs after the loop, when first is the last one's
			t.Run(fmt.Sprintf("origin %d, %s", origin, name), func(t *testing.T) {
				t.Parallel()
				stuck := 0
				for k := from; ; k += every {
					w := beginCrash(t, simulated(t, uint64(k), vfs.Random), origin)
					ended := false
					for range k {
						ended = ended || !w.move()
					}
					for _, v := range victims {
						w.crash(w.nodes[v])
					}
					if w.passed() {
						stuck++
					}
					decided := w.decisions()
					next := [2]int{inA, inB}
					if k%2 == 1 {
						next = [2]int{inB, inA}
					}
					if err := w.takeover(next[0], next[1]); err != nil {
						t.Fatalf("after message %d: %v", k, err)
					}
					w.finish(decided)
					if ended {
						if k < 80 {
							t.Fatalf("a rename has only %d messages", k)
						}
						break
					}
				}
				if name == "O" && stuck < 60/every {
					t.Fatalf("the open run held the closure only %d times", stuck)
				}
			})
		}
	}
}

func (w *crashWorld) done(number uint64) bool {
	p, ok := w.seq.Progress(record.RequestID{Session: w.session, Number: number})
	return ok && p.Reply.Outcome != nil
}

// crashEvery is how many messages lie between two crashes of a sweep. HFS_CRASH_EVERY=1 is
// the whole one, of several minutes of CPU.
func crashEvery(t *testing.T) int {
	n, err := strconv.Atoi(cmp.Or(os.Getenv("HFS_CRASH_EVERY"), "11"))
	if err != nil || n < 1 {
		t.Fatal("HFS_CRASH_EVERY")
	}
	return n
}

// shortStride is the step of a sweep over the crash points of a run: n, and with -short three
// times n, so that the quick set takes every third of the points that the full run takes. The
// five sweeps that use it were 84 of the package's 150 s of CPU, which with -short did not fit
// into the quick set's limit on four cores. The full run, without -short, is as it was, and so
// is a run of these tests by name without -short, as the quick set does for a changed test.
func shortStride(n int) int {
	if testing.Short() {
		return 3 * n
	}
	return n
}

// passed lets those that are left go on, asks for one more rename, and reports whether the
// open run kept it back. Half a run is never passed by another.
func (w *crashWorld) passed() bool {
	w.t.Helper()
	w.settle()
	a := w.node(w.authority.Sequencer)
	if a == nil {
		return false
	}
	before := len(w.slots())
	w.rename(w.nodes[inO2], 3)
	w.settle()
	second, third := w.done(2), w.done(3) // A's word: the answer may have gone to a dead origin
	if err := w.seq.Err(); err != nil {
		w.t.Fatal(err)
	}
	if third && !second || !third && len(w.slots()) != before {
		w.t.Fatalf("request 3 went past request 2: %v, %v", w.told, w.slots())
	}
	return !third
}
