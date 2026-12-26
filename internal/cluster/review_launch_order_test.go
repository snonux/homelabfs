package cluster

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Observe the lifetime disk from the first check of the old link through
// the readback. A failure at any of these points must withhold the predecessor.
type reviewLaunchDisk struct {
	lifetimeDisk
	fail   string
	events []string
}

type reviewLaunchFile struct {
	vfs.File
	vfs.Statter
	disk  *reviewLaunchDisk
	stage string
}

var errLaunchIO = errors.New("injected launch I/O failure")

func (d *reviewLaunchDisk) event(stage string) error {
	d.events = append(d.events, stage)
	if d.fail == stage {
		return errLaunchIO
	}
	return nil
}

func (d *reviewLaunchDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.lifetimeDisk.Open(ctx, name, flag, mode)
	if err != nil || !strings.HasPrefix(name, orderDir+"/") {
		return f, err
	}
	stage := "prior"
	if flag&os.O_CREATE != 0 {
		stage = "append"
	} else if strings.HasPrefix(name, orderDir+"/00000002-") {
		stage = "readback"
	} else if slices.Contains(d.events, "close prior") {
		stage = "resync"
	}
	return &reviewLaunchFile{File: f, Statter: f.(vfs.Statter), disk: d, stage: stage}, nil
}

func (d *reviewLaunchDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.event("dir " + name); err != nil {
		return err
	}
	return d.lifetimeDisk.SyncDir(ctx, name)
}

func (f *reviewLaunchFile) Sync(ctx context.Context) error {
	if err := f.disk.event("sync " + f.stage); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

func (f *reviewLaunchFile) Close() error {
	return errors.Join(f.File.Close(), f.disk.event("close "+f.stage))
}

func (f *reviewLaunchFile) ReadAt(ctx context.Context, raw []byte, off int64) (int, error) {
	if err := f.disk.event("read " + f.stage); err != nil {
		return 0, err
	}
	return f.File.ReadAt(ctx, raw, off)
}

func (f *reviewLaunchFile) WriteAt(ctx context.Context, data []byte, off int64) (int, error) {
	if err := f.disk.event("write " + f.stage); err != nil {
		n, writeErr := f.File.WriteAt(ctx, data[:len(data)/2], off)
		return n, errors.Join(err, writeErr)
	}
	return f.File.WriteAt(ctx, data, off)
}

func TestReviewLaunchDurability(t *testing.T) {
	milestones := []string{"read prior", "close prior", "sync resync", "close resync", "write append", "sync append", "close append", "dir " + orderDir, "dir .", "read readback", "close readback"}
	for _, fail := range append(slices.Clone(milestones), "") {
		t.Run("at "+fail, func(t *testing.T) {
			dir := newControl(t)
			first := orderedStart(t, dir, Identity{})
			l, err := Start(t.Context(), dir, testID(1), testID(2))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := l.Close(); err != nil {
					t.Error(err)
				}
			}()
			disk, err := vfs.NewOS(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := disk.Close(); err != nil {
					t.Error(err)
				}
			}()
			trace := &reviewLaunchDisk{lifetimeDisk: disk, fail: fail}
			prev, err := recordOrder(t.Context(), trace, l.Identity())
			if fail == "" {
				if err != nil || !slices.Equal(prev, []Identity{first, l.Identity()}) || !slices.Equal(trace.events, milestones) {
					t.Fatalf("previous %v, error %v, events %v", prev, err, trace.events)
				}
			} else if !errors.Is(err, errLaunchIO) || prev != nil {
				t.Fatalf("got %v, %v, events %v after %q", prev, err, trace.events, fail)
			}
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			switch fail {
			case "write append":
				refuseOrder(t, dir)
			case "sync append", "dir " + orderDir, "dir .":
				orderedStart(t, dir, l.Identity())
			}
		})
	}
}

// A valid UUID from the same directory in the final link is insufficient.
// Preserve the entire chain when an older link jumps over its predecessor.
func TestReviewLaunchBrokenInterior(t *testing.T) {
	dir := newControl(t)
	a := orderedStart(t, dir, Identity{})
	b := orderedStart(t, dir, a)
	c := orderedStart(t, dir, b)
	orderedStart(t, dir, c)
	path := filepath.Join(dir, orderDir, orderName(3, c.Incarnation))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	damaged := strings.Replace(string(raw), b.Incarnation.String(), a.Incarnation.String(), 1)
	if damaged == string(raw) {
		t.Fatal("did not find the previous launch")
	}
	if err := os.WriteFile(path, []byte(damaged), 0600); err != nil {
		t.Fatal(err)
	}
	refuseOrder(t, dir)
	if got, err := os.ReadFile(path); err != nil || string(got) != damaged {
		t.Fatalf("corrupt record changed: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, orderDir)); err != nil || len(entries) != 4 {
		t.Fatalf("unexpected chain length %d: %v", len(entries), err)
	}
}

func TestReviewLaunchDefaultHistory(t *testing.T) {
	dir := newControl(t)
	for range 2 {
		l, err := Start(t.Context(), dir, testID(1), testID(2))
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	refuseOrder(t, dir)
	if _, err := os.Lstat(filepath.Join(dir, orderDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("order inferred retrospectively: %v", err)
	}
}
