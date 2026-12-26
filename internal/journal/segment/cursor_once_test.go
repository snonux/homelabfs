package segment

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// A complete verification that meets damage once, and does not meet it when it looks again (task 6m5,
// condition C1 of the review): what it found must not be forgotten.

// onceBad answers wrongly in the first reading of one segment, and rightly ever after.
type onceBad struct {
	Backend
	name string
	fail error // nil: a wrong byte
	met  bool
}

type onceBadFile struct {
	vfs.File
	b *onceBad
}

func (b *onceBad) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flag, perm)
	if err != nil || name != b.name || b.met {
		return f, err
	}
	b.met = true
	return onceBadFile{f, b}, nil
}

func (f onceBadFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.b.fail != nil {
		return 0, f.b.fail
	}
	n, err := f.File.ReadAt(ctx, p, off)
	if off == 0 && n > 150 {
		p[150] ^= 4 // in the body of the OPEN: its checksum is wrong then
	}
	return n, err
}

var errOnce = errors.New("the disk refused one read")

func TestARebuildKeepsWhatItsFirstReadingFound(t *testing.T) {
	sim, s, _, _, r := cursorFixture(t)
	for i, seg := range r.Segments {
		for _, fail := range []error{errOnce, nil} {
			t.Run(fmt.Sprintf("segment %d, %v", i, fail), func(t *testing.T) {
				b := &onceBad{Backend: sim, name: seg.Name, fail: fail}
				c, log := NewCursor(b, s, RecoveryOptions{}), &cursorLog{}
				err := log.refresh(t.Context(), c)
				if !b.met || err == nil || c.Valid() || fail != nil && !errors.Is(err, fail) {
					t.Fatalf("met %v, valid %v: %v", b.met, c.Valid(), err)
				}
				if err = log.refresh(t.Context(), c); err != nil {
					t.Fatal(err)
				}
				requireSameAsReader(t, sim, s, log.entries)
			})
		}
	}
}

// What the caller says of a frame counts as well: the service compares each one with the applied history.
func TestARebuildKeepsWhatItsCallerFound(t *testing.T) {
	sim, s, _, _, _ := cursorFixture(t)
	c, calls := NewCursor(sim, s, RecoveryOptions{}), 0
	err := c.Refresh(t.Context(), func() {}, func(Entry) error {
		if calls++; calls == 5 {
			return ErrPrefixChanged
		}
		return nil
	})
	if !errors.Is(err, ErrPrefixChanged) || c.Valid() {
		t.Fatalf("after %d frames: %v", calls, err)
	}
}

// A repair explains what is wrong in the last segment, and nothing before it.
func TestARepairExplainsTheLastSegmentOnly(t *testing.T) {
	for _, before := range []bool{false, true} {
		t.Run(fmt.Sprintf("damage before it %v", before), func(t *testing.T) {
			sim, s, _, _, r := cursorFixture(t)
			last := r.Segments[len(r.Segments)-1].Name
			raw := fileBytes(t, sim, last)
			replaceFile(t, sim, last, raw[:len(raw)-1])
			b, repaired := &onceBad{Backend: sim, fail: errOnce}, 0
			if before {
				b.name = r.Segments[0].Name
			}
			c, log := NewCursor(b, s, RecoveryOptions{Repair: func(context.Context, Tail) error { repaired++; return nil }}), &cursorLog{}
			if err := log.refresh(t.Context(), c); repaired != 1 || errors.Is(err, errOnce) != before || !before && err != nil {
				t.Fatalf("%d repairs: %v", repaired, err)
			}
			if err := log.refresh(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			requireSameAsReader(t, sim, s, log.entries)
		})
	}
}

// A repair can leave every name and every size as it was. It has repaired all the same, so what the first
// reading found is explained: the tail is part of a SEAL, and in its place comes a whole frame as long as that part.
func TestARepairThatLeavesNamesAndSizes(t *testing.T) {
	s := testStream(2)
	made := func(end func(*Writer) error) []byte {
		sim := simulator(t, vfs.Config{}, s)
		w := mustWriter(t, sim, s, testOptions(s))
		mustAppend(t, w, s)
		if err := errors.Join(end(w), w.Close()); err != nil {
			t.Fatal(err)
		}
		r, err := Recover(t.Context(), sim, s, RecoveryOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return fileBytes(t, sim, r.Segments[0].Name)
	}
	one := len(made(func(*Writer) error { return nil }))
	whole := made(func(w *Writer) error { mustAppend(t, w, s); return nil })
	sealed := made(func(w *Writer) error { return w.Seal(context.Background()) })
	if len(sealed) <= len(whole) || string(sealed[:one]) != string(whole[:one]) {
		t.Fatalf("a SEAL is to be longer than the frame: %d, %d, %d", one, len(whole), len(sealed))
	}
	sim := simulator(t, vfs.Config{}, s)
	name := s.Directory() + "/00000000000000000001-open.hfj"
	putFile(t, sim, name, sealed[:len(whole)])
	repairs := 0
	o := RecoveryOptions{Repair: func(context.Context, Tail) error { return nil }, Failpoint: func(at string) error {
		if at == "after-truncate" {
			repairs++
			replaceFile(t, sim, name, whole)
		}
		return nil
	}}
	c, log := NewCursor(sim, s, o), &cursorLog{}
	if err := log.refresh(t.Context(), c); err != nil || repairs != 1 {
		t.Fatalf("%d repairs: %v", repairs, err)
	}
	if string(fileBytes(t, sim, name)) != string(whole) {
		t.Fatal("the repair did not leave the size")
	}
	requireSameAsReader(t, sim, s, log.entries)
}

// What a scan before this one found unfinished explains nothing: the same cursor meets the torn tail, whose
// repair is refused, and then an I/O error before it, while the repair is allowed.
func TestARebuildForgetsWhereTheLastOneEnded(t *testing.T) {
	sim, s, _, _, r := cursorFixture(t)
	last := r.Segments[len(r.Segments)-1].Name
	raw := fileBytes(t, sim, last)
	replaceFile(t, sim, last, raw[:len(raw)-1])
	b, refuse := &onceBad{Backend: sim, fail: errOnce}, errors.New("not now")
	c, log := NewCursor(b, s, RecoveryOptions{Repair: func(context.Context, Tail) error { return refuse }}), &cursorLog{}
	if err := log.refresh(t.Context(), c); !errors.Is(err, refuse) {
		t.Fatal(err)
	}
	b.name, refuse = r.Segments[0].Name, nil
	if err := log.refresh(t.Context(), c); !errors.Is(err, errOnce) {
		t.Fatalf("met %v: %v", b.met, err)
	}
}
