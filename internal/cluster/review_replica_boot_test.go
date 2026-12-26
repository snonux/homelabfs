package cluster

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Exercise boot-record creation separately from order-file creation.
type reviewBootDisk struct{ *reviewLaunchDisk }

func (d reviewBootDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.lifetimeDisk.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	phase := "readback"
	if flag&os.O_CREATE != 0 {
		phase = "append"
	}
	return &reviewLaunchFile{File: f, Statter: f.(vfs.Statter), disk: d.reviewLaunchDisk, stage: phase}, nil
}

func TestReviewReplicaBootSyncs(t *testing.T) {
	milestones := []string{"write append", "sync append", "close append", "dir .", "read readback", "close readback"}
	for _, fail := range append(slices.Clone(milestones), "") {
		t.Run(fail, func(t *testing.T) {
			dir := newControl(t)
			l, err := StartOrdered(t.Context(), dir, testID(1), testID(2))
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
			trace := reviewBootDisk{&reviewLaunchDisk{lifetimeDisk: disk, fail: fail}}
			err = l.writeBoot(t.Context(), trace, testID(8))
			if fail == "" {
				if err != nil || !slices.Equal(trace.events, milestones) {
					t.Errorf("got %v %v", trace.events, err)
				}
			} else if !errors.Is(err, errLaunchIO) {
				t.Errorf("%v at %s", err, fail)
			}
		})
	}
}

// A different valid record, or the correct one with non-private metadata,
// does not prove a boot change. Recheck even after a successful read.
func TestReviewReplicaBootPrivateHistory(t *testing.T) {
	for _, tc := range []string{"copied", "mode", "linked-current", "trailing", "linked-previous"} {
		t.Run(tc, func(t *testing.T) {
			dir := newControl(t)
			a := replicaStart(t, dir, 7)
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			l := replicaStart(t, dir, 8)
			if _, ok, err := l.ReplicaBoot(t.Context()); err != nil || !ok {
				t.Fatalf("before: %v %v", ok, err)
			}
			old := filepath.Join(dir, bootName(a.Identity()))
			now := filepath.Join(dir, bootName(l.Identity()))
			err := reviewChangeBoot(tc, old, now)
			if err != nil {
				t.Fatal(err)
			}
			if b, ok, err := l.ReplicaBoot(t.Context()); err == nil || ok || b.Valid() {
				t.Errorf("after: %v %v %v", b, ok, err)
			}
		})
	}
}

func reviewChangeBoot(tc, old, now string) error {
	switch tc {
	case "mode":
		return os.Chmod(old, 0640)
	case "linked-current":
		return os.Link(now, now+".second")
	case "linked-previous":
		return os.Link(old, old+".second")
	case "copied":
		raw, err := os.ReadFile(now)
		if err != nil {
			return err
		}
		return os.WriteFile(old, raw, 0600)
	default:
		raw, err := os.ReadFile(now)
		if err != nil {
			return err
		}
		return os.WriteFile(now, append(raw, ' '), 0600)
	}
}
