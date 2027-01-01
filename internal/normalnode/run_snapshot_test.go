package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// gatedStarts is a startsWorld with the snapshot barrier's gate at each node. None opens before admit.
func gatedStarts(t *testing.T, seed uint64, edit func(role int, c *startsConfig)) *startsWorld {
	t.Helper()
	var w *startsWorld
	w = newStartsWorld(t, seed, func(role int, c *startsConfig) {
		w.nodes[role].r.attachSnapshotGate(nil, nil)
		edit(role, c)
	})
	return w
}

// admit opens the gate of this install, as the barrier service does, and gives its gate and A's node.
func (w *startsWorld) admit() (*Node, SnapshotInstall, SnapshotGate) {
	w.t.Helper()
	r := w.nodes[roleA].r
	in, ok := r.SnapshotInstalled()
	if !ok {
		w.t.Fatal("nothing is installed")
	}
	r.AdmitSnapshots(in.Generation)
	return &Node{repl: r}, in, r.SnapshotGate(in.Generation)
}

// captures is one try of the barrier to cut, while the nodes go on with their catch-up.
func (w *startsWorld) captures(n *Node, in SnapshotInstall) (barrier.Capture, error) {
	w.t.Helper()
	type cut struct {
		barrier.Capture
		error
	}
	got := make(chan cut, 1)
	go func() {
		c, err := n.CheckpointCapturer(in.Generation).Capture(w.t.Context(), in.Authority.Closure)
		got <- cut{c, err}
	}()
	var out *cut
	w.until("cut of a set", func() bool {
		select {
		case c := <-got:
			out = &c
		default:
		}
		return out != nil
	})
	return out.Capture, out.error
}

// A set of a volume with transactions is cut at a start that every node has: the last slot, of a write or of a transaction. Until the gate
// opens again no transaction and no write gets a slot, and both are told to come again.
func TestASnapshotSetIsCutAtAStartOfAllNodes(t *testing.T) {
	w := gatedStarts(t, 690, func(_ int, c *startsConfig) { c.frames, c.pause = 1000, time.Hour }) // none is due but for the set
	w.serve()
	service := func() fsapi.TransactionService { return w.closure().runs.service }
	refused := func(when string) {
		t.Helper()
		out, ok := ask(w.powerWorld, w.rename(9, script[1][0], script[1][1]))
		if !ok || out.Claimed || out.Code != fsapi.AuthorityUnavailable {
			t.Fatalf("%s: a transaction at a closed gate: %+v %v", when, out, ok)
		}
		if w.toldBusy("late") {
			return
		}
		t.Fatalf("%s: a write at a closed gate was not told to come again", when)
	}
	n, in, gate := w.admit()
	if err := n.SnapshotConflict(); !errors.Is(err, errNothingPublished) {
		t.Fatalf("a set of nothing: %v", err)
	}
	w.write("five", "own")
	if !w.work(1) {
		t.Fatal("dark")
	}
	if err := n.SnapshotConflict(); err != nil {
		t.Fatal(err)
	}
	if _, err := n.CheckpointCapturer(in.Generation).Capture(t.Context(), in.Authority.Closure); err == nil {
		t.Fatal("a cut with the gate open")
	}
	var last uint64
	for set := range 2 {
		if err := gate.Close(t.Context(), in.Authority.Closure); err != nil {
			t.Fatal(err)
		}
		refused("before the cut")
		c, err := w.captures(n, in)
		if err != nil {
			t.Fatal(err)
		}
		head := w.closure().machine.Head()
		if head == nil || len(c.Cuts) != 1 || c.Cuts[0].Selected != *head || head.Slot.Serial <= last || c.Authority != review6bHash(t, w.authority) {
			t.Fatalf("set %d is cut at %+v, and the last slot is %+v", set, c.Cuts, head)
		}
		last = head.Slot.Serial
		for i, s := range w.stores {
			if d, ok := s.Digest(c.Authority, last); !ok || d != c.Checkpoint {
				t.Fatalf("node %d keeps %x at slot %d, and the set names %x", i, d[:4], last, c.Checkpoint[:4])
			}
		}
		start, _, _, err := w.stores[roleC].LoadDigest(t.Context(), c.Checkpoint)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range c.Floors {
			if at := start.At(f.Stream); at == nil && f.Floor != 1 || at != nil && f.Floor != at.Sequence {
				t.Fatalf("the floor of %s is %d, and the start covers %+v", f.Stream.Origin, f.Floor, at)
			}
		}
		refused("behind the cut")
		if now := w.closure().machine.Head(); *now != *head {
			t.Fatalf("the last slot went on to %+v under the set", now)
		}
		if err := gate.Open(t.Context(), in.Authority.Closure); err != nil {
			t.Fatal(err)
		}
		if !w.work(2 + set) {
			t.Fatal("dark")
		}
	}
	if service().Err() != nil {
		t.Fatal(service().Err())
	}
	w.after(3)
}

// A node that does not make the start holds the cut up, and the cut then ends with the time that it has. The gate can be opened, and nothing was lost.
func TestACutWaitsForEachNodesStart(t *testing.T) {
	w := gatedStarts(t, 691, func(_ int, c *startsConfig) { c.frames, c.pause = 1000, time.Hour })
	w.serve()
	n, in, gate := w.admit()
	w.write("five", "own")
	w.rounds()
	w.awake = []int{roleA, roleB}
	if err := gate.Close(t.Context(), in.Authority.Closure); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	got := make(chan error, 1)
	go func() {
		_, err := n.CheckpointCapturer(in.Generation).Capture(ctx, in.Authority.Closure)
		got <- err
	}()
	var err error
	w.until("end of the cut", func() bool {
		select {
		case err = <-got:
		default:
		}
		return err != nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	w.awake = nil
	if _, err := w.captures(n, in); err != nil { // the barrier asks again
		t.Fatal(err)
	}
	if err := gate.Open(t.Context(), in.Authority.Closure); err != nil {
		t.Fatal(err)
	}
	if !w.work(1) {
		t.Fatal("dark")
	}
}

// toldBusy: C's request for name got BUSY and no effect.
func (w *startsWorld) toldBusy(name string) bool {
	w.t.Helper()
	s, effect := w.toldC(w.asksOfC(name))
	return !effect && s.Denied != nil && s.Denied.State == replyBusy
}

// A barrier that outlived an install cuts nothing of the next one.
func TestACutIsOfOneInstall(t *testing.T) {
	w := gatedStarts(t, 692, func(int, *startsConfig) {})
	w.serve()
	n, in, _ := w.admit()
	c := runCapturer{n, in.Generation + 1}
	if _, err := c.Capture(t.Context(), in.Authority.Closure); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatal(err)
	}
	if _, err := n.CheckpointCapturer(in.Generation).Capture(t.Context(), record.UUID{9}); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatal(err)
	}
}
