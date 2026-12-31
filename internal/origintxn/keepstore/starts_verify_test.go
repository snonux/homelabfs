package keepstore

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Verify finds what LoadDigest would, in as many looks as the time asks for, and reads a file once.
func TestAStartIsVerifiedInParts(t *testing.T) {
	all := chainOf(t)
	d := disk(t, 1, vfs.Lose)
	s := openStarts(t, d, StartLimits{})
	keepAll(t, s, all...)
	var c PartsCheck
	if ok, err := s.Verify(t.Context(), record.Hash{1}, &c); ok || err != nil {
		t.Fatalf("a start that is not here: %v, %v", ok, err)
	}
	files := len(s.kept[2].parts) + 1 // and its digest
	looks := 0
	for ; ; looks++ {
		had := len(c.sound)
		ok, err := s.Verify(&ending{Context: t.Context(), after: 6 * (had + 1)}, all[2].Digest, &c) // the disk looks at it too
		if !ok || err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(ok, err)
		}
		if err == nil {
			break
		}
		if len(c.sound) <= had {
			t.Fatalf("look %d: %d files are sound, before %d", looks, len(c.sound), had)
		}
	}
	if looks == 0 || len(c.sound) != files {
		t.Errorf("%d looks, and %d of %d files are sound", looks, len(c.sound), files)
	}
	if ok, err := s.Verify(t.Context(), all[1].Digest, &c); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for name := range s.kept[2].parts { // one after the other, each found alone
		file := path.Join(startDir, "parts", name)
		var was [1]byte
		f, err := d.Open(t.Context(), file, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.ReadAt(t.Context(), was[:], 4); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Close(), write(t.Context(), d, file, []byte{was[0] ^ 1}, 4)); err != nil {
			t.Fatal(err)
		}
		var fresh PartsCheck
		for range 2 {
			if ok, err := s.Verify(t.Context(), all[2].Digest, &fresh); !ok || !errors.Is(err, ErrCorrupt) {
				t.Errorf("%s is damaged: %v, %v", name, ok, err)
			}
		}
		if err := write(t.Context(), d, file, was[:], 4); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Verify(t.Context(), all[2].Digest, &fresh); !ok || err != nil {
			t.Fatalf("%s is back: %v, %v", name, ok, err)
		}
	}
	for name := range s.kept[2].parts { // a file that a look took is seen to be another one, or gone
		file := path.Join(startDir, "parts", name)
		if err := write(t.Context(), d, file, []byte{1}, s.kept[2].parts[name]); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Verify(t.Context(), all[2].Digest, &c); !ok || !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s is longer: %v, %v", name, ok, err)
		}
		if err := d.Unlink(t.Context(), file); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Verify(t.Context(), all[2].Digest, &c); !ok || !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s is gone: %v, %v", name, ok, err)
		}
		break
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(t.Context(), all[2].Digest, &c); err == nil {
		t.Error("a closed store is read")
	}
}

// From gives the starts that a takeover of one authority can ask for.
func TestTheStartsFromTheAgreedOneOn(t *testing.T) {
	all := longChain(t) // four of the first authority, two of the second
	s := openStarts(t, disk(t, 1, vfs.Lose), StartLimits{})
	keepAll(t, s, all...)
	first, second := all[0].Checkpoint.Manifest.Authority, all[4].Checkpoint.Manifest.Authority
	for _, x := range []struct {
		agrees        int // before the look, -1 for none
		first, second []int
		of, ofSecond  bool
	}{{-1, []int{0, 1, 2, 3}, []int{4, 5}, false, false}, {2, []int{2, 3}, []int{4, 5}, true, false}, {4, nil, []int{4, 5}, false, true}, {5, nil, []int{5}, false, true}} {
		if x.agrees >= 0 {
			agree(t, s, all[x.agrees])
		}
		for hash, want := range map[record.Hash]struct {
			starts []int
			agreed bool
		}{first: {x.first, x.of}, second: {x.second, x.ofSecond}} {
			got, agreed, err := s.From(hash)
			if err != nil || agreed != want.agreed || !slices.EqualFunc(got, want.starts, func(k KeptStart, i int) bool { return k.Digest == all[i].Digest }) {
				t.Errorf("start %d agreed, authority %x: %d starts, %v, %v", x.agrees, hash[:4], len(got), agreed, err)
			}
		}
	}
	dropOld(t, s)
	if ok, err := s.Verify(t.Context(), all[2].Digest, &PartsCheck{}); ok || err != nil {
		t.Errorf("a start that was dropped: %v, %v", ok, err)
	}
}
