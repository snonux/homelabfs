package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Two authorities with ordinary writes of every kind, and the first session late or never. A makes
// short starts in a row, the second authority's from one of the first. Another node that has
// nothing below each start's base proves it. From each start, with all below it gone or there, the
// recovery has the state of the full replay.
func TestReview6dStartsOfOrdinaryWritesInARow(t *testing.T) {
	tally := map[string]int{}
	seeds := uint64(6)
	if testing.Short() {
		seeds = 3
	}
	for seed := range seeds {
		rng := rand.New(rand.NewPCG(seed, 64)) //nolint:gosec // a seeded history
		w := newPowerWorld(t, 670+seed, vfs.Lose)
		look5cOn(w)
		if !w.begin() {
			t.Fatal("dark")
		}
		p := w.provers(newTakeoverDisks(w))
		full := p[1].frames
		p[1].frames = func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start, through uint64) (streamFrames, error) { // trimmed at its last start
			all, err := full(ctx, a, start, through)
			own := all.journals
			s, _, ok, errL := p[1].starts.Load(ctx)
			if ok && s.Checkpoint.Manifest.Authority == review6bHash(t, a) {
				for i := range own {
					own[i].Frames = slices.DeleteFunc(own[i].Frames, func(raw []byte) bool {
						ref := review6bRef(t, raw)
						return slices.ContainsFunc(s.Checkpoint.Manifest.Sources, func(c record.SourceCut) bool { return c.Stream == ref.Stream && ref.Sequence < c.Through })
					})
				}
			}
			return all, errors.Join(err, errL)
		}
		type made struct {
			madeStart
			at int
		}
		var starts []made
		files, n := map[string]fsapi.ObjectID{}, 0
		session := int(seed % 4) // the life and half in which the first session comes; the last is never
		for life := range 2 {
			for half := range 2 {
				for range 5 {
					n++
					tally[w.review6bWrite(rng, n, files)]++
				}
				if 2*life+half == session+1 && session < 3 {
					if !w.work(1) {
						t.Fatal("dark")
					}
					tally["session"]++
				}
				for {
					p[0].slots = uint64(1 + rng.IntN(4)) //nolint:gosec // small
					if session < 3 {
						p[0].slots += 10 // over a transaction
					}
					m, short, err := p[0].makeNext(t.Context(), w.authority)
					if errors.Is(err, startproof.ErrNoPlace) && short == nil {
						break
					}
					if err != nil || short != nil {
						t.Fatalf("seed %d: %v, %v", seed, short, err)
					}
					if got, err := p[1].prove(t.Context(), w.authority, m); err != nil || got != m.Digest {
						t.Fatalf("seed %d, authority %d, slot %d: %v", seed, life, m.Serial, err)
					}
					starts = append(starts, made{m, life})
				}
			}
			w.cut(true)
			look5cOn(w)
			if life == 0 && !w.begin() {
				t.Fatal("dark")
			}
			maps.DeleteFunc(files, func(name string, _ fsapi.ObjectID) bool { return life == 0 && !w.shows(name) })
		}
		in := p[0].first
		in.Evidence, in.Retain = w.mixedInput(), func(context.Context, []origintxn.Equivalent) error { return nil }
		want, err := fsservice.RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range starts {
			s, images, ok, err := p[1].starts.LoadDigest(t.Context(), m.Digest)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			c := s.Checkpoint.Mixed
			tally[fmt.Sprintf("authority %d, sessions %d, affinity %d", m.at, len(c.Sessions), len(c.Affinity))]++
			whole := in
			whole.Evidence.Start, whole.Images = s, images
			for what, from := range map[string]fsservice.TransactionRecovery{"all there": whole, "all gone": review6bBehind(t, in, m.at, s, images)} {
				got, err := fsservice.RecoverTransactions(t.Context(), from)
				if err != nil {
					t.Fatalf("seed %d, authority %d, slot %d, %s: %v", seed, m.at, m.Serial, what, err)
				}
				if diff := review6bOther(got, want); diff != "" {
					t.Fatalf("seed %d, authority %d, slot %d, %s: %s", seed, m.at, m.Serial, what, diff)
				}
				if a, b := len(got.OwnWrites())+len(got.OthersWrites()), len(want.OwnWrites())+len(want.OthersWrites()); a > b {
					t.Fatalf("seed %d: %d writes behind a start, %d in all", seed, a, b)
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(tally)) {
		t.Logf("%s: %d", name, tally[name])
	}
}
