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

// longChain has four starts of the first authority, and two of the second, whose first goes on from the third.
func longChain(t *testing.T) []*proven {
	t.Helper()
	var all []*proven
	for i := range uint64(4) {
		var before *proven
		if i > 0 {
			before = all[i-1]
		}
		all = append(all, provenAt(t, 1, 4+i, before))
	}
	all = append(all, provenAt(t, 2, 3, all[2]))
	return append(all, provenAt(t, 2, 5, all[4]))
}

// has are the starts of all that s can load, whole. Each other one has to be gone for good.
func has(t *testing.T, s *Starts, all []*proven) (out []int) {
	t.Helper()
	for i, p := range all {
		got, images, ok, err := s.LoadDigest(t.Context(), p.Digest)
		if err != nil {
			t.Fatal(i, err)
		}
		if ok {
			if err := p.loaded(got, images, ok, err); err != nil {
				t.Fatal(i, err)
			}
			out = append(out, i)
		}
	}
	return out
}

func dropOld(t *testing.T, s *Starts) {
	t.Helper()
	if err := s.DropOld(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// The last agreed start stays, and the one that it was proven from, and all behind that. The store goes on, also when
// it is opened again, and its size is that of what it has.
func TestOldStartsAreRemoved(t *testing.T) {
	all := longChain(t)
	d := disk(t, 1, vfs.Lose)
	s := openStarts(t, d, StartLimits{})
	keepAll(t, s, all[:3]...)
	dropOld(t, s)
	if got := has(t, s, all); len(got) != 3 {
		t.Fatalf("without a word that all agree: %v", got)
	}
	agree(t, s, all[1])
	dropOld(t, s)
	if got := has(t, s, all); len(got) != 3 {
		t.Fatalf("the one before the agreed one: %v", got)
	}
	agree(t, s, all[2])
	keepAll(t, s, all[3])
	for i, x := range []struct {
		keep, agree int // indices of all, 0 for none
		want        []int
	}{
		{0, 0, []int{1, 2, 3}},
		{4, 0, []int{1, 2, 3, 4}},
		{0, 4, []int{2, 3, 4}}, // 3 was one that only this node had
		{5, 5, []int{4, 5}},
	} {
		if x.keep > 0 {
			keepAll(t, s, all[x.keep])
		}
		if x.agree > 0 {
			agree(t, s, all[x.agree])
		}
		dropOld(t, s)
		dropOld(t, s)
		last, agreed := all[slices.Max(x.want)], all[max(x.agree, 2)]
		for range 2 {
			if got := has(t, s, all); !slices.Equal(got, x.want) {
				t.Fatalf("step %d: %v, want %v", i, got, x.want)
			}
			wantNames(t, s, last, agreed)
			if got := stored(t, d); got != s.bytes+int64(len(beginningMagic)+8) {
				t.Fatalf("step %d: %d bytes on the disk, and the store counts %d", i, got, s.bytes)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = openStarts(t, d, StartLimits{})
		}
	}
	if err := s.Keep(t.Context(), all[1].Start, all[1].images); err == nil {
		t.Fatal("a start that was removed is kept again")
	}
}

// The power goes at each step of a removal. Behind it no start is there in part, those that may be asked for are
// there, and the next removal ends the work.
func TestAPowerCutInARemovalOfStarts(t *testing.T) {
	all := longChain(t)
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		t.Run(fmt.Sprint(loss), func(t *testing.T) {
			t.Parallel()
			seen := map[int]int{}
			for at := 1; ; at++ {
				d := disk(t, uint64(at), loss) //nolint:gosec // small
				f := &failing{Simulator: d}
				s := openStarts(t, f, StartLimits{})
				keepAll(t, s, all[:4]...)
				agree(t, s, all[0])
				agree(t, s, all[1])
				agree(t, s, all[2])
				dropOld(t, s) // the second removal goes over the note of the first
				keepAll(t, s, all[4])
				agree(t, s, all[4])
				f.at, f.ops = at, 0
				err := s.DropOld(t.Context())
				if err != nil {
					if !errors.Is(err, ErrUncertain) {
						t.Fatal(err)
					}
					if _, ok := s.Agreed(); ok {
						t.Fatal("a store goes on behind a removal that failed")
					}
				}
				d.Crash()
				s = openStarts(t, d, StartLimits{})
				got := has(t, s, all)
				if !slices.Equal(got, []int{1, 2, 3, 4}) && !slices.Equal(got, []int{2, 3, 4}) || err == nil && len(got) != 3 {
					t.Fatalf("cut %d: %v, %v", at, got, err)
				}
				seen[len(got)]++
				wantNames(t, s, all[4], all[4])
				dropOld(t, s)
				keepAll(t, s, all[5])
				if got := has(t, s, all); !slices.Equal(got, []int{2, 3, 4, 5}) {
					t.Fatalf("cut %d: gone on: %v", at, got)
				}
				if n := len(filesOf(t, d, startDir+"/digests")); n != 5 {
					t.Fatalf("cut %d: %d files", at, n)
				}
				if n := len(filesOf(t, d, startDir+"/parts")); n != 4*6+1 {
					t.Fatalf("cut %d: %d parts", at, n)
				}
				if err == nil {
					break
				}
				if at > 200 {
					t.Fatal("the cuts do not end")
				}
			}
			if seen[4] == 0 || seen[3] < 2 {
				t.Error(seen)
			}
		})
	}
}

// A record that is gone and that nobody removed is a loss, as before.
func TestALossBesideARemovalIsRefused(t *testing.T) {
	all := longChain(t)
	made := func(t *testing.T) *vfs.Simulator {
		d := disk(t, 1, vfs.Lose)
		s := openStarts(t, d, StartLimits{})
		keepAll(t, s, all[:4]...)
		agree(t, s, all[1])
		agree(t, s, all[2])
		agree(t, s, all[3])
		dropOld(t, s)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for name, damage := range map[string]func(t *testing.T, d *vfs.Simulator) error{
		"the word where the starts begin": func(t *testing.T, d *vfs.Simulator) error {
			return d.Unlink(t.Context(), path.Join(startDir, "digests", beginning))
		},
		"the word where the notes begin": func(t *testing.T, d *vfs.Simulator) error {
			return d.Unlink(t.Context(), path.Join(startDir, "agreed", beginning))
		},
		"a changed word": func(t *testing.T, d *vfs.Simulator) error {
			return write(t.Context(), d, path.Join(startDir, "digests", beginning), []byte{9}, 15)
		},
		"another form": func(t *testing.T, d *vfs.Simulator) error {
			return write(t.Context(), d, path.Join(startDir, "digests", beginning), []byte{9}, 0)
		},
		"a longer word": func(t *testing.T, d *vfs.Simulator) error {
			return write(t.Context(), d, path.Join(startDir, "digests", beginning), []byte{9}, 2000)
		},
		"the first start that is left": func(t *testing.T, d *vfs.Simulator) error {
			names := filesOf(t, d, path.Join(startDir, "digests"))
			slices.Sort(names)
			return d.Unlink(t.Context(), path.Join(startDir, "digests", names[0]))
		},
		"all notes": func(t *testing.T, d *vfs.Simulator) (err error) {
			for _, name := range filesOf(t, d, path.Join(startDir, "agreed")) {
				if name != beginning {
					err = errors.Join(err, d.Unlink(t.Context(), path.Join(startDir, "agreed", name)))
				}
			}
			return err
		},
		"all starts": func(t *testing.T, d *vfs.Simulator) (err error) {
			for _, name := range filesOf(t, d, path.Join(startDir, "digests")) {
				if name != beginning {
					err = errors.Join(err, d.Unlink(t.Context(), path.Join(startDir, "digests", name)))
				}
			}
			return err
		},
	} {
		d := made(t)
		if err := damage(t, d); err != nil {
			t.Fatal(name, err)
		}
		if _, err := OpenStarts(t.Context(), d, startDir, StartLimits{}); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The store of copies removes nothing, so such a word is no file of it.
	d := disk(t, 1, vfs.Lose)
	if err := open(t, d, Limits{}).Close(); err != nil {
		t.Fatal(err)
	}
	if err := vfs.PublishFile(t.Context(), d, dir+"/x", dir+"/"+beginning, []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), d, dir, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Error(err)
	}
}

// The evidence of the takeovers before one goes with a power cut at each step. What is left still refuses a list that
// does not fit, and none that is over comes back.
func TestOldTakeoversAreRemoved(t *testing.T) {
	of := func(n uint64) record.Hash { return hashOf(t, authority(n)) }
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		seen := map[bool]int{}
		for at := 1; ; at++ {
			d := disk(t, uint64(at), loss) //nolint:gosec // small
			f := &failing{Simulator: d}
			s := openTakeovers(t, f, Limits{})
			for _, n := range []uint64{2, 3, 4} {
				if err := s.Keep(t.Context(), taken(t, n)); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(s.DropOld(t.Context(), of(1)), s.DropOld(t.Context(), of(5)), s.DropOld(t.Context(), of(2))); err != nil || len(s.names) != 3 {
				t.Fatal(err, s.names)
			}
			f.at, f.ops = at, 0
			err := s.DropOld(t.Context(), of(4))
			if err != nil && !errors.Is(err, ErrUncertain) {
				t.Fatal(err)
			}
			d.Crash()
			s = openTakeovers(t, d, Limits{})
			_, two, err2 := s.Load(t.Context(), of(2))
			_, three, err3 := s.Load(t.Context(), of(3))
			_, four, err4 := s.Load(t.Context(), of(4))
			if errors.Join(err2, err3, err4) != nil || !four || two != three || err == nil && two {
				t.Fatalf("cut %d: %v %v %v, %v", at, two, three, four, errors.Join(err2, err3, err4))
			}
			seen[two]++
			if err := s.DropOld(t.Context(), of(4)); err != nil || len(filesOf(t, d, takeoverDir)) != 2 {
				t.Fatal(err, filesOf(t, d, takeoverDir))
			}
			if err := s.Keep(t.Context(), taken(t, 3)); !errors.Is(err, ErrOver) {
				t.Fatalf("one that is over: %v", err)
			}
			short := taken(t, 5)
			short.Predecessors = slices.Delete(short.Predecessors, 1, 2)
			if err := s.Keep(t.Context(), short); !errors.Is(err, ErrDiffer) {
				t.Fatalf("a list that lacks an authority: %v", err)
			}
			if err := errors.Join(s.Keep(t.Context(), taken(t, 4)), s.Keep(t.Context(), taken(t, 5))); err != nil {
				t.Fatal(err)
			}
			if names := s.names; len(names) != 2 || !strings.HasPrefix(names[1], "00000004-") {
				t.Fatal(names)
			}
			if err == nil {
				break
			}
			if at > 100 {
				t.Fatal("the cuts do not end")
			}
		}
		if seen[true] == 0 || seen[false] < 2 {
			t.Error(loss, seen)
		}
	}
}
