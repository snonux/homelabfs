package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// spin lets the catch-ups run for a while, so that checkpoints of the copies come between the slots.
func (w *startsWorld) spin(n int) {
	w.t.Helper()
	for range n {
		for _, svc := range w.svc {
			svc.step(w.t.Context())
		}
		w.carry()
		time.Sleep(time.Millisecond)
	}
}

func review6d2Streams(j []origintxn.Journal) map[record.OriginStream]uint64 {
	out := map[record.OriginStream]uint64{}
	for _, j := range j {
		for _, raw := range j.Frames {
			ref, _ := record.NormalReference(raw)
			out[ref.Stream] = max(out[ref.Stream], ref.Sequence)
		}
	}
	return out
}

func review6d2Cut(all []origintxn.Journal, through map[record.OriginStream]uint64) []origintxn.Journal {
	out := slices.Clone(all)
	for i := range out {
		out[i].Frames = slices.DeleteFunc(slices.Clone(out[i].Frames), func(raw []byte) bool {
			ref, _ := record.NormalReference(raw)
			return ref.Sequence > through[ref.Stream]
		})
	}
	return out
}

// The frames of real catch-ups, with the checkpoints of the copies between the slots. However much of each stream a node
// has, at each slot it finds the start of the node that has everything, or waits.
func TestReview6d2FrontiersAndLag(t *testing.T) {
	w := newStartsWorld(t, 690, func(_ int, c *startsConfig) { c.frames = 1 << 40 })
	w.serve()
	w.rounds()
	for i := range 4 {
		w.write(fmt.Sprint("t", i), fmt.Sprint("o", i))
		w.spin(8)
		if i == 1 && !w.work(1) {
			t.Fatal("dark")
		}
	}
	w.spin(30)
	a, hash := w.authority, review6bHash(t, w.authority)
	full, err := w.svc[roleC].current().framesOf(t.Context(), a, hash, nil, 32<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := w.svc[roleC].startProver(t.Context(), w.svc[roleC].current(), a)
	if err != nil {
		t.Fatal(err)
	}
	frontiers := 0
	for _, j := range full.journals {
		for _, raw := range j.Frames {
			if ref, _ := record.NormalReference(raw); ref.Kind == record.NormalFrontierKind {
				frontiers++
			}
		}
	}
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // seeded
	tally := map[string]int{}
	base := record.Hash{}
	for range 2 { // from the first baseline, and then from a start in the middle
		in, _, err := p.evidence(t.Context(), a, hash, base, 0)
		if err != nil {
			t.Fatal(err)
		}
		below := uint64(0)
		if s := in.Evidence.Start; s != nil {
			below = s.Checkpoint.Manifest.Cut.Slot.Serial
		}
		base = record.Hash{}
		ends := review6d2Streams(in.Evidence.Journals)
		for k := below + 1; k <= newestSlot(in.Evidence.Journals, hash); k++ {
			want, images, errW := startproof.Make(t.Context(), in, k)
			if errW == nil && below == 0 && k > 3 && base == (record.Hash{}) {
				if err := p.starts.Keep(t.Context(), *want, images); err != nil {
					t.Fatal(err)
				}
				base = want.Digest
			}
			try := func(through map[record.OriginStream]uint64) {
				less := in
				less.Evidence.Journals = review6d2Cut(in.Evidence.Journals, through)
				got, _, err := startproof.Make(t.Context(), less, k)
				switch {
				case err == nil && errW == nil && got.Digest == want.Digest:
					tally["same"]++
				case err == nil:
					t.Errorf("slot %d: another start (%v)", k, errW)
				case errors.Is(err, startproof.ErrNoPlace) && errW != nil:
					tally["no place"]++
				case errors.Is(err, fsapi.Unavailable):
					tally["waits"]++
				default:
					t.Errorf("slot %d, %v: %v", k, errW, err)
				}
			}
			for s, n := range ends {
				for range 3 {
					through := maps.Clone(ends)
					through[s] = uint64(rng.IntN(int(n) + 1)) //nolint:gosec // small
					try(through)
				}
			}
			for range 3 {
				through := map[record.OriginStream]uint64{}
				for x, m := range ends {
					through[x] = uint64(rng.IntN(int(m) + 1)) //nolint:gosec // small
				}
				try(through)
			}
		}
		if below == 0 && base == (record.Hash{}) {
			t.Fatal("no start in the middle")
		}
	}
	t.Logf("%d frontiers, %v", frontiers, tally)
}

// A node that writes nothing itself has only checkpoints of its copies in its journal, and those name no slot. A start is
// made all the same once more of them than the byte bound lie behind the last one, and it takes some of them along.
func TestReview6d2AStreamWithoutSlotsDoesNotStopTheStarts(t *testing.T) {
	const bound = 12 << 10
	w := newStartsWorld(t, 691, func(_ int, c *startsConfig) { c.bytes, c.frames = bound, 1<<40 })
	w.serve()
	w.rounds()
	c := w.svc[roleC].current()
	size, frames, n := 0, 0, 0
	for size <= bound {
		n++
		if s := w.asks(fmt.Sprint("own", n)).status(); s.State != origin.Replied || s.NoEffect || s.Denied != nil {
			t.Fatalf("A's write %d, C's stream has %d frames, %d bytes: %+v", n, frames, size, s)
		}
		w.spin(25)
		size, frames = 0, 0
		if err := eachFrame(t.Context(), CheckpointStream{Stream: c.own.Stream(), Source: c.own}, func(raw []byte, _ record.NormalRef) (bool, error) {
			size, frames = size+len(raw), frames+1
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
		if n > 200 {
			t.Fatalf("C's stream has %d bytes", size)
		}
	}
	t.Logf("C's stream: %d frames, %d bytes, after %d writes of A", frames, size, n)
	own, err := c.framesOf(t.Context(), w.authority, review6bHash(t, w.authority), nil, bound, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(own.ends) == 0 || own.upTo == 0 {
		t.Fatalf("cut at %v, whole up to slot %d", own.ends, own.upTo)
	}
	for _, svc := range w.svc {
		svc.roles.runs.starts.frames = 1
	}
	one := w.agreed(0)
	if two := w.agreed(one.Serial); two.At(c.own.Stream()) == nil {
		t.Fatal("no start has a checkpoint of C's copies")
	}
}

// A start spans at most 400 slots, so an A that is behind has to make the next one at once. It pauses only after a try
// that gave none.
func TestReview6d2NoPauseAfterAStart(t *testing.T) {
	w := newStartsWorld(t, 692, func(_ int, c *startsConfig) { c.frames, c.pause = 8, 20*time.Second }) // no try before the writes
	w.serve()
	w.rounds()
	w.write("a", "b")
	w.carry()
	one := w.agreed(0)
	since := time.Now()
	w.write("c", "d")
	w.carry()
	w.agreed(one.Serial)
	if d := time.Since(since); d > 10*time.Second {
		t.Errorf("the next start came after %v, although A's last try gave one and the next was due at once", d)
	}
}

type slowTakeovers struct{ n *int }

func (s slowTakeovers) Load(ctx context.Context, h record.Hash) (origintxn.Takeover, bool, error) {
	*s.n++
	return origintxn.Takeover{}, false, fmt.Errorf("WAITING(test): %w", fsapi.Unavailable)
}

// A node that cannot make A's start is asked at each step. It reads all again only after a while.
func TestReview6d2HowOftenAWaitingNodeTries(t *testing.T) {
	tries := 0
	w := newStartsWorld(t, 693, func(role int, c *startsConfig) {
		if role == roleC {
			c.takeovers, c.pause = slowTakeovers{n: &tries}, time.Minute
		}
	})
	w.serve()
	w.write("a", "b")
	w.until("start of A", func() bool { _, ok := w.stores[roleA].Last(); return ok })
	tries = 0
	since := time.Now()
	w.spin(100)
	w.svc[roleC].current().stopRuns()
	// One try may be due at once, the next ones after a second, two and four more, and so on: a slow machine can be in
	// the 100 steps for longer than the 7 s of the first three pauses.
	most := 1
	for due, pause := startRetry, startRetry; due <= time.Since(since); due += pause {
		most, pause = most+1, 2*pause
	}
	if most = max(most, 3); tries > most {
		t.Errorf("%d tries in 100 steps and %v, each with all frames behind the last start; at most %d are due", tries, time.Since(since), most)
	}
}

// The answer of a node that was silent ends its fault.
func TestReview6d2TheFaultOfASilentNodeEnds(t *testing.T) {
	w := newStartsWorld(t, 694, func(int, *startsConfig) {})
	c := w.nodes[roleC].launch.Node
	var ended, failed atomic.Int64
	w.serve()
	report := w.svc[roleA].o.Report
	w.svc[roleA].o.Report = func(op string, peer record.UUID, err error) {
		if op == "start of a recovery" && peer == c {
			if err == nil {
				ended.Add(1)
			} else {
				failed.Add(1)
			}
		}
		report(op, peer, err)
	}
	w.write("a", "b")
	w.rounds()
	w.until("word of who is missing", func() bool { return failed.Load() > 0 }, roleA, roleB)
	w.agreed(0)
	if ended.Load() == 0 {
		t.Errorf("%d reports that C is behind, and none that this is over", failed.Load())
	}
}

// A node whose store of starts is new, as that of a replaced node is, comes in with the next authority. A goes on from
// a start that this node never had, so there is no start on which all agree, and both say so (part 12, item 15).
func TestReview6d2ANodeWithoutTheAgreedStart(t *testing.T) {
	w := newStartsWorld(t, 695, func(int, *startsConfig) {})
	w.serve()
	w.write("five", "own")
	w.agreed(0)
	w.stop()
	w.cut(true)
	disk, err := vfs.NewSimulator(vfs.Config{Seed: 99})
	if err != nil {
		t.Fatal(err)
	}
	w.disks[roleC] = disk
	w.serve()
	w.write("six", "more")
	hash := review6bHash(t, w.authority)
	w.until("word of both", func() bool {
		return w.reported(roleC, "WAITING(start)", "this one does not") && w.reported(roleA, "WAITING(start)")
	})
	if at, _ := w.stores[roleA].Agreed(); at.Authority == hash {
		t.Fatalf("agreed at slot %d", at.Serial)
	}
}

// A made one more start, which C never had, and then its authority ended. The next one goes on from the start before.
func TestReview6d2TheNextAuthorityLeavesAStartOfOneNodeAside(t *testing.T) {
	w := newStartsWorld(t, 697, func(int, *startsConfig) {})
	w.serve()
	w.write("five", "own")
	w.agreed(0)
	w.uncarried = func(_, to int) bool { return to == roleC }
	w.write("four", "last")
	var last, agreed keepstore.KeptStart
	w.until("start that C does not have", func() bool {
		last, _ = w.stores[roleA].Last()
		agreed, _ = w.stores[roleA].Agreed()
		_, b := w.stores[roleB].Digest(last.Authority, last.Serial)
		return b && last.Digest != agreed.Digest
	}, roleA, roleB)
	if _, ok := w.stores[roleC].Digest(last.Authority, last.Serial); ok {
		t.Fatal("C has it")
	}
	w.stop()
	w.cut(true)
	w.uncarried = nil
	w.serve()
	w.write("six", "more")
	next := w.agreed(0)
	if next.Predecessor == last.Digest || next.Predecessor == (record.Hash{}) {
		t.Fatalf("%+v goes on from the start of A alone, %x, and not from %x", next, last.Digest[:4], agreed.Digest[:4])
	}
}
