package sequencer_test

import (
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// insideRun is one seeded history of three authorities. It is the same history up to step stop,
// whatever comes behind: there A dies, its successor recovers, and end sees that recovery. With
// a stop that never comes the history goes on, and end sees the recovery behind each authority.
func insideRun(t *testing.T, seed uint64, stop int, end func(w *crashWorld, in origintxn.RecoverInput, r *origintxn.Recovered)) (steps int) {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, 23)) //nolint:gosec // a seeded history
	w := newCrashWorld(t, simulated(t, seed, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, now *origintxn.Recovered) error {
		if stop < 0 || steps == stop {
			end(w, in, now)
		}
		return nil
	}
	number := uint64(0)
	for link := range 3 {
		for range 12 + r.IntN(8) {
			if steps == stop {
				break
			}
			steps++
			switch r.IntN(4) {
			case 0:
				w.write(w.nodes[inO2])
			case 1:
				number++
				w.rename(w.nodes[inO1], number)
				if r.IntN(2) == 0 { // the transaction stays open here
					for range 10 + r.IntN(70) {
						w.move()
					}
					continue
				}
			case 2:
				for range r.IntN(40) {
					w.move()
				}
				continue // most often inside a slot
			}
			w.settle()
		}
		w.crash(w.node(w.authority.Sequencer))
		if err := w.takeover([]int{inC, inA}[link%2], inB); err != nil {
			t.Fatalf("seed %d, stop %d: %v", seed, stop, err)
		}
		if steps == stop {
			return steps
		}
		w.settle()
	}
	return steps
}

// A checkpoint of an A that died there is the one that A could have made there while it went on.
// So each such checkpoint must be proven inside the same authority of the same history that did go
// on, with that part of the effects before it, and the history read from it is the whole one. By
// default it is refused, as is one that says anything of what came later. One inside a run that A
// then finished is refused too.
func TestACheckpointInsideAnAuthorityIsProven(t *testing.T) {
	type made struct {
		linkEnd
		facts record.MixedChain
	}
	inside, runs, later, atEnd, crossed := 0, 0, 0, 0, 0
	for seed := range uint64(3) {
		steps := insideRun(t, seed, -1, func(*crashWorld, origintxn.RecoverInput, *origintxn.Recovered) {})
		var all []made
		for stop := 2; stop < steps; stop += 4 {
			insideRun(t, seed, stop, func(w *crashWorld, in origintxn.RecoverInput, r *origintxn.Recovered) {
				if e, ok := w.capturedEnd(in, r); ok {
					all = append(all, made{e, e.checkpoint.Mixed})
				}
			})
		}
		insideRun(t, seed, -1, func(_ *crashWorld, in origintxn.RecoverInput, whole *origintxn.Recovered) {
			for i, e := range all {
				if n := len(in.Predecessors); e.at >= n || n < 3 && e.at+1 < n {
					continue // right behind its authority, and at the end
				}
				hash, err := record.NormalAuthorityHash(in.Predecessors[e.at])
				if err != nil || hash != e.checkpoint.Manifest.Authority {
					t.Fatalf("seed %d: the histories differ before the stop (%v)", seed, err)
				}
				in.Checkpoint, in.CheckpointInside = &e.checkpoint, false
				_, plain := origintxn.Recover(in)
				in.CheckpointInside = true
				got, err := origintxn.Recover(in)
				if err != nil && len(e.facts.Open) > 0 && strings.Contains(err.Error(), "inside the run") {
					runs++ // A finished that transaction later
					continue
				}
				if err != nil {
					t.Fatalf("seed %d: slot %d of authority %d of %d: %v", seed, e.checkpoint.Manifest.Cut.Slot.Serial, e.at, len(in.Predecessors), err)
				}
				if got.CheckpointAuthority() != e.at || got.CheckpointEffects() != e.effects || got.Baseline() != whole.Baseline() || len(got.Effects()) != len(whole.Effects()) {
					t.Fatalf("seed %d: slot %d of authority %d has %d effects before it, want %d", seed, e.checkpoint.Manifest.Cut.Slot.Serial, e.at, got.CheckpointEffects(), e.effects)
				}
				if plain == nil {
					atEnd++
					continue
				}
				inside++
				if e.at > 0 {
					later++
				}
				if i+1 < len(all) && all[i+1].at == e.at && all[i+1].checkpoint.Manifest.Cut != e.checkpoint.Manifest.Cut {
					other := e.checkpoint
					other.Mixed = all[i+1].facts
					other.Mixed.Place = other.Manifest.Cut
					in.Checkpoint = &other
					if _, err := origintxn.Recover(in); err == nil || !strings.Contains(err.Error(), "facts differ") {
						t.Fatalf("seed %d: slot %d with the facts of a later one: %v", seed, e.checkpoint.Manifest.Cut.Slot.Serial, err)
					}
					crossed++
				}
			}
		})
	}
	t.Logf("%d inside an authority, %d of them under a later one, %d refused inside a run, %d at the end, %d with the facts of a later slot", inside, later, runs, atEnd, crossed)
	if inside == 0 || later == 0 || runs == 0 || atEnd == 0 || crossed == 0 {
		t.Fatal("the histories do not show what the test is for")
	}
}
