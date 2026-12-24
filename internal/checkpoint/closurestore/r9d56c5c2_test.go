package closurestore

import (
	"slices"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review of 9d5 slice 6c5c2.

// The healed file is a new one, but it inherits the count of the old: a single failed read of
// it, in the same pass or the next, is enough to write it again. The bytes are right each time.
func TestR9d56c5c2HealedFileInheritsTheCount(t *testing.T) {
	for _, next := range []bool{false, true} {
		f, name, heal := healingFixture(t, vfs.Config{}, "artifact")
		right := f.files()[name]
		told := 0
		f.s.heal.told = func(error) { told++ }
		f.breaks(name, syscall.EIO)
		for range 2 {
			f.s.NextPass()
			f.unchanged(heal, syscall.EIO)
		}
		f.s.NextPass()
		if err := heal(); err != nil || told != 1 {
			t.Fatal(told, err)
		}
		f.breaks(name, syscall.EIO) // the new file, for the first time
		if next {
			f.s.NextPass()
		}
		if err := heal(); err != nil || told != 2 || f.files()[name] != right {
			t.Fatalf("next pass %v: written %d times, %v: the count starts anew now, change the test", next, told, err)
		}
	}
}

// A whole pointer of this closure that names an unknown checkpoint stays for Point and for the
// open, but a publication writes over it, though the spec says that it refuses.
func TestR9d56c5c2PublishOverAnUnknownPointer(t *testing.T) {
	f, _, point := healingFixture(t, vfs.Config{}, "pointer")
	unknown := pointer{cluster: id(1), closure: id(9), digest: record.Hash{7}, length: 9}.encode()
	f.overwrite(pointerName, unknown)
	f.unchanged(point, ErrCorrupt)
	f.append(6)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatalf("a publication refuses it now, change the test: %v", err)
	}
	f.open()
	f.wantWhole("published", f.last())
}

// Copies of an earlier process count, of both kinds, and a new process deletes none.
func TestR9d56c5c2CopiesOfAnEarlierLifetime(t *testing.T) {
	f, name, heal := healingFixture(t, vfs.Config{}, "artifact")
	right := f.files()[name]
	break3 := func() {
		t.Helper()
		f.breaks(name, syscall.EIO)
		for range 3 {
			f.s.NextPass()
			_ = heal()
		}
		if f.files()[name] != right {
			t.Fatal("not healed")
		}
	}
	break3()
	for _, bad := range []string{"one", "two", "three"} {
		f.overwrite(name, []byte(bad))
		if err := heal(); err != nil {
			t.Fatal(err)
		}
	}
	names := func() []string { out := f.kept(); slices.Sort(out); return out }
	before := names()
	if len(before) != 4 {
		t.Fatal(before)
	}
	if err := f.heals(Known{}, nil); err != nil {
		t.Fatal(err)
	}
	break3()
	f.overwrite(name, []byte("four"))
	if err := heal(); err != nil || f.files()[name] != right || !slices.Equal(before, names()) {
		t.Fatalf("%v: %v", err, names())
	}
}
