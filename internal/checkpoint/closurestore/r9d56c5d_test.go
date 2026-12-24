package closurestore

import (
	"slices"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Two tests of the review of 9d5 slice 6c5c2 that slice 6c5d took away together with a third
// one. Only the third was about what 6c5d changed (the count of a healed file).

// A whole pointer of this closure that names an unknown checkpoint stays for Point and for the
// open, but a publication writes over it, as the spec says.
func TestR9d56c5dPublishOverAnUnknownPointer(t *testing.T) {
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
func TestR9d56c5dCopiesOfAnEarlierLifetime(t *testing.T) {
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
