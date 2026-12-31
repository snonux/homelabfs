package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// M1: the other nodes learn of an agreed start one start later than A. If one of them is the next A, it goes on from the start
// before (item 15). The takeover began at the later one, of A's store, and A's node had trimmed below it. The new A
// then never makes a start again: what lies between the two starts is on no disk and in no record. So
// nothing is trimmed under the new authority, and the journals grow for good. Red before the cure.
func TestReview6e2ANewAThatKnowsOneAgreedStartLess(t *testing.T) {
	w := newCutWorld(t, 6201, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	one := w.known(3)
	was := w.startsOf(roleA)
	w.known(4)
	w.trimmedAll(nil)
	w.passes(6)
	ofA := w.svc[roleA].current().own.Stream()
	if gone := w.gone(roleA)[roleA]; gone <= one.At(ofA).Sequence {
		t.Fatalf("A trimmed %d frames, and the start cuts at %d", gone, one.At(ofA).Sequence)
	}
	w.stop2()
	w.cut(true)
	got, whole := w.recovered()
	sameHistory(t, "the takeover", got, whole)
	if _, err := w.find(func(e *runEvidence) { e.Takeovers = w.takeovers }); err != nil { // it is kept, from the last start
		t.Fatal(err)
	}
	w.stop()
	w.knowsNoLater(roleA, one.Digest, was) // the world's A stays the same node, so it is given what another one can know
	w.serve()
	w.more()
	hash := review6bHash(t, w.authority)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		for _, svc := range w.svc {
			svc.step(t.Context())
		}
		w.carry()
		if at, _ := w.stores[roleA].Agreed(); at.Authority == hash {
			return
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	t.Fatalf("no start under the new authority: %s", w.reports[roleA][len(w.reports[roleA])-1])
}

// M2: A's disk comes back in an older state, without its last write, which was answered. C's copy of A's journal ends
// in the half of a frame of that write. That file shows that A's journal went further, and before 6e2 the
// recovery waited for it. Now the frame counts as one that never came, though A's journal does not have it, and the
// answered write is lost in silence. Red before the cure.
func TestReview6e2ACutCopyShowsAnOlderDiskOfItsOrigin(t *testing.T) {
	w := newCutWorld(t, 6202, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(3)
	w.passes(1)
	of := w.svc[roleA].current().own
	last := w.svc[roleC].current().receiver.Status(of.Stream()).Through
	if s := w.asks("answered").status(); s.State != origin.Replied || s.NoEffect || s.Denied != nil {
		t.Fatalf("the write: %+v", s)
	}
	var next []byte
	if err := eachFrame(t.Context(), CheckpointStream{Stream: of.Stream(), Source: of}, func(raw []byte, ref record.NormalRef) (bool, error) {
		if ref.Sequence == last+1 {
			next = append(next, raw...)
		}
		return true, nil
	}); err != nil || next == nil {
		t.Fatal(err)
	}
	w.stop2()
	w.cut(true)
	outage := func() outage {
		o := w.left("", 1, vfs.Keep)
		putFile(t, o.disks[roleC], copyFrame(of.Stream(), last+1), next[:len(next)/2])
		return o
	}
	got, err := w.recoveredFrom(outage())
	if err != nil || !slices.Contains(names6e2(got), "answered") {
		t.Fatalf("with A's whole disk: %v", err)
	}
	o := outage()
	w.older(o.disks[roleA], of.Stream(), last)
	if got, err := w.recoveredFrom(o); err == nil {
		t.Fatalf("the recovery goes on without the answered write: %v", names6e2(got))
	}
}

// Random writes, steps and trims of random nodes, B releasing what its disk has, B dead or alive after the cut, two authorities, and
// some of the stores of starts not handed in.
func TestReview6e2RandomTrims(t *testing.T) {
	first, worlds := uint64(0), uint64(3)
	_, _ = fmt.Sscanf(os.Getenv("HOMELABFS_REVIEW_6E2"), "%d+%d", &first, &worlds)
	for seed := first; seed < first+worlds; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 62)) //nolint:gosec // a test
			w := newCutWorld(t, 6300+seed, vfs.Lose)
			serve := func() { // a daemon refuses both beside each other yet; here B lets go what its disk has, and trims
				w.nodes[roleB].r.roles.cfg.holds = nil
				w.serve()
				w.nodes[roleB].r.roles.cfg.holds = func(ctx context.Context, f []record.NormalRef) error { return w.svc[roleB].holds(ctx, f) }
			}
			serve()
			waited, released, stuck := 0, 0, 0
			for life := range 2 {
				if !w.work(life + 1) {
					t.Fatal("dark")
				}
				w.known(2)
				for range 30 {
					switch rng.IntN(6) {
					case 0:
						if w.writes < 8+9*life {
							w.more()
						}
					case 1:
						if rng.IntN(3) == 0 && w.writes < 5+9*life {
							w.known(2)
						}
						for _, svc := range w.svc {
							svc.step(t.Context())
						}
						w.carry()
					case 2:
						b := w.nodes[roleB].r
						p := b.roles.partners.of(b.hash)
						p.releases(b.roles.cfg.holds)
						if _, err := b.releaseOwn(); err != nil { // its copy was trimmed first: the slot stays in RAM for good
							stuck++
						}
						p.lock.Lock()
						released = max(released, len(p.receipts.spans))
						p.lock.Unlock()
					default:
						if err := w.trim(rng.IntN(roles)); err != nil {
							t.Fatal(err)
						}
					}
				}
				t.Log("life", life, "gone", w.gone(0), w.gone(1), w.gone(2))
				w.stop2()
				w.cut(rng.IntN(2) == 0)
				got, whole := w.recovered()
				sameHistory(t, fmt.Sprintf("life %d", life), got, whole)
				for lacks := range 7 {
					got, err := w.find(func(e *runEvidence) {
						e.Starts = nil
						for i, s := range w.stores {
							if lacks>>i&1 == 1 {
								e.Starts = append(e.Starts, s)
							}
						}
					})
					if errors.Is(err, errNoStart) || lacks&3 == 0 && errors.Is(err, origintxn.ErrWaiting) { // B forgot what a start covers; C may not know that it is agreed
						waited++
						continue
					}
					if err != nil {
						t.Fatalf("life %d, with the stores %03b: %v", life, lacks, err)
					}
					sameHistory(t, fmt.Sprintf("life %d, with the stores %03b", life, lacks), got, whole)
				}
				w.stop()
				serve()
			}
			t.Log("waited for a store", waited, "B released", released, "and could not", stuck)
		})
	}
}
