package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A node that proves a start of A reads each stream only until a later slot begins. Every start is the same as from all frames, at each node,
// from the first baseline and from a start in the middle, and what the node takes from its disk does not grow with the writes that came since: else a
// node that was away reads all of it for each start on its way back. Only the stream of a node that writes nothing is read to its end
// (TestReviewB1AStreamWithoutLaterSlots).
func TestAStartIsProvenWithoutWhatCameSince(t *testing.T) {
	for name, silent := range map[string]bool{"all write": false, "C writes nothing": true} {
		t.Run(name, func(t *testing.T) {
			w := newStartsWorld(t, 701, func(_ int, c *startsConfig) { c.frames = 1 << 40 })
			w.serve()
			w.rounds()
			for i := range 8 {
				if silent {
					w.asks(fmt.Sprint("o", i))
				} else {
					w.write(fmt.Sprint("t", i), fmt.Sprint("o", i))
				}
				w.spin(8)
				if i == 3 && !w.work(1) {
					t.Fatal("dark")
				}
			}
			w.spin(30)
			for m := range w.svc {
				provesThrough(t, w, m)
			}
		})
	}
}

func provesThrough(t *testing.T, w *startsWorld, m int) {
	t.Helper()
	ctx, a, hash := t.Context(), w.authority, review6bHash(t, w.authority)
	p, err := w.svc[m].startProver(ctx, w.svc[m].current(), a)
	if err != nil {
		t.Fatal(err)
	}
	count := func(own streamFrames) (frames int) {
		for _, j := range own.journals {
			frames += len(j.Frames)
		}
		return frames
	}
	base, below, starts := record.Hash{}, uint64(0), 0
	for range 2 {
		full, whole, err := p.evidence(ctx, a, hash, base, 0)
		if err != nil {
			t.Fatal(err)
		}
		most := count(whole)
		newest, before, next := newestSlot(full.Evidence.Journals, hash), 0, record.Hash{}
		for k := below + 1; k <= newest; k++ {
			want, images, errAll := startproof.Make(ctx, full, k)
			less, own, err := p.evidence(ctx, a, hash, base, k)
			if err != nil {
				t.Fatal(err)
			}
			got, _, errLess := startproof.Make(ctx, less, k)
			if (errAll == nil) != (errLess == nil) || errAll == nil && got.Digest != want.Digest {
				t.Fatalf("node %d, slot %d of %d: %v without what came since, and %v with it", m, k, newest, errLess, errAll)
			}
			if own.tooFar(less.Evidence, k, 1<<40) {
				t.Errorf("node %d, slot %d: a frame of the start was not read", m, k)
			}
			now := count(own)
			if n := newestSlot(own.journals, hash); n > k || now < before || k+3 < newest && now >= most {
				t.Errorf("node %d, slot %d: %d frames up to slot %d, of %d; %d for the slot before", m, k, now, n, most, before)
			}
			before = now
			if errAll != nil {
				continue
			}
			starts++
			if next == (record.Hash{}) && k > 4 && base == (record.Hash{}) {
				if err := p.starts.Keep(ctx, *want, images); err != nil {
					t.Fatal(err)
				}
				next, below = want.Digest, k
			}
		}
		if next == (record.Hash{}) {
			break
		}
		base = next
	}
	if t.Logf("node %d: %d starts", m, starts); starts < 5 || base == (record.Hash{}) {
		t.Errorf("node %d: only %d starts", m, starts)
	}
}
