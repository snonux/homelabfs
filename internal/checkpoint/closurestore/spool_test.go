package closurestore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

var errUnlink = errors.New("injected unlink")

// stuck is the witness whose removals fail while it is set.
type stuck struct {
	*witness
	set bool
}

func (s *stuck) Unlink(ctx context.Context, name string) error {
	if s.set {
		return errUnlink
	}
	return s.witness.Unlink(ctx, name)
}

// temps lists the store's files with the prefix of temporary ones.
func (f *fixture) temps() (names []string) {
	f.t.Helper()
	d, err := f.w.OpenDir(f.t.Context(), f.s.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	entries, err := d.ReadDir(f.t.Context(), vfs.MaxReadDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name, tempPrefix) {
			names = append(names, e.Name)
		}
	}
	if len(entries) == 0 {
		f.t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

func (f *fixture) make(name string, mode fs.FileMode) {
	f.t.Helper()
	file, err := f.w.Simulator.Open(f.t.Context(), f.s.dir+"/"+name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		f.t.Fatal(err)
	}
}

// Whichever rename of a publication fails, and whether it took effect or not: no
// temporary file is left, and the first error is the caller's. If the removal
// fails too, the error is the same and the next open removes the file.
func TestFailedRenameLeavesNoSpool(t *testing.T) {
	for _, effect := range []bool{false, true} {
		for _, unlink := range []bool{false, true} {
			for k := 1; k <= 4; k++ { // the archive's artifact, baseline, manifest, pointer
				t.Run(fmt.Sprintf("effect%v-unlink%v-%d", effect, unlink, k), func(t *testing.T) {
					f := newFixture(t, vfs.Config{}, 7)
					disk := &stuck{f.w, unlink}
					f.s.b = disk
					seen := 0
					hook := func(op string) error {
						if op == "rename" {
							if seen++; seen == k {
								return errInjected
							}
						}
						return nil
					}
					if effect {
						f.w.after = hook
					} else {
						f.w.step = hook
					}
					archive, err := f.s.Archive(t.Context(), testStream, f.src)
					if err == nil {
						base, putErr := f.s.Put(t.Context(), []byte("baseline"))
						if err = putErr; err == nil {
							_, err = f.s.Publish(t.Context(), f.manifest(base, archive), nil)
						}
					}
					f.w.step, f.w.after = nil, nil
					if !errors.Is(err, errInjected) || !errors.Is(err, ErrUncertain) || errors.Is(err, errUnlink) {
						t.Fatalf("%d renames: %v", seen, err)
					}
					want := 0
					if unlink && !effect {
						want = 1
					}
					if left := f.temps(); len(left) != want {
						t.Fatalf("left: %v", left)
					}
					f.open()
					if left := f.temps(); len(left) != 0 {
						t.Fatalf("after the next open: %v", left)
					}
					if err := f.checkpoint(t.Context()); err != nil {
						t.Fatal(err)
					}
					f.wantWhole("repeated", 7)
				})
			}
		}
	}
}

// Open removes exactly what a spool leaves: more than one page of them, but no file
// with another name, mode or kind, and none of the store's. A removal that fails
// stops nothing.
func TestOpenRemovesLeftSpools(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	hex := strings.Repeat("0a", 16)
	kept := []string{"tmp-", "tmp-" + hex[2:], "tmp-" + hex + "00", "tmp-" + strings.ToUpper(hex), "tmp-" + hex[1:] + "g", "tmp-" + hex + "-anchor"}
	for _, name := range kept {
		f.make(name, 0o600)
	}
	foreign, dir := "tmp-"+strings.Repeat("0b", 16), "tmp-"+strings.Repeat("0c", 16)
	f.make(foreign, 0o644)
	if err := f.w.Simulator.Mkdir(t.Context(), f.s.dir+"/"+dir, 0o700); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, foreign, dir)
	slices.Sort(kept)
	for n := range 150 {
		f.make(fmt.Sprintf("tmp-%032x", n), 0o600)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	disk := &stuck{f.w, true}
	s, err := Open(t.Context(), disk, id(1), id(9))
	if err != nil {
		t.Fatalf("with removals that fail: %v", err)
	}
	f.s = s
	if left := f.temps(); len(left) != 150+len(kept) {
		t.Fatalf("%d left", len(left))
	}
	f.open()
	if left := f.temps(); !slices.Equal(left, kept) {
		t.Fatalf("left %v, want %v", left, kept)
	}
	f.wantWhole("swept", 7)
}

// A store that Open refuses keeps every file: it is evidence. A second open beside
// a store that is in use touches nothing either.
func TestRefusedOpenRemovesNothing(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	name := "tmp-" + strings.Repeat("0a", 16)
	f.make(name, 0o600)
	if _, err := Open(t.Context(), f.w, id(1), id(9)); !errors.Is(err, vfs.ErrLocked) {
		t.Fatal(err)
	}
	if left := f.temps(); !slices.Equal(left, []string{name}) {
		t.Fatalf("beside an open store: %v", left)
	}
	f.overwrite(pointerName, []byte("damaged"))
	if _, err := f.reopen(); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	if left := f.temps(); !slices.Equal(left, []string{name}) {
		t.Fatalf("a refused store: %v", left)
	}
}

// Whether an entry is a spool is decided by all of name, kind, mode and links.
func TestSpooled(t *testing.T) {
	good := vfs.Entry{Name: "tmp-" + strings.Repeat("0a", 16), Info: vfs.Info{Mode: 0o600, Links: 1}}
	if !spooled(good) {
		t.Fatal("a spool is not seen")
	}
	for name, change := range map[string]func(*vfs.Entry){
		"links": func(e *vfs.Entry) { e.Info.Links = 2 }, "mode": func(e *vfs.Entry) { e.Info.Mode = 0o400 },
		"kind": func(e *vfs.Entry) { e.Info.Mode |= fs.ModeDir }, "prefix": func(e *vfs.Entry) { e.Name = e.Name[4:] },
	} {
		e := good
		change(&e)
		if spooled(e) {
			t.Errorf("%s: taken for a spool", name)
		}
	}
}
