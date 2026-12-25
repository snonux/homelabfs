package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 4d-4g part 3, slice 3b, and of K2 (r15-one-order-4d4g3b, bb51bb23), my own
// attacks: what a successor shows over own writes of A. Report: REVIEW-r15-4d4g-2.md,
// part 2h.

// lookOn switches the reading of own writes on at each node, as each launch needs it.
func (w *powerWorld) lookOn() {
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.ownWrites = true
	}
}

// lookCutAt takes the power of A at its at-th sync from now on.
func (w *powerWorld) lookCutAt(at int) {
	p := w.power[roleA]
	p.mu.Lock()
	p.at = p.syncs + at
	p.mu.Unlock()
}

// lookHeld holds a successor's view against what the clients of the own writes were told:
// a write that was answered with its effect is shown, and one whose client was told that
// it has no effect, or that was denied or withdrawn, is not.
func (w *powerWorld) lookHeld(when string, names []string, told []origin.Status) {
	w.t.Helper()
	for i, name := range names {
		s, shown := told[i], w.shows(name)
		switch {
		case effect(s) && !shown:
			w.t.Fatalf("%s: %s was answered %+v, and the successor does not show it", when, name, s)
		case shown && (s.State == origin.Replied && s.NoEffect || s.Denied != nil || s.Withdrawn):
			w.t.Fatalf("%s: the client of %s was told %+v, and the successor shows it", when, name, s)
		case shown && s.Grant == nil:
			w.t.Fatalf("%s: the successor shows %s, which never had a grant", when, name)
		}
	}
}

// Own writes between transactions, over A's real end: a rename, an own write, a rename, an
// own write, with A's power cut at each sync from the first own write on, alone or with B.
// The successor begins, shows what was answered and nothing that was refused, gives each
// answered rename its answer again, and does the rest of the script behind it. So the place
// of an own write among the transactions is the one that A's view had.
func TestLook3bOwnWritesBetweenTransactions(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			names := []string{"before", "behind"}
			most := 0
			for at := 1; ; at++ {
				w := newPowerWorld(t, 230, vfs.Lose)
				if !w.begin() || !w.work(1) {
					t.Fatal("dark")
				}
				w.lookCutAt(at)
				var asks []ownAsk
				asks = append(asks, w.asks(names[0]))
				if !w.dark() && w.work(2) && !w.dark() {
					asks = append(asks, w.asks(names[1]))
				}
				cut := w.dark()
				told := make([]origin.Status, len(names))
				answered := 0
				for i, a := range asks {
					told[i] = a.status()
					if effect(told[i]) {
						answered++
					}
				}
				w.net.lose.set(nil)
				w.cut(both)
				w.lookOn()
				w.finish() // begins, asks each rename again, and does the rest of the script
				w.lookHeld(fmt.Sprintf("cut %d", at), names, told)
				if !cut {
					if answered != 2 {
						t.Fatalf("without a cut %d own writes were answered", answered)
					}
					t.Logf("%d cuts; up to %d own writes were answered behind a cut", at-1, most)
					return
				}
				most = max(most, answered)
			}
		})
	}
}

// A second takeover in the middle of the first successor's start (a cut in the middle of
// the redo): two own writes around a rename are answered, A and B lose their power, and
// the successor's own power goes at each of its syncs while it begins. The next successor
// shows each own write, once: a redo that came twice would not fit, and the install would
// be refused.
func TestLook3bASecondTakeoverInTheMiddleOfTheStart(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			names := []string{"before", "behind"}
			for at := 1; ; at++ {
				w := newPowerWorld(t, 231, vfs.Lose)
				if !w.begin() || !w.work(1) {
					t.Fatal("dark")
				}
				first := w.asks(names[0])
				if !w.work(2) {
					t.Fatal("dark")
				}
				second := w.asks(names[1])
				told := []origin.Status{first.status(), second.status()}
				if !effect(told[0]) || !effect(told[1]) {
					t.Fatalf("the own writes were answered %+v", told)
				}
				w.cut(both)
				w.lookOn()
				w.lookCutAt(at)
				began := w.begin()
				if began {
					began = w.work(2) && !w.dark()
				}
				if !began {
					w.cut(both)
					w.lookOn()
				} else { // the successor is through its start: no cut any more
					p := w.power[roleA]
					p.mu.Lock()
					p.at = 0
					p.mu.Unlock()
				}
				w.finish()
				w.lookHeld(fmt.Sprintf("cut %d of the successor", at), names, told)
				if began {
					t.Logf("%d cuts go through the start of a successor", at-1)
					return
				}
			}
		})
	}
}

