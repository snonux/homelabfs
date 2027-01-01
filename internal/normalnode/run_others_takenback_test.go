package normalnode

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Slice 5b of r15, V1 of part 10 (item 3) on real disks: a successor's first run is taken
// back, the writes of another origin go on behind it, and the next recovery reads them.

// movedClock is a clock that the test moves; the nodes read it from other goroutines.
type movedClock struct {
	start time.Time
	moved atomic.Int64
}

func (c *movedClock) now() time.Time { return c.start.Add(time.Duration(c.moved.Load())) }

// openWithoutCommit cuts A's power at its sync number at of one transaction and reports
// whether the recovery over both disks has a transaction without a COMMIT decision and
// without a result, which a successor's first run takes up. more: there is a later sync.
func openWithoutCommit(t *testing.T, at int) (w *powerWorld, open, more bool) {
	t.Helper()
	w = newPowerWorld(t, 590, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	p := w.power[roleA]
	p.mu.Lock()
	p.at = p.syncs + at
	p.mu.Unlock()
	w.work(1)
	if !w.dark() {
		return w, false, false
	}
	w.net.lose.set(nil)
	w.cut(true)
	r, err := origintxn.Recover(w.othersInput(true))
	if err != nil {
		return w, false, true
	}
	return w, slices.ContainsFunc(r.Transactions(), func(x origintxn.RecoveredTransaction) bool { return x.Outcome == nil && !x.Commit }), true
}

// withoutBsWord drops every word of B on its way to A: A's successor then has a first run
// that waits for the word.
func (w *powerWorld) withoutBsWord() {
	a, b := w.nodes[roleA].launch.Node, w.nodes[roleB].launch.Node
	w.net.lose.set(func(f transport.Frame) bool {
		if f.Kind != transport.NormalControl || f.Source != b || f.Destination != a {
			return false
		}
		c, err := record.DecodeControl(f.Body)
		_, word := c.Payload.(record.OrderKnown)
		return err == nil && word
	})
}

// takenBack begins the successor without B's word and lets its first run wait until it is
// taken back. A write of C that came meanwhile waited behind that run; its operation is
// returned.
func (w *powerWorld) takenBack() record.UUID {
	w.t.Helper()
	clock := &movedClock{start: time.Now()}
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.othersWrites = true
		n.r.roles.cfg.runs.now = clock.now
	}
	w.withoutBsWord()
	if !w.begin() {
		w.t.Fatal("dark")
	}
	w.net.settle()
	m := w.closure().machine
	if b := m.RunsBlocked(); b == nil || !strings.Contains(b.Error(), "WAITING(order-word)") {
		w.t.Fatalf("the successor does not wait for B's word: %v", b)
	}
	waiting := w.asksOfC("three")
	if s, _ := w.toldC(waiting); s.Grant != nil || s.Denied != nil {
		w.t.Fatalf("C's write did not wait behind the first run: %+v", s)
	}
	clock.moved.Add(int64(slotHolderWait + time.Second))
	if err := w.closure().checkHolder(clock.now, slotHolderWait); err != nil {
		w.t.Fatal(err)
	}
	w.net.settle()
	if b := m.RunsBlocked(); b == nil || !strings.Contains(b.Error(), "the successor's first run was taken back") {
		w.t.Fatalf("the first run was not taken back: %v", b)
	}
	if off := w.nodes[roleA].r.adminTransactions().Off; !strings.Contains(off, "the successor's first run was taken back") || !strings.Contains(off, "only a new authority ends this") {
		w.t.Fatalf("the status says %q", off)
	}
	return waiting
}

