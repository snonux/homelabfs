package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Whatever the byte bound is, and wherever it falls in the streams: each slot that it leaves whole gives the start of a
// node that reads everything, and make makes no other. The bounds go from less than one frame to all, from the
// first baseline and from a start in the middle.
func TestReview6d3AnyBoundGivesTheSameStart(t *testing.T) {
	t.Run("all write", func(t *testing.T) {
		w := newStartsWorld(t, 698, func(_ int, c *startsConfig) { c.frames = 1 << 40 })
		w.serve()
		w.rounds()
		for i := range 5 {
			w.write(fmt.Sprint("t", i), fmt.Sprint("o", i))
			w.spin(8)
			if i == 2 && !w.work(1) {
				t.Fatal("dark")
			}
		}
		review6d3AnyBound(t, w)
	})
	t.Run("C writes nothing", func(t *testing.T) {
		w := newStartsWorld(t, 700, func(_ int, c *startsConfig) { c.frames = 1 << 40 })
		w.serve()
		w.rounds()
		for i := range 14 {
			w.asks(fmt.Sprint("o", i))
			w.spin(25)
		}
		review6d3AnyBound(t, w)
		review6d3OneStreamCut(t, w)
	})
}

// Only the stream of C is cut, which names no slot, so it bounds none. What the checkpoints of the slots name may lie
// behind its end, and then a lower slot has to do.
func review6d3OneStreamCut(t *testing.T, w *startsWorld) {
	t.Helper()
	a, hash, r := w.authority, review6bHash(t, w.authority), w.svc[roleC].current()
	p, err := w.svc[roleC].startProver(t.Context(), r, a)
	if err != nil {
		t.Fatal(err)
	}
	full, _, err := p.evidence(t.Context(), a, hash, record.Hash{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	newest, made := newestSlot(full.Evidence.Journals, hash), map[uint64]int{}
	for limit := 100; limit < 16<<10; limit += 900 {
		p.frames = func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start, _ uint64) (streamFrames, error) {
			all, err := r.framesOf(ctx, a, hash, start, 32<<20, 0)
			if err != nil {
				return all, err
			}
			frames, end, upTo, err := framesBehind(ctx, r.own.OriginSource, hash, start.At(r.own.Stream()), 0, limit, 0)
			if end > 0 {
				all.ends, all.upTo = map[record.OriginStream]uint64{r.own.Stream(): end}, upTo
			}
			for i, j := range all.journals {
				if j.Node == r.own.Stream().Origin {
					all.journals[i].Frames = frames
				}
			}
			return all, err
		}
		disk, err := vfs.NewSimulator(vfs.Config{Seed: 1})
		if err != nil {
			t.Fatal(err)
		}
		p.starts = review6d3Store(t, disk, full)
		m, short, err := p.make(t.Context(), a, record.Hash{})
		if err != nil {
			if !errors.Is(err, startproof.ErrNoPlace) || short == nil {
				t.Errorf("limit %d: %v, %v", limit, short, err)
			}
			made[0]++
			continue
		}
		made[m.Serial]++
		if s, _, err := startproof.Make(t.Context(), full, m.Serial); err != nil || s.Digest != m.Digest {
			t.Errorf("limit %d: another start at slot %d (%v)", limit, m.Serial, err)
		}
	}
	t.Logf("starts by slot, of %d: %v", newest, made)
	if len(made) < 2 {
		t.Error("the cut of C's stream never held a start back")
	}
}

func review6d3AnyBound(t *testing.T, w *startsWorld) {
	t.Helper()
	w.spin(30)
	a, hash, ctx := w.authority, review6bHash(t, w.authority), t.Context()
	base := record.Hash{}
	tally := map[string]int{}
	for pass := range 2 {
		p, err := w.svc[roleC].startProver(ctx, w.svc[roleC].current(), a)
		if err != nil {
			t.Fatal(err)
		}
		full, _, err := p.evidence(ctx, a, hash, base, 0)
		if err != nil {
			t.Fatal(err)
		}
		below := uint64(0)
		if s := full.Evidence.Start; s != nil {
			below = s.Checkpoint.Manifest.Cut.Slot.Serial
		}
		newest := newestSlot(full.Evidence.Journals, hash)
		want := map[uint64]record.Hash{}
		for k := below + 1; k <= newest; k++ {
			s, images, err := startproof.Make(ctx, full, k)
			if err != nil {
				if !errors.Is(err, startproof.ErrNoPlace) {
					t.Fatal(k, err)
				}
				continue
			}
			want[k] = s.Digest
			if pass == 0 && k > 3 && base == (record.Hash{}) {
				if err := w.stores[roleC].Keep(ctx, *s, images); err != nil {
					t.Fatal(err)
				}
				base = s.Digest
			}
		}
		for limit := 200; limit < 80<<10; limit += 3000 + limit/6 {
			cut, err := w.svc[roleC].current().framesOf(ctx, a, hash, full.Evidence.Start, limit, 0)
			if err != nil {
				t.Fatal(err)
			}
			less := full
			less.Evidence.Journals = cut.journals
			if len(cut.ends) == 0 {
				tally["whole"]++
				continue
			}
			for k := below + 1; k <= min(newest, cut.upTo); k++ {
				s, _, err := startproof.Make(ctx, less, k)
				far := cut.tooFar(less.Evidence, k, 1<<40)
				switch {
				case err == nil && s.Digest == want[k] && !far:
					tally["same"]++
				case err == nil:
					t.Errorf("limit %d, slot %d: %x instead of %x, too far %v", limit, k, s.Digest[:4], want[k], far)
				case errors.Is(err, startproof.ErrNoPlace) && want[k] == (record.Hash{}):
					tally["no place"]++
				case far && errors.Is(err, fsapi.Unavailable):
					tally["too far"]++
				default:
					t.Errorf("limit %d, slot %d of up to %d, too far %v: %v", limit, k, cut.upTo, far, err)
				}
			}
			for k := cut.upTo + 1; k <= newest && cut.upTo < newest; k++ { // a node must not find another one there either
				if s, _, err := startproof.Make(ctx, less, k); err == nil && s.Digest != want[k] {
					t.Errorf("limit %d, slot %d behind %d: another start", limit, k, cut.upTo)
				}
			}
			// make itself, over a store that has the base alone
			q := *p
			disk, err := vfs.NewSimulator(vfs.Config{Seed: 1})
			if err != nil {
				t.Fatal(err)
			}
			q.starts = review6d3Store(t, disk, full)
			q.frames = func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start, _ uint64) (streamFrames, error) {
				return w.svc[roleC].current().framesOf(ctx, a, hash, start, limit, 0)
			}
			from := record.Hash{}
			if s := full.Evidence.Start; s != nil {
				from = s.Digest
			}
			m, short, err := q.make(ctx, a, from)
			switch {
			case err == nil && m.Digest == want[m.Serial]:
				tally["made"]++
			case errors.Is(err, startproof.ErrNoPlace) && short != nil:
				tally["says why not"]++
			default:
				t.Errorf("limit %d: %+v, %v, %v", limit, m, short, err)
			}
			_ = q.starts.Close()
		}
	}
	t.Log(tally)
}

