package normalnode

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The two tests here are for two limits of the recovery (r15 slice 4d-4d) that no other test
// held: a mutant of each passed everything. A trimmed journal is not read as a whole one,
// and what another node's disk holds of a journal is read.

// copyTo puts A's own journal under its last authority on the disk of role, as the copy
// that a replica keeps of it (replica-v3). It returns A's directory and its frame files.
// The power world has no such copy by itself: there only B's RAM has A's frames.
func (w *powerWorld) copyTo(role int) (dir string, frames []string) {
	w.t.Helper()
	ctx := w.t.Context()
	dir = path.Dir(w.lastFrame())
	to, at := "replica-v3/"+strings.TrimPrefix(dir, "origin-v3/"), ""
	for _, part := range strings.Split(to, "/") {
		at = path.Join(at, part)
		if err := w.disks[role].Mkdir(ctx, at, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			w.t.Fatal(err)
		}
	}
	entries, err := readEntries(ctx, w.disks[roleA], dir)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name, "s") {
			continue
		}
		frames = append(frames, e.Name)
		raw := make([]byte, e.Info.Size)
		from, err := w.disks[roleA].Open(ctx, dir+"/"+e.Name, os.O_RDONLY, 0)
		if err != nil {
			w.t.Fatal(err)
		}
		if _, err := from.ReadAt(ctx, raw, 0); err != nil {
			w.t.Fatal(err)
		}
		copied, err := w.disks[role].Open(ctx, to+"/"+e.Name, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			w.t.Fatal(err)
		}
		if _, err := copied.WriteAt(ctx, raw, 0); err != nil {
			w.t.Fatal(err)
		}
		if err := errors.Join(copied.Sync(ctx), copied.Close(), from.Close()); err != nil {
			w.t.Fatal(err)
		}
	}
	return dir, frames
}

// The copy of A's journal on another node's disk is read. One that agrees with A's disk
// changes nothing. If A's disk lost the end of what it had synced, which its own journal
// cannot show, the copy names frames that A does not have: the recovery refuses, and the
// node has no authority. Without the copy it would go on over the shorter journal, and a
// transaction that was answered could be aborted.
func TestRecoverReadsTheCopyOnAnotherDisk(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		for _, lost := range []int{0, 1, 3} {
			t.Run(fmt.Sprintf("the copy of node %d, A lost %d frames", role, lost), func(t *testing.T) {
				w := newPowerWorld(t, 102, vfs.Lose)
				if !w.begin() || !w.work(1) {
					t.Fatal("dark")
				}
				w.cut(true)
				dir, frames := w.copyTo(role)
				if lost == 0 {
					w.finish()
					return
				}
				for _, name := range frames[len(frames)-lost:] {
					if err := w.disks[roleA].Unlink(t.Context(), dir+"/"+name); err != nil {
						t.Fatal(err)
					}
				}
				a := w.nodes[roleA].r
				err := a.Install(w.authority)
				if !errors.Is(err, fsapi.Stale) || !errors.Is(err, ErrEarlierData) || !strings.Contains(err.Error(), "a disk names it up to") || !errors.Is(a.Ready(), ErrNotReady) {
					t.Fatalf("over a journal that lost %d frames which a copy has: %v, ready %v", lost, err, a.Ready())
				}
			})
		}
	}
}

// A journal whose beginning was trimmed is not read for a recovery: the frames that are left
// are not handed on as if they were the whole history, and the disk counts as not read
// whole (sealedDisk.read), so the recovery waits.
func TestRecoverDoesNotReadATrimmedJournal(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	stream := deliveryStream(id(2))
	look := func() ([][]byte, string, error) {
		l := &diskLook{root: f.disk, node: stream.Origin, authorities: []record.NormalAuthority{deliveryAuthority()}}
		return l.frames(t.Context(), stream, gcLimits)
	}
	if frames, cut, err := look(); err != nil || cut != "" || len(frames) != 8 {
		t.Fatalf("before the trim: %d frames, %q, %v", len(frames), cut, err)
	}
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	frames, cut, err := look()
	if !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "was trimmed") || cut != "" || len(frames) != 0 {
		t.Fatalf("after the trim: %d frames, %q, %v", len(frames), cut, err)
	}
}
