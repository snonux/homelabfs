package normalnode

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// No child of formation-v1 should be created before its name is durable,
// even when a previous attempt left the root in place.
func TestReviewF7ParentFailureStopsBeforeChild(t *testing.T) {
	f := newFormationStore(t.TempDir(), fsapi.UUID{7})
	blocked := errors.New("parent unavailable")
	for range 2 {
		err := f.mkdirs(func(parent string) error {
			if parent != f.control {
				t.Fatalf("unexpected second sync at %q", parent)
			}
			return blocked
		})
		if !errors.Is(err, blocked) {
			t.Fatalf("sync failure not returned: %v", err)
		}
		if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("child after failed first sync: %v", err)
		}
	}
}

// A sync error on the second parent leaves an empty cluster directory.
// The ordinary write path must resume there without replacing an earlier record.
func TestReviewF7RetryKeepsOriginalRecord(t *testing.T) {
	f := newFormationStore(t.TempDir(), fsapi.UUID{9})
	blocked := errors.New("second parent unavailable")
	err := f.mkdirs(func(parent string) error {
		if parent == filepath.Dir(f.dir) {
			return blocked
		}
		return syncDirectory(parent)
	})
	if !errors.Is(err, blocked) {
		t.Fatalf("second sync failure not returned: %v", err)
	}
	if names, err := os.ReadDir(f.dir); err != nil || len(names) != 0 {
		t.Fatalf("want empty cluster directory, got %v, %v", names, err)
	}
	ctx := t.Context()
	if err := f.write(ctx, preparedName, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := f.write(ctx, preparedName, []byte("replacement")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("unexpected result on repeat: %v", err)
	}
	if err := f.write(ctx, committedName, []byte("committed")); err != nil {
		t.Fatal(err)
	}
	if got, err := f.read(ctx, preparedName); err != nil || string(got) != "first" {
		t.Fatalf("earlier preparation changed: %q, %v", got, err)
	}
}