// An own write behind a transaction that is still open, which the recovery refuses and no
// test of the author makes. A's power goes at each sync of a rename, so that some cuts
// leave the transaction open. The successor begins, and before anybody asks for the rename
// again an own write is asked for under the successor. Then the power goes again. If the
// nodes can make that history, the next recovery must not lose an answered write; what it
// does is logged: it goes on, or it is refused by the name of the rule.
func TestLook3bAnOwnWriteBehindATransactionThatIsOpen(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			on, refused, answeredAndRefused := 0, 0, 0
			for at := 1; ; at++ {
				w := newPowerWorld(t, 232, vfs.Lose)
				if !w.begin() || !w.work(1) {
					t.Fatal("dark")
				}
				w.lookCutAt(at)
				cut := !w.work(2) || w.dark()
				w.net.lose.set(nil)
				w.cut(both)
				w.lookOn()
				if !w.begin() {
					t.Fatalf("cut %d: the successor does not begin", at)
				}
				write := w.asks("behind")
				told := write.status()
				w.cut(both)
				w.lookOn()
				_, err := w.recoverOwn()
				switch {
				case err == nil:
					on++
					w.lookOn()
					w.finish()
					w.lookHeld(fmt.Sprintf("cut %d", at), []string{"behind"}, []origin.Status{told})
				case errors.Is(err, fsapi.Unsupported) && strings.Contains(err.Error(), "behind the open transaction"):
					refused++
					if effect(told) {
						answeredAndRefused++
					}
				default:
					t.Fatalf("cut %d: the recovery behind an own write of the successor (%+v): %v", at, told, err)
				}
				if !cut {
					t.Logf("%d cuts: %d times the next recovery goes on, %d times it is refused for an own write behind an open transaction, %d of them over an answered write", at, on, refused, answeredAndRefused)
					return
				}
			}
		})
	}
}

// What a client of the hand-driven own write was told against the successor, at each sync
// of A, and a retry: a write that the successor shows is known to its ledger, so the same
// request under the same operation gets no second grant, whether its client was answered
// before the cut or not; a write that it does not show can be asked for again.
func TestLook3bARetryOfAWriteThatWasNeverAnswered(t *testing.T) {
	shownUnanswered := 0
	for at := 1; ; at++ {
		w := newPowerWorld(t, 233, vfs.Lose)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		w.lookCutAt(at)
		write, granted := w.own("own")
		cut := w.dark()
		told := write.told()
		w.net.lose.set(nil)
		w.cut(true)
		w.lookOn()
		if !w.begin() {
			t.Fatalf("cut %d: the successor does not begin", at)
		}
		shown := w.shows("own")
		switch {
		case effect(told) && !shown:
			t.Fatalf("cut %d: answered %+v and not shown", at, told)
		case shown && !granted:
			t.Fatalf("cut %d: shown and never granted", at)
		case shown && !effect(told):
			shownUnanswered++
		}
		if granted && write.request.Wire.Operation == write.operation {
			cl, before := w.closure(), len(w.a.grants)
			again := write.request
			again.Launch = w.nodes[roleA].launch
			err := cl.sequence(t.Context(), func(ctx context.Context) error {
				if err := cl.machine.Submit(again); err != nil {
					return err
				}
				_, err := cl.pump(ctx, again.Wire.Operation)
				return err
			})
			if fresh := len(w.a.grants) - before; shown && fresh != 0 {
				t.Fatalf("cut %d: the successor shows the write and grants its retry again (%v)", at, err)
			}
		}
		if !cut {
			t.Logf("%d cuts; behind %d of them the successor shows a write whose client had no answer (a durable COMMIT counts: part 9, item 2)", at-1, shownUnanswered)
			return
		}
	}
}

