package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task rc5, from the review of 4d5 (N4): the redo that finishes an
// identity.json meets a failing disk, is itself cut, or finds something at that
// name that is no private file.

// identityFault is how the repair of an identity.json fails: at its write,
// of which keep bytes arrive (never all), or at its fsync.
type identityFault struct {
	name string
	keep int
	err  error // nil: the write is short and reports no error
	sync bool
}

// want is the error that the start has to report.
func (i identityFault) want() error {
	if i.err == nil {
		return io.ErrShortWrite
	}
	return i.err
}

var identityFaults = []identityFault{
	{name: "write error, nothing written", err: fsapi.IO},
	{name: "write error after one byte", keep: 1, err: fsapi.IO},
	{name: "no space for the last byte", keep: 1 << 20, err: fsapi.NoSpace},
	{name: "short write", keep: 60},
	{name: "fsync error", sync: true, err: fsapi.IO},
}

type identityFaultFS struct {
	Filesystem
	fault identityFault
}

type identityFaultFile struct {
	vfs.File
	fault identityFault
}

func (f identityFaultFS) Open(ctx context.Context, p string, flag int, mode fs.FileMode) (vfs.File, error) {
	file, err := f.Filesystem.Open(ctx, p, flag, mode)
	if err != nil || path.Base(p) != "identity.json" {
		return file, err
	}
	return identityFaultFile{file, f.fault}, nil
}

func (f identityFaultFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if f.fault.sync {
		return f.File.WriteAt(ctx, b, off)
	}
	n, err := f.File.WriteAt(ctx, b[:min(f.fault.keep, len(b)-1)], off)
	return n, errors.Join(err, f.fault.err)
}

func (f identityFaultFile) Sync(ctx context.Context) error {
	if f.fault.sync {
		return f.fault.err
	}
	return f.File.Sync(ctx)
}

// failRedo redoes the creation on a disk with that fault. The start must be
// refused with the disk's own error, not with one that calls the file damaged,
// and leave a beginning of the file for the next start.
func failRedo(f *fixture, create Operation, p string, raw []byte, fault identityFault) {
	f.t.Helper()
	disk := f.store.data
	f.store.data = identityFaultFS{disk, fault}
	err := f.store.ApplyAt(f.t.Context(), create, journalMark(f, 36, 5))
	f.store.data = disk
	if !errors.Is(err, fault.want()) {
		f.t.Fatalf("%s: the start says %v, want %v", fault.name, err, fault.want())
	}
	got, err := os.ReadFile(p)
	if err != nil || !bytes.HasPrefix(raw, got) || (len(got) == len(raw)) != fault.sync {
		f.t.Fatalf("%s left %q of %q: %v", fault.name, got, raw, err)
	}
	if err = f.store.Abandon(); err != nil {
		f.t.Fatal(err)
	}
}

// TestRedoOfAnIdentityIsCutTwice: a short write, a write error or a failed
// fsync in the repair refuses that start, whatever an earlier one left, and
// the third start finishes the file.
func TestRedoOfAnIdentityIsCutTwice(t *testing.T) {
	for _, trim := range []bool{false, true} {
		for _, first := range identityFaults {
			for _, second := range identityFaults {
				if first.sync && !second.sync {
					continue // the file is whole, so the second start writes nothing
				}
				t.Run(fmt.Sprintf("trim=%v/%s/%s", trim, first.name, second.name), func(t *testing.T) {
					f, create, p, raw := createdThenCut(t, trim, fsapi.Regular, func(_ *fixture, p string, _ []byte) {
						if err := os.Truncate(p, 0); err != nil {
							t.Fatal(err)
						}
					})
					failRedo(f, create, p, raw, first)
					reopenForRedo(f, objectID(30))
					failRedo(f, create, p, raw, second)
					reopenForRedo(f, objectID(30))
					if err := f.store.ApplyAt(t.Context(), create, journalMark(f, 36, 5)); err != nil {
						t.Fatalf("the third start: %v", err)
					}
					if err := f.store.RecoverDone(t.Context()); err != nil {
						t.Fatal(err)
					}
					if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, raw) {
						t.Fatalf("the third start left %q of %q: %v", got, raw, err)
					}
				})
			}
		}
	}
}

