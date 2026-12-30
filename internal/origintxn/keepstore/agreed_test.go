package keepstore

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func agree(t *testing.T, s *Starts, p *proven) {
	t.Helper()
	if err := s.Agree(t.Context(), p.Digest); err != nil {
		t.Fatal(err)
	}
}

func wantNames(t *testing.T, s *Starts, last, agreed *proven) {
	t.Helper()
	for what, x := range map[string]struct {
		want *proven
		get  func() (KeptStart, bool)
	}{"last": {last, s.Last}, "agreed": {agreed, s.Agreed}} {
		got, ok := x.get()
		if ok != (x.want != nil) {
			t.Fatalf("%s: %v %+v", what, ok, got)
		}
		if !ok {
			continue
		}
		m, before := x.want.Checkpoint.Manifest, record.Hash{}
		if m.Predecessor != nil {
			before = *m.Predecessor
		}
		if got.Digest != x.want.Digest || got.Authority != m.Authority || got.Serial != m.Cut.Slot.Serial || got.Predecessor != before {
			t.Fatalf("%s: %+v, want %x", what, got, x.want.Digest[:4])
		}
		for _, c := range m.Sources {
			if at := got.At(c.Stream); at == nil || *at != *c.Last {
				t.Fatalf("%s: at %v, want %v", what, at, c.Last)
			}
		}
		if at := got.At(record.OriginStream{Epoch: 99}); at != nil {
			t.Fatalf("%s: at %v of an unknown stream", what, at)
		}
	}
}

// Only a start that is kept can be agreed on. An older one changes nothing, and each opening finds the last.
func TestTheLastAgreedStartIsKept(t *testing.T) {
	all := chainOf(t)
	d := disk(t, 1, vfs.Lose)
	s := openStarts(t, d, StartLimits{})
	wantNames(t, s, nil, nil)
	if err := s.Agree(t.Context(), all[0].Digest); !errors.Is(err, ErrNotKept) {
		t.Fatal(err)
	}
	keepAll(t, s, all[0], all[1])
	wantNames(t, s, all[1], nil)
	agree(t, s, all[1])
	for _, p := range []*proven{all[0], all[1]} {
		agree(t, s, p)
		if n := len(filesOf(t, d, startDir+"/agreed")); n != 1 {
			t.Fatalf("%d files of notes", n)
		}
	}
	d.Crash()
	s = openStarts(t, d, StartLimits{})
	wantNames(t, s, all[1], all[1])
	keepAll(t, s, all[2])
	wantNames(t, s, all[2], all[1])
	agree(t, s, all[2])
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Agree(t.Context(), all[2].Digest); err == nil {
		t.Fatal("a closed store notes")
	}
	wantNames(t, openStarts(t, d, StartLimits{}), all[2], all[2])
}

// The power goes at each step of a note. Behind it the note of before or the new one is there, the new one if
// Agree had said so, and all starts are.
func TestAPowerCutLeavesTheNoteOfBeforeOrTheNewOne(t *testing.T) {
	all := chainOf(t)
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		t.Run(fmt.Sprint(loss), func(t *testing.T) {
			t.Parallel()
			seen := map[bool]int{}
			for at := 1; ; at++ {
				d := disk(t, uint64(at), loss) //nolint:gosec // small
				f := &failing{Simulator: d}
				s := openStarts(t, f, StartLimits{})
				keepAll(t, s, all...)
				agree(t, s, all[0])
				f.at, f.ops = at, 0
				err := s.Agree(t.Context(), all[1].Digest)
				if err != nil && s.Agree(t.Context(), all[2].Digest) == nil {
					t.Fatal("a note behind one that failed")
				}
				d.Crash()
				s = openStarts(t, d, StartLimits{})
				got, _ := s.Agreed()
				isNew := got.Digest == all[1].Digest
				if !isNew && got.Digest != all[0].Digest || err == nil && !isNew {
					t.Fatalf("cut %d: %v, and agreed on %+v", at, err, got)
				}
				seen[isNew]++
				agree(t, s, all[2])
				wantNames(t, s, all[2], all[2])
				if err == nil {
					break
				}
				if at > 100 {
					t.Fatal("the cuts do not end")
				}
			}
			if seen[false] == 0 {
				t.Error(seen)
			}
		})
	}
}

// A start that all nodes agreed on and that is gone is a loss. Nothing is read then, also not an earlier start.
func TestADamagedNoteOrALostAgreedStartIsRefused(t *testing.T) {
	all := chainOf(t)
	for name, c := range map[string]struct {
		damage func(t *testing.T, d *vfs.Simulator, notes, digests []string) error
		says   string
	}{
		"no last digest": {func(t *testing.T, d *vfs.Simulator, _, digests []string) error {
			return d.Unlink(t.Context(), path.Join(startDir, "digests", digests[len(digests)-1]))
		}, "every node agreed on start"},
		"another digest": {func(t *testing.T, d *vfs.Simulator, notes, _ []string) error {
			return write(t.Context(), d, path.Join(startDir, "agreed", notes[0]), []byte{0xff}, 30)
		}, ""},
		"a longer note": {func(t *testing.T, d *vfs.Simulator, notes, _ []string) error {
			return write(t.Context(), d, path.Join(startDir, "agreed", notes[0]), []byte{0}, 1<<10)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := disk(t, 1, vfs.Lose)
			s := openStarts(t, d, StartLimits{})
			keepAll(t, s, all...)
			agree(t, s, all[2])
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			records := func(dir string) []string {
				files := filesOf(t, d, path.Join(startDir, dir))
				slices.Sort(files)
				return files
			}
			if err := c.damage(t, d, records("agreed"), records("digests")); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenStarts(t.Context(), d, startDir, StartLimits{}); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), c.says) {
				t.Fatal(err)
			}
		})
	}
}
