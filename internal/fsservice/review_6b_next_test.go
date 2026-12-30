package fsservice

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// review6bNextFrom is the place p with each stream read from the cut of s on.
func review6bNextFrom(p origintxn.Prefix, s *origintxn.Start) origintxn.Prefix {
	p.Sources = slices.Clone(p.Sources)
	for i := range p.Sources {
		for _, x := range s.Checkpoint.Manifest.Sources {
			if x.Stream == p.Sources[i].Stream {
				p.Sources[i].Anchor = max(x.Through, 1)
			}
		}
	}
	return p
}

// Random requests, floors in the middle of a life, and crashes within a request, over lives that
// each begin from a chain of starts. In each authority a chain goes on in random steps from the
// baseline or from a start of an earlier authority, with nothing left below, its images read back
// from bytes. Each link has the images, byte for byte, and the facts of the one that is made
// without the chain. The last link serves the recovery and then the service, and no answer changes.
func TestReview6bNextImagesOfAChain(t *testing.T) {
	tally := map[string]int{}
	seeds := uint64(4)
	if testing.Short() {
		seeds = 1
	}
	for seed := range seeds {
		rng := rand.New(rand.NewPCG(seed, 67)) //nolint:gosec // a seeded history
		f := openTx(t, nil, nil)
		answers, requests := map[uint64]fsapi.TransactionOutcome{}, map[uint64]fsapi.ExecuteRequest{}
		number, floor := uint64(0), uint64(0)
		learn := func(n uint64, out fsapi.TransactionOutcome) {
			t.Helper()
			if (out.State == fsapi.RetiredID) != (n <= floor) {
				t.Fatalf("seed %d: floor %d, request %d: %+v", seed, floor, n, out)
			}
			if out.State != fsapi.Committed && out.State != fsapi.Aborted && (out.State != fsapi.Rejected || !out.Claimed) {
				return
			}
			if old, ok := answers[n]; ok && !reflect.DeepEqual(old, out) {
				t.Fatalf("seed %d: the answer of %d changed: %+v, was %+v", seed, n, out, old)
			}
			answers[n] = out
		}
		begin := func(x TransactionRecovery) TransactionRecovery { return x } // of an earlier authority
		var sealed []origintxn.Witness
		for life := range 3 {
			for i := range 4 {
				number++
				requests[number] = f.script(rng, number)
				if i < 3 || rng.IntN(3) == 0 {
					learn(number, wait(t, f.Execute(requests[number])))
					if rng.IntN(2) == 0 && number > floor+1 {
						floor += 1 + rng.Uint64N(number-floor)
						f.wantSession("retired", wait(t, f.retire(floor, false)), fsapi.SessionReady, floor, 0)
						tally["floors"]++
					}
					continue
				}
				var left atomic.Int64 // the life ends within this request
				left.Store(rng.Int64N(60))
				f.mu.Lock()
				f.at = func(int) bool { return left.Add(-1) < 0 }
				f.mu.Unlock()
				c := f.Execute(requests[number])
				f.idle()
				f.down()
				learn(number, wait(t, c))
				tally["crashed"]++
			}
			f.idle()
			f.down()
			next, in := f.recovery(uid(6), uid(8))
			copy(in.Evidence.Witnesses, sealed)
			v := checkpointEvidence(t, f, &in)
			sealed = slices.Clone(in.Evidence.Witnesses)
			want, err := RecoverTransactions(t.Context(), in)
			if err != nil {
				t.Fatalf("seed %d, life %d: %v", seed, life, err)
			}
			goesOn, ran, last := want, whileItRan(t, in, v), begin
			for range 2 {
				var link *origintxn.Start
				var images []storage.Snapshot
				for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
					p, ok := placeOf(t, v, k)
					if !ok {
						t.Fatalf("no slot %d", k)
					}
					if rng.IntN(3) == 0 {
						continue
					}
					name := fmt.Sprintf("seed %d, life %d, slot %d", seed, life, k)
					whole, bytes, errW := startInside(t, begin(ran), v, p)
					if link == nil {
						if errW == nil {
							link, images = whole, review6bStored(t, in, bytes)
						}
						continue
					}
					old := link.Checkpoint.Mixed.Place.Slot.Serial
					s, got, err := startInside(t, behindStart(t, ran, len(ran.Evidence.Predecessors), link, images), v, review6bNextFrom(p, link))
					if (err == nil) != (errW == nil) {
						t.Fatalf("%s behind %d: %v, without the chain %v", name, old, err, errW)
					}
					if err != nil {
						if !errors.Is(err, fsapi.Unsupported) && !errors.Is(err, fsapi.Unavailable) {
							t.Fatalf("%s: %v", name, err)
						}
						tally["refused"]++
						continue
					}
					if !reflect.DeepEqual(got, bytes) || !reflect.DeepEqual(s.Checkpoint.Mixed, whole.Checkpoint.Mixed) {
						t.Fatalf("%s behind %d: other images or facts than without the chain", name, old)
					}
					link, images = s, review6bStored(t, in, got)
					tally["links"]++
				}
				if link == nil {
					continue
				}
				at := life
				last = func(x TransactionRecovery) TransactionRecovery { return behindStart(t, x, at, link, images) }
				if goesOn, err = RecoverTransactions(t.Context(), last(in)); err != nil {
					t.Fatalf("seed %d, life %d, from the end of a chain: %v", seed, life, err)
				}
				if diff := review6bSame(goesOn, want, floor); diff != "" {
					t.Fatalf("seed %d, life %d, from the end of a chain: %s", seed, life, diff)
				}
				tally["chains"]++
			}
			begin = last
			if err := f.start(next, goesOn); err != nil {
				t.Fatal(err)
			}
			f.resumed()
			for n := uint64(1); n <= number; n++ {
				learn(n, wait(t, f.Execute(requests[n])))
			}
		}
		f.down()
	}
	for _, name := range slices.Sorted(maps.Keys(tally)) {
		t.Logf("%s: %d", name, tally[name])
	}
	if tally["links"] < 5 || tally["chains"] < 4 || tally["floors"] == 0 {
		t.Fatal("too little was compared")
	}
}
