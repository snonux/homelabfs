package origintxn

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// insideCheckpoint is a checkpoint behind the first transaction of a chain, made by the A that
// died there, and the evidence of the same chain in which A went on with a second one.
func insideCheckpoint(t *testing.T) (record.MixedClosureCheckpoint, RecoverInput, *Recovered) {
	t.Helper()
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, _ := mixedRecover(t, w)
	c, err := closure.CaptureMixed(v, mixedMeta(), r.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	w = mixedWorld(t)
	w.submit(w.lw, 2)
	w.settle()
	whole, in := mixedRecover(t, w)
	in.Checkpoint, in.CheckpointInside = &c, true
	return c, in, whole
}

func TestTheProofOfACheckpointInsideAnAuthority(t *testing.T) {
	_, in, whole := insideCheckpoint(t)
	got, err := Recover(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Baseline() != whole.Baseline() || got.CheckpointEffects() != 1 || len(got.Effects()) != 2 || len(got.Transactions()) != 2 {
		t.Fatalf("%d of %d effects", got.CheckpointEffects(), len(got.Effects()))
	}
	in.CheckpointInside = false
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Fatalf("without the option: %v", err)
	}
}

func TestRefusedCheckpointsInsideAnAuthority(t *testing.T) {
	good, in, whole := insideCheckpoint(t)
	journal := func(s record.OriginStream) (frames []record.NormalRef) {
		for _, x := range in.Witnesses {
			for _, e := range x.Disk.Ends {
				for n := uint64(1); e.Stream == s && x.Disk.Node == s.Origin && n <= e.Through; n++ {
					frames = append(frames, e.Frames[n])
				}
			}
		}
		return frames
	}
	// longer lets the cut of each stream that goes on end by frames later.
	longer := func(c *record.MixedClosureCheckpoint, by uint64) (moved int) {
		c.Manifest.Sources = slices.Clone(c.Manifest.Sources)
		for i := range c.Manifest.Sources {
			s := &c.Manifest.Sources[i]
			if all := journal(s.Stream); uint64(len(all)) >= s.Through+by {
				last := all[s.Through+by-1]
				s.Through, s.Last = s.Through+by, &last
				moved++
			}
		}
		return moved
	}
	for name, x := range map[string]struct {
		want string
		is   error
		edit func(*record.MixedClosureCheckpoint)
	}{
		"a source cut that takes in the next slot": {"of a later slot", ErrContradiction, func(c *record.MixedClosureCheckpoint) {
			if longer(c, 1) == 0 {
				t.Fatal("no stream goes on")
			}
		}},
		"a source cut behind the journal": {"behind the sealed journal", ErrContradiction, func(c *record.MixedClosureCheckpoint) {
			c.Manifest.Sources = slices.Clone(c.Manifest.Sources)
			for i := range c.Manifest.Sources {
				if s := &c.Manifest.Sources[i]; s.Through > 0 {
					last := *s.Last
					last.Sequence += 1000
					s.Through, s.Last = last.Sequence, &last
					return
				}
			}
		}},
		"a source cut before a frame that it needs": {"checkpoint mapping", ErrContradiction, func(c *record.MixedClosureCheckpoint) {
			c.Manifest.Sources = slices.Clone(c.Manifest.Sources)
			for i := range c.Manifest.Sources {
				if s := &c.Manifest.Sources[i]; s.Through > 1 {
					last := journal(s.Stream)[0]
					s.Through, s.Last = 1, &last
				}
			}
		}},
		"what came later": {"facts differ", ErrContradiction, func(c *record.MixedClosureCheckpoint) {
			c.Mixed = whole.CheckpointFacts(c.Manifest.Cut)
		}},
		"a start": {"no start", ErrUnsupported, func(c *record.MixedClosureCheckpoint) {
			facts, err := whole.StartFacts(c.Manifest.Cut, []record.MixedImage{{Volume: c.Manifest.Volumes[0].Volume}})
			if err != nil {
				t.Fatal(err)
			}
			c.Mixed = facts
		}},
	} {
		c := good
		x.edit(&c)
		in.Checkpoint = &c
		_, err := Recover(in)
		if !errors.Is(err, x.is) || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
