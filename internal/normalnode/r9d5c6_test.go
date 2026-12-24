package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9d5-6c5b-6, condition 6: no order of events gives a number below what the closure
// checkpoint covers without a doubt.

// storeHook runs once when somebody opens the store's CURRENT.
type storeHook struct {
	*gcDisk
	do func()
}

func (h *storeHook) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if do := h.do; do != nil && strings.HasSuffix(name, "/CURRENT") {
		h.do = nil
		do()
	}
	return h.gcDisk.Open(ctx, name, flag, mode)
}

// The copy was made again within the lifetime and is one frame short of the covered one.
// That frame arrives while CopyExtent reads the store. The answer may be the covered frame or
// a doubt, but not the shorter number of before.
func TestR9d5C6FrameArrivesDuringTheQuestion(t *testing.T) {
	w := newCoveredWorld(t, 109900)
	w.copies.drops(1, w.covered.Sequence)
	dir := strings.TrimSuffix(w.copies.copyFile(1), "/s00000000000000000001.hfsn")
	if err := w.disk.Simulator.Rename(t.Context(), dir, dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	w.nodes[roleA].r.retired = retiredState{} // it is in RAM
	c := w.copies.lifetime(152)
	for _, frame := range w.copies.journal(roleC)[:w.covered.Sequence-1] {
		if _, err := w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, frame); err != nil {
			t.Fatal(err)
		}
	}
	w.copies.unknown("one frame short", c, "a closure checkpoint covers it up to frame")
	c.journals.backend = &storeHook{gcDisk: w.disk, do: w.copies.feedAll}
	n, err := c.CopyExtent(t.Context(), w.copies.streamOfC())
	if err == nil && n < w.covered.Sequence || err != nil && !errors.Is(err, ErrCopyUnknown) {
		t.Errorf("the copy goes to %d, %v, but the closure checkpoint covers %d", n, err, w.covered.Sequence)
	}
	w.copies.knows("the next question", c, w.covered.Sequence)
}

// Random orders of a store that cannot be read for a while, lost frames, new rounds, new
// lifetimes, receiver checkpoints and frames that come again. A number is never below the
// covered frame, whatever the rounds could see.
func TestR9d5C6RandomOrders(t *testing.T) {
	numbers, doubts, short := 0, 0, 0
	for seed := range uint64(12) {
		rnd := rand.New(rand.NewPCG(seed, 6))
		w := newCoveredWorld(t, 109910+seed)
		stream, away := w.copies.streamOfC(), false
		c, journal := w.c, byte(152)
		pointer := w.root + "CURRENT"
		var trace []string
		for range 30 {
			op := rnd.IntN(6)
			trace = append(trace, fmt.Sprint(op))
			switch op {
			case 0: // the store is unreadable, or whole again
				from, to := pointer, w.root+"tmp-away"
				if away {
					from, to = to, from
				}
				if err := w.disk.Simulator.Rename(t.Context(), from, to); err != nil {
					t.Fatal(err)
				}
				away = !away
			case 1: // the disk loses the last frame, and A starts again
				if last := w.copies.rcv.Status(stream).Through; last > 1 {
					w.copies.drops(last, last)
				}
				w.nodes[roleA].r.retired = retiredState{}
				c = w.copies.lifetime(journal)
				journal++
			case 2: // another install
				w.copies.opens(c)
			case 3:
				w.copies.confirms(c)
			case 4: // C sends one frame more
				st := w.copies.rcv.Status(stream)
				if frames := w.copies.journal(roleC); st.State != receiver.StateFailed && st.Through < uint64(len(frames)) {
					if _, err := w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, frames[st.Through]); err != nil {
						t.Fatal(err)
					}
				}
			case 5:
				w.copies.feedAll()
			}
			if w.copies.rcv.Status(stream).Through < w.covered.Sequence {
				short++
			}
			n, err := c.CopyExtent(t.Context(), stream)
			switch {
			case err != nil && !errors.Is(err, ErrCopyUnknown):
				t.Fatal(err)
			case err != nil:
				doubts++
			case n < w.covered.Sequence || away:
				t.Fatalf("seed %d, %v: %d without a doubt, covered is %d, the store is away: %v", seed, trace, n, w.covered.Sequence, away)
			default:
				numbers++
			}
		}
	}
	t.Logf("%d numbers, %d doubts, %d times the copy was short", numbers, doubts, short)
	if numbers < 10 || doubts < 10 || short < 10 {
		t.Fatal("too little")
	}
}
