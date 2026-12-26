//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/storage"
)

// A replay syncs no object, so what a workspace knows is durable only with its index: that is synced before
// LAST names the workspace (docs/spec/Durability/06-old-workspaces.md; task 6m5, point 4).

// cutAt is what the disk has when the power goes at one change of a start: the names that the start
// has made, and the index as its last sync left it.
type cutAt struct {
	dir    string // a copy of the directory of workspaces
	index  []byte // nil: never synced
	marker string
	last   bool // LAST names the new workspace
}

// changesOf starts c and says what a power cut would leave before and after each
// change that the start makes at its marker and LAST.
func changesOf(t *testing.T, c Config) (id string, cuts []cutAt) {
	t.Helper()
	before := workspacesOf(t, c)
	var index []byte
	look := func() {
		at := cutAt{dir: filepath.Join(t.TempDir(), "workspaces"), index: slices.Clone(index)}
		for _, w := range workspacesOf(t, c) {
			if !slices.Contains(before, w) {
				id = w
			}
		}
		if out, err := exec.Command("cp", "-a", workspacesDir(c), at.dir).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		at.marker = markerOf(t, c, id)
		raw, err := os.ReadFile(filepath.Join(workspacesDir(c), oldspace.Pointer))
		if err != nil {
			t.Fatal(err)
		}
		at.last = id != "" && strings.Contains(string(raw), id)
		cuts = append(cuts, at)
	}
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return watchedDisk{f, look} }
	syncIndex = func(ctx context.Context, data storage.Filesystem) error {
		look() // the replay has ended, and nothing of it is durable
		if err := storage.SyncIndex(ctx, data); err != nil {
			return err
		}
		var err error
		index, err = os.ReadFile(filepath.Join(data.(interface{ HostPath() string }).HostPath(), "index.db"))
		return err
	}
	defer func() {
		oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
		syncIndex = storage.SyncIndex
	}()
	l := openVolumeWith(t, c, nfsDefault)
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
	made := len(cuts)
	closeTrimVolume(t, l)
	return id, cuts[:made]
}

type watchedDisk struct {
	oldspace.FS
	look func()
}

func (f watchedDisk) Rename(ctx context.Context, from, to string) error {
	f.look()
	err := f.FS.Rename(ctx, from, to)
	f.look()
	return err
}

func (f watchedDisk) SyncDir(ctx context.Context, name string) error {
	err := f.FS.SyncDir(ctx, name)
	f.look()
	return err
}

// The power goes at each change of a start, and takes the directories of all objects and each byte of the index
// that was not synced: the index is then an earlier one. The journal has lost its end as well. That is the
// disk of the fourth row of TestReviewQuestionSixNeedsTheSyncsOfTheReplay, and a cut after LAST does not
// leave it: the evidence stays. A cut before LAST does, as the spec says.
func TestAPowerCutAfterLASTLeavesTheIndex(t *testing.T) {
	for _, key := range []bool{false, true} {
		c := removingVolume(t)
		c.RemoveOldWorkspaces = key
		c, older, index := volumeWithOlderJournal(t, c)
		id, cuts := changesOf(t, c)
		whole := filepath.Join(t.TempDir(), "source")
		if err := errors.Join(os.Rename(sourcePath(c), whole), os.RemoveAll(workspacesDir(c))); err != nil {
			t.Fatal(err)
		}
		c.RemoveOldWorkspaces = true // it can be set later
		stayed, went := 0, 0
		for i, cut := range cuts {
			copyOf(t, cut.dir, workspacesDir(c))
			copyOf(t, older, sourcePath(c))
			data := filepath.Join(workspacesDir(c), id, "data")
			if present(filepath.Join(data, "index.db")) {
				if cut.index == nil {
					cut.index = index
				}
				if err := os.WriteFile(filepath.Join(data, "index.db"), cut.index, 0o600); err != nil {
					t.Fatal(err)
				}
				dropFileObjects(t, data)
			}
			closeTrimVolume(t, swept(t, c))
			closeTrimVolume(t, swept(t, c)) // after a clean stop what a kill left may go
			stays := id != "" && slices.Contains(workspacesOf(t, c), id)
			t.Logf("key %v, cut %d: marker %q, LAST %v, stays %v", key, i, cut.marker, cut.last, stays)
			switch {
			case stays:
				stayed++
			case cut.last || cut.marker == oldspace.Marker:
				t.Errorf("cut %d, with LAST %v and the marker %q: the evidence went", i, cut.last, cut.marker)
			default:
				went++
			}
			if err := errors.Join(os.RemoveAll(workspacesDir(c)), os.RemoveAll(sourcePath(c))); err != nil {
				t.Fatal(err)
			}
		}
		if stayed < 3 || went < 3 {
			t.Fatalf("%d stayed, %d went: the cuts were not on both sides of LAST", stayed, went)
		}
	}
}

func copyOf(t *testing.T, from, to string) {
	t.Helper()
	if out, err := exec.Command("cp", "-a", from, to).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// A disk that refuses the sync of the index: the volume serves, LAST stays as it was, nothing is removed, and the
// workspace has no marker that says too little of it.
func TestAStartWhoseIndexIsNotDurable(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 2)
	last := currentOf(l)
	closeTrimVolume(t, l)
	pointer, err := os.ReadFile(filepath.Join(workspacesDir(c), oldspace.Pointer))
	if err != nil {
		t.Fatal(err)
	}
	syncIndex = func(context.Context, storage.Filesystem) error { return syscall.EIO }
	defer func() { syncIndex = storage.SyncIndex }()
	l = swept(t, c)
	id := currentOf(l)
	checkTailFiles(t, l, 2)
	now, err := os.ReadFile(filepath.Join(workspacesDir(c), oldspace.Pointer))
	if err != nil || string(now) != string(pointer) {
		t.Fatalf("LAST changed: %s, %v", now, err)
	}
	if have := markerOf(t, c, id); have != "" {
		t.Fatalf("it has the marker %q", have)
	}
	wantWorkspaces(t, c, last, id)
	closeTrimVolume(t, l)
	if have := markerOf(t, c, id); have != "" {
		t.Fatalf("after a stop that could not sync it either it has the marker %q", have)
	}
	syncIndex = storage.SyncIndex
	closeTrimVolume(t, swept(t, c))
	if !slices.Contains(workspacesOf(t, c), id) {
		t.Fatal("it went")
	}
}