// Nothing within what one start spans has a place. That does not change by itself, so make says it, and as long as
// that window has not filled up it does not.
func TestReview6d3NoPlaceWithinAWindowIsSaid(t *testing.T) {
	w := newPowerWorld(t, 699, vfs.Lose)
	look5cOn(w)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	p := w.provers(newTakeoverDisks(w))[0]
	in, _, err := p.evidence(t.Context(), w.authority, review6bHash(t, w.authority), record.Hash{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	place := func(k uint64) (*origintxn.Start, []storage.Snapshot, bool) {
		s, images, err := startproof.Make(t.Context(), in, k)
		return s, images, err == nil
	}
	newest := newestSlot(in.Evidence.Journals, review6bHash(t, w.authority))
	at := uint64(1)
	for ; at < newest; at++ {
		if _, _, next := place(at + 1); !next {
			if _, _, here := place(at); here {
				break
			}
		}
	}
	s, images, ok := place(at)
	if !ok || at+1 >= newest {
		t.Fatalf("no gap up to slot %d", newest)
	}
	if err := p.starts.Keep(t.Context(), *s, images); err != nil {
		t.Fatal(err)
	}
	p.slots = 1
	_, short, err := p.make(t.Context(), w.authority, s.Digest)
	if !errors.Is(err, startproof.ErrNoPlace) || short == nil {
		t.Fatalf("slot %d is no place: %v, %v", at+1, short, err)
	}
	t.Log(short)
	p.slots = newest - at
	if m, short, err := p.make(t.Context(), w.authority, s.Digest); err != nil || m.Serial <= at+1 {
		t.Fatal(m, short, err)
	}
}

func review6d3Store(t *testing.T, disk *vfs.Simulator, in fsservice.TransactionRecovery) *keepstore.Starts {
	t.Helper()
	s, err := keepstore.OpenStarts(t.Context(), disk, "starts", keepstore.StartLimits{Images: in.Limits})
	if err != nil {
		t.Fatal(err)
	}
	if in.Evidence.Start != nil {
		if err := s.Keep(t.Context(), *in.Evidence.Start, in.Images); err != nil {
			t.Fatal(err)
		}
	}
	return s
}