// V1's history: the old A leaves a transaction without a COMMIT decision. The successor's
// first run for it gets no word of B and is taken back; C's write that waited behind it and
// one more are granted and answered. After the next power cut the recovery reads both under
// the successor's authority, behind the transaction that is still open, and the view of the
// second successor has them and not the transaction. A's own write under that later
// authority follows the same rule (`Recovered.behindOpen`). (Before slice 5b every write
// behind an open transaction was refused; the finer rule is in Recovered.behindOpen.)
func TestBehindAFirstRunThatWasTakenBackAnothersWriteIsRead(t *testing.T) {
	var w *powerWorld
	for at, open, more := 1, false, true; !open; at++ {
		if !more {
			t.Fatal("no cut leaves a transaction without a COMMIT decision")
		}
		w, open, more = openWithoutCommit(t, at)
	}
	ops := []record.UUID{w.takenBack()}
	ops = append(ops, w.asksOfC("four"))
	for i, op := range ops {
		if s, effect := w.toldC(op); !effect {
			t.Fatalf("C's write %d was not answered behind the run that was taken back: %+v", i, s)
		}
	}
	w.net.lose.set(nil)
	w.cut(true)
	r, err := origintxn.Recover(w.othersInput(true))
	if err != nil {
		t.Fatalf("the recovery behind the successor: %v", err)
	}
	if x := r.Transactions(); len(x) != 1 || x[0].Commit || x[0].Outcome != nil {
		t.Fatalf("the transaction: %+v", x)
	}
	read := r.OthersWrites()
	if len(read) != 2 || !read[0].Commit || !read[1].Commit || read[0].Operation != ops[0] || read[1].Operation != ops[1] || len(r.Effects()) != 2 {
		t.Fatalf("read %+v, effects %+v", read, r.Effects())
	}
	start, err := w.recoverOthers()
	if err != nil {
		t.Fatalf("the second successor: %v", err)
	}
	if names := namesOf(start); !slices.Equal(names, []string{"four", script[0][0], "three"}) {
		t.Fatalf("the second successor shows %v", names)
	}
}

// B's session may come long after A's roles behind a takeover. While A refuses each write at its door nobody waits behind the first run, so it
// is not taken back, and goes on with B's word (found by the VM row NewPartnerTransactions: no transaction was decided any more behind it).
func TestAFirstRunWaitsForBsWordWhileNobodyMayWrite(t *testing.T) {
	for name, door := range map[string]func(*closureRuns, *bool){
		"a node that did not look": func(r *closureRuns, shut *bool) {
			r.unasked.Store(&errNotLooked)
			r.looked = func() error {
				if *shut {
					return errNotLooked
				}
				return nil
			}
		},
		"the etcd gate": func(r *closureRuns, shut *bool) { r.shut = func() bool { return *shut } },
	} {
		t.Run(name, func(t *testing.T) {
			var w *powerWorld
			for at, open, more := 1, false, true; !open; at++ {
				if !more {
					t.Fatal("no cut leaves a transaction without a COMMIT decision")
				}
				w, open, more = openWithoutCommit(t, at)
			}
			clock := &movedClock{start: time.Now()}
			for _, n := range w.nodes {
				n.r.roles.cfg.runs.othersWrites = true
				n.r.roles.cfg.runs.now = clock.now
			}
			w.withoutBsWord()
			if !w.begin() {
				t.Fatal("dark")
			}
			w.net.settle()
			shut, runs, m := true, w.closure().runs, w.closure().machine
			door(runs, &shut)
			for range 4 {
				clock.moved.Add(int64(slotHolderWait + time.Second))
				if err := w.closure().checkHolder(clock.now, slotHolderWait); err != nil {
					t.Fatal(err)
				}
			}
			if b := m.RunsBlocked(); b == nil || !strings.Contains(b.Error(), "WAITING(order-word)") || runs.off.Load() != nil {
				t.Fatalf("the first run does not wait for B's word: %v", b)
			}
			shut = false
			w.net.lose.set(nil)
			w.net.open(roleA, roleB)
			if !w.work(3) {
				t.Fatal("dark")
			}
			w.after(3)
			if b := m.RunsBlocked(); b != nil {
				t.Fatalf("behind B's word: %v", b)
			}
		})
	}
}
