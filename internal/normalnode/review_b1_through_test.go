package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 472644fb4. C writes nothing while A goes on: its stream has only the checkpoints of its copies, which name no slot, so the bound by
// slots never ends the read of it. What a node takes of that stream for a start then grows with what came since. The digest is the same.
// That is left so: the bound on bytes holds for it, and it has one small frame for many of the others.
func TestReviewB1AStreamWithoutLaterSlots(t *testing.T) {
	w := newStartsWorld(t, 77300, func(_ int, c *startsConfig) { c.frames = 1 << 40 })
	w.serve()
	w.rounds()
	w.write("c first", "a first")
	w.spin(10)
	ctx, a, hash := t.Context(), w.authority, review6bHash(t, w.authority)
	taken := func() (n int, digest record.Hash) {
		p, err := w.svc[roleC].startProver(ctx, w.svc[roleC].current(), a)
		if err != nil {
			t.Fatal(err)
		}
		in, own, err := p.evidence(ctx, a, hash, record.Hash{}, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range own.journals {
			if j.Node == w.nodes[roleC].launch.Node {
				n = len(j.Frames)
			}
		}
		s, _, err := startproof.Make(ctx, in, 2)
		if err != nil {
			t.Fatal(err)
		}
		return n, s.Digest
	}
	before, first := taken()
	for i := range 10 {
		w.asks(fmt.Sprint("o", i))
		w.spin(8)
	}
	after, last := taken()
	t.Logf("of C's own stream: %d frames for the start at slot 2, and %d after ten more changes", before, after)
	if first != last {
		t.Errorf("another digest: %x, then %x", first[:4], last[:4])
	}
}

// Two lives of A over a power cut, with transactions, writes of C and of A, and C behind for a while. At each node, for each slot of the authority
// that runs, a start from what the bounded reader gives is the one from all frames, or both say the same kind of nothing.
func TestReviewB1EverySlotOverTwoAuthorities(t *testing.T) {
	for seed := uint64(77310); seed < 77313; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w := newStartsWorldOver(newPowerWorld(t, seed, vfs.Lose), seed, func(_ int, c *startsConfig) { c.frames = 1 << 40 })
			w.serve()
			for life := range 2 {
				w.rounds()
				for i := range 7 {
					if n := (int(seed) + i) % 7; n == 3 { //nolint:gosec // small
						w.uncarried = func(_, to int) bool { return to == roleC }
					} else if n == 6 {
						w.uncarried = nil
					}
					w.write(fmt.Sprint("c", life, "-", i), fmt.Sprint("a", life, "-", i))
					if i == 2+int(seed)%3 && !w.work(life+1) { //nolint:gosec // small
						t.Fatal("dark")
					}
					w.spin(5)
				}
				w.uncarried = nil
				w.spin(30)
				starts, shorter := 0, 0
				for m := range w.svc {
					s, c := reviewB1Slots(t, w, m)
					starts, shorter = starts+s, shorter+c
				}
				t.Logf("life %d: %d starts, %d reads ended early", life, starts, shorter)
				if starts == 0 || shorter == 0 {
					t.Error("nothing was compared")
				}
				if life == 0 {
					w.stop()
					w.cut(true)
					w.serve()
				}
			}
		})
	}
}

func reviewB1Slots(t *testing.T, w *startsWorld, m int) (starts, shorter int) {
	t.Helper()
	ctx, a, hash := t.Context(), w.authority, review6bHash(t, w.authority)
	p, err := w.svc[m].startProver(ctx, w.svc[m].current(), a)
	if err != nil {
		t.Fatal(m, err)
	}
	full, whole, err := p.evidence(ctx, a, hash, record.Hash{}, 0)
	if err != nil {
		t.Fatal(m, err)
	}
	frames := func(f streamFrames) (n int) {
		for _, j := range f.journals {
			n += len(j.Frames)
		}
		return n
	}
	for k := uint64(1); k <= newestSlot(whole.journals, hash)+1; k++ {
		less, own, err := p.evidence(ctx, a, hash, record.Hash{}, k)
		if err != nil {
			t.Fatalf("node %d, slot %d: %v", m, k, err)
		}
		want, _, errAll := startproof.Make(ctx, full, k)
		got, _, errLess := startproof.Make(ctx, less, k)
		if (errAll == nil) != (errLess == nil) || errAll == nil && got.Digest != want.Digest {
			t.Errorf("node %d, slot %d: %v with the bound, %v without", m, k, errLess, errAll)
		}
		if errAll == nil {
			starts++
		}
		if frames(own) < frames(whole) {
			shorter++
		}
	}
	return starts, shorter
}
