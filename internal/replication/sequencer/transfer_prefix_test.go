package sequencer_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// runningEvidence is in as authority at had it while it ran: nothing says that anything of it
// ended, no disk of it is sealed, and no later authority is known. Its frames are all there,
// also those behind any place.
func runningEvidence(t *testing.T, in origintxn.RecoverInput, at int) origintxn.RecoverInput {
	t.Helper()
	a := in.Predecessors[at]
	before := map[record.Hash]bool{}
	for _, x := range in.Predecessors[:at] {
		h, err := record.NormalAuthorityHash(x)
		if err != nil {
			t.Fatal(err)
		}
		before[h] = true
	}
	in.Predecessors, in.Successor = in.Predecessors[:at], a
	in.Gone = slices.DeleteFunc(slices.Clone(in.Gone), func(l record.Launch) bool { return l == a.Sequencer || l == a.OwnerPartner })
	for _, x := range in.Predecessors {
		in.Gone = append(in.Gone, x.Sequencer, x.OwnerPartner)
	}
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(w origintxn.Witness) bool { return !before[w.Authority] })
	in.Equivalents = slices.DeleteFunc(slices.Clone(in.Equivalents), func(e origintxn.Equivalent) bool { return !before[e.Authority] })
	journals := slices.Clone(in.Journals)
	for i, j := range journals {
		journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			return ref.Stream.Epoch > a.Volumes[0].Epoch
		})
	}
	in.Journals = journals
	return in
}

// The history that is read up to a slot while its authority goes on is the one that a recovery
// finds if A dies right there: the facts of a checkpoint, the effects, and what a start needs.
// With a source that ends one frame earlier or later it is refused, or it is still the same.
func TestThePrefixOfARunningAuthorityIsTheHistoryThere(t *testing.T) {
	type made struct {
		linkEnd
		facts, start record.MixedChain
		effects      []origintxn.Effect
	}
	images := []record.MixedImage{{Volume: volume, SHA256: record.Hash{1}}}
	same, later, open, refused, longer := 0, 0, 0, 0, 0
	for seed := range uint64(3) {
		steps := insideRun(t, seed, -1, func(*crashWorld, origintxn.RecoverInput, *origintxn.Recovered) {})
		var all []made
		for stop := 2; stop < steps; stop += 4 {
			insideRun(t, seed, stop, func(w *crashWorld, in origintxn.RecoverInput, r *origintxn.Recovered) {
				if e, ok := w.capturedEnd(in, r); ok {
					m := made{linkEnd: e, facts: r.CheckpointFacts(e.checkpoint.Manifest.Cut), effects: r.Effects()}
					if len(m.facts.Open) == 0 {
						var err error
						if m.start, err = r.StartFacts(m.facts.Place, images); err != nil {
							t.Fatal(err)
						}
					}
					all = append(all, m)
				}
			})
		}
		insideRun(t, seed, -1, func(_ *crashWorld, whole origintxn.RecoverInput, _ *origintxn.Recovered) {
			for _, e := range all {
				if e.at != len(whole.Predecessors)-1 {
					continue
				}
				in := runningEvidence(t, whole, e.at)
				m := e.checkpoint.Manifest
				p := origintxn.Prefix{Cut: m.Cut, Sources: m.Sources}
				got, err := origintxn.RecoverPrefix(in, p)
				if len(e.facts.Open) > 0 {
					if !errors.Is(err, origintxn.ErrUnsupported) {
						t.Fatalf("seed %d slot %d with an open transaction: %v", seed, m.Cut.Slot.Serial, err)
					}
					open++
					continue
				}
				check := func(got *origintxn.Recovered) {
					t.Helper()
					start, err := got.StartFacts(m.Cut, images)
					if err != nil || !reflect.DeepEqual(got.CheckpointFacts(m.Cut), e.facts) || !reflect.DeepEqual(start, e.start) || !reflect.DeepEqual(got.Effects(), e.effects) {
						t.Fatalf("seed %d slot %d of authority %d: another history than the one there (%v)", seed, m.Cut.Slot.Serial, e.at, err)
					}
				}
				if err != nil {
					t.Fatalf("seed %d slot %d of authority %d: %v", seed, m.Cut.Slot.Serial, e.at, err)
				}
				check(got)
				same++
				if e.at > 0 {
					later++
				}
				for i, s := range m.Sources {
					for _, through := range []uint64{s.Through - 1, s.Through + 1} {
						last := prefixFrame(t, in, s.Stream, through)
						if last == nil {
							continue
						}
						p.Sources = slices.Clone(m.Sources)
						p.Sources[i].Through, p.Sources[i].Last = through, last
						if got, err := origintxn.RecoverPrefix(in, p); err != nil {
							refused++
						} else {
							check(got)
							longer++
						}
					}
				}
			}
		})
	}
	t.Logf("%d places read, %d of them under a later authority, %d refused with an open transaction; %d other cuts refused, %d with the same history", same, later, open, refused, longer)
	if same == 0 || later == 0 || open == 0 || refused == 0 {
		t.Fatal("the histories do not show what the test is for")
	}
}

func prefixFrame(t *testing.T, in origintxn.RecoverInput, stream record.OriginStream, n uint64) *record.NormalRef {
	t.Helper()
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			if ref, err := record.NormalReference(raw); err != nil {
				t.Fatal(err)
			} else if ref.Stream == stream && ref.Sequence == n {
				return &ref
			}
		}
	}
	return nil
}