// K2 without any look at the holder, at an A with runs and without the client path: the
// rights of A are stopped in each order in the middle of an own write. The stop itself
// sweeps. Soon nobody waits at A's origin, and A names an own slot exactly when one is open.
func TestLook3bK2TheStopsWithoutALook(t *testing.T) {
	for _, order := range []string{"sequencer", "origin", "sequencer, origin", "origin, sequencer", "at once"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			named := 0
			for cut := 0; ; cut++ {
				r := newRunWorldWith(t, 234, func(_ int, c *RoleConfig) { withRunRights(c) })
				r.readyChecked()
				_, lost := r.cutAfter(cut)
				w := r.asks("own")
				wasLost := lost()
				r.net.lose.set(nil)
				a, cl := r.nodes[roleA].r, r.closure()
				if a.resumes() {
					t.Fatal("this world has the client path")
				}
				switch order {
				case "sequencer":
					stopAll(t, a, fence.SequencerGate)
				case "origin":
					stopAll(t, a, fence.OriginChoice)
				case "sequencer, origin":
					stopAll(t, a, fence.SequencerGate)
					stopAll(t, a, fence.OriginChoice)
				case "origin, sequencer":
					stopAll(t, a, fence.OriginChoice)
					stopAll(t, a, fence.SequencerGate)
				default:
					var wg sync.WaitGroup
					for _, k := range ofA {
						wg.Go(func() { rightOf(t, a, k).Stop() })
					}
					wg.Wait()
					stopAll(t, a, ofA...)
				}
				r.net.settle()
				s, werr := lookEnds(t, w)
				if errors.Is(werr, context.DeadlineExceeded) {
					t.Fatalf("cut %d: the client waits on with no look at the holder: %+v, the origin says %v", cut, s, w.origin.Blocked())
				}
				if s.State == origin.Replied && s.NoEffect == r.shows("own") {
					t.Fatalf("cut %d: the client is told %+v, shown %v", cut, s, r.shows("own"))
				}
				h, open := cl.machine.Holder()
				own := open && !cl.machine.RunSlot() && h.Launch == r.nodes[roleA].launch
				var wait *ownWait
				deadline := time.Now().Add(2 * time.Second) // the stop's own sweep is another goroutine
				for errors.As(a.RestartWait(), &wait) != own && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if errors.As(a.RestartWait(), &wait) != own {
					t.Fatalf("cut %d: an own slot is open: %v; A says: %v", cut, own, a.RestartWait())
				}
				if own {
					named++
				}
				r.carriersWell()
				if wasLost == 0 {
					t.Logf("%d cuts, %d times A names the slot", cut+1, named)
					return
				}
			}
		})
	}
}

// The refusal of an own write behind an open transaction, over evidence that no node makes:
// a rename and an own write behind it were answered, and the test takes the rename's last
// result, and what follows from it, out of every journal, so that the transaction is open
// and the own write stands behind its claim. Whatever the recovery says, it must not read
// the history as clean; what it says is logged.
func TestLook3bAnOwnWriteBehindAnOpenTransactionByChangedEvidence(t *testing.T) {
	for _, both := range []bool{false, true} {
		w := newPowerWorld(t, 235, vfs.Lose)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		if !w.work(2) {
			t.Fatal("dark")
		}
		write := w.asks("behind")
		if s := write.status(); !effect(s) {
			t.Fatalf("the own write: %+v", s)
		}
		w.cut(both)
		in := w.ownEvidence()
		r, err := origintxn.Recover(in)
		if err != nil || len(r.OwnWrites()) != 1 || len(r.Effects()) != 3 || r.Effects()[2].Own == nil {
			t.Fatalf("unchanged: %v", err)
		}
		taken := 0
		without := func(frames [][]byte) [][]byte {
			frames, last := append([][]byte(nil), frames...), -1
			for i, raw := range frames {
				rec, err := record.DecodeNormal(raw)
				if err != nil {
					continue // a ledger's entry of another kind
				}
				if _, is := rec.Payload.(record.TxnResult); is {
					last = i
				}
			}
			if last < 0 {
				return frames
			}
			taken++
			return append(frames[:last], frames[last+1:]...)
		}
		for j := range in.Journals {
			in.Journals[j].Frames = without(in.Journals[j].Frames)
		}
		for j := range in.Equivalents {
			in.Equivalents[j].Frames = without(in.Equivalents[j].Frames)
		}
		for j := range in.Witnesses {
			in.Witnesses[j].Ledger = without(in.Witnesses[j].Ledger)
		}
		if taken == 0 {
			t.Fatal("no journal has the result of the second rename")
		}
		r, err = origintxn.Recover(in)
		if err == nil {
			t.Fatalf("B too %v: without the result of the rename before it the recovery reads %d effects and %d own writes, and is not refused", both, len(r.Effects()), len(r.OwnWrites()))
		}
		t.Logf("B too %v: %d frames taken; the recovery is refused: %v (the rule of slice 3b: %v)", both, taken, err, errors.Is(err, origintxn.ErrUnsupported) && strings.Contains(err.Error(), "behind the open transaction"))
	}
}