// otherOwnerFS shows every identity.json as another user's. A chown would need
// a test that runs as root.
type otherOwnerFS struct{ Filesystem }

func (f otherOwnerFS) Stat(ctx context.Context, p string) (vfs.Info, error) {
	info, err := f.Filesystem.Stat(ctx, p)
	if path.Base(p) == "identity.json" {
		info.UID++
	}
	return info, err
}

// notPrivate is what can be at the name instead of a private file.
var notPrivate = []struct {
	name  string
	plant func(p string) error
	owner bool
	want  error // the root itself refuses to look at a link or a FIFO
}{
	// The links are relative: they stay inside the root, which would refuse one
	// that leaves it for another reason.
	{name: "symlink", want: unix.ELOOP, plant: func(p string) error {
		return errors.Join(os.Rename(p, p+"-target"), os.Symlink("identity.json-target", p))
	}},
	{name: "symlink for the directory", want: unix.ELOOP, plant: func(p string) error {
		dir := filepath.Dir(p)
		return errors.Join(os.Rename(dir, dir+"-target"), os.Symlink(filepath.Base(dir)+"-target", dir))
	}},
	{name: "FIFO", want: unix.EINVAL, plant: func(p string) error { return errors.Join(os.Rename(p, p+"-target"), unix.Mkfifo(p, 0o600)) }},
	{name: "owner", want: fsapi.Invalid, plant: func(string) error { return nil }, owner: true},
}

// TestRedoRefusesAnIdentityThatIsNotPrivate: the unfinished bytes are behind a
// symlink or belong to another user, or the name is a FIFO. The redo refuses
// it before it opens anything, and writes nothing through it.
func TestRedoRefusesAnIdentityThatIsNotPrivate(t *testing.T) {
	const begun = 20 // bytes of the identity that are there: a private file would be finished
	for _, c := range notPrivate {
		t.Run(c.name, func(t *testing.T) {
			f, create, p, raw := createdThenCut(t, false, fsapi.Regular, func(_ *fixture, p string, _ []byte) {
				if err := errors.Join(os.Truncate(p, begun), c.plant(p)); err != nil {
					t.Fatal(err)
				}
			})
			before, err := os.Lstat(p)
			if err != nil {
				t.Fatal(err)
			}
			disk := &openLog{Filesystem: f.store.data}
			f.store.data = disk
			if c.owner {
				f.store.data = otherOwnerFS{disk}
			}
			if err := f.store.ApplyAt(t.Context(), create, journalMark(f, 36, 5)); !errors.Is(err, c.want) {
				t.Fatalf("not refused as a file that is not private: %v", err)
			}
			if disk.opened {
				t.Fatal("the redo opened it")
			}
			if after, err := os.Lstat(p); err != nil || after.Mode() != before.Mode() || after.Size() != before.Size() {
				t.Fatalf("the refusal changed it: %v, %v, was %v", err, after, before)
			}
			target := p
			if _, err := os.Lstat(p + "-target"); err == nil {
				target += "-target"
			}
			if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, raw[:begun]) {
				t.Fatalf("the redo wrote %q, was %q: %v", got, raw[:begun], err)
			}
		})
	}
}

// openLog notes an open of an identity.json.
type openLog struct {
	Filesystem
	opened bool
}

func (l *openLog) Open(ctx context.Context, p string, flag int, mode fs.FileMode) (vfs.File, error) {
	if path.Base(p) == "identity.json" {
		l.opened = true
	}
	return l.Filesystem.Open(ctx, p, flag, mode)
}
