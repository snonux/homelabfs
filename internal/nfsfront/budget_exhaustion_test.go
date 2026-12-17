package nfsfront

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Rule (observer, from finding NFS11-F1): a volume that acknowledged writes
// must always open again with the same settings. Running out of any budget
// may refuse new growth, never a restart.
const knownF1 = "known failure NFS11-F1 (m55/S4): every applied operation writes a full progress image, " +
	"Apply.MaxProgressBytes runs out after about 500 small writes, and the replay at reopen runs out " +
	"the same way; storage step S4 removes the progress images, then drop this skip"

const knownF3 = "known failure NFS11-F3: REMOVE leaves an unpinned orphan that keeps its size " +
	"(D45-1); the NFS path has no reclaim, so freed files never return budget, not even after a restart"

// exhaustSmallWrites writes byte i at offset i of a new file "small" until
// the service answers NOSPC or limit writes were acknowledged. It returns the
// number of acknowledged writes; any other error fails the test.
func exhaustSmallWrites(t *testing.T, r *rig, limit int) int {
	t.Helper()
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "small", 0, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE small", st)
	}
	for i := range limit {
		switch st, _, _, _ := c.write(fh, uint64(i), []byte{byte(i)}, 2); st {
		case nfs3OK:
		case nfs3ErrNoSpc:
			return i
		default:
			t.Fatalf("WRITE %d: %d", i, st)
		}
	}
	return limit
}

func checkSmall(t *testing.T, c *client, root []byte, acked int) {
	t.Helper()
	st, fh := c.lookup(root, "small")
	if st != nfs3OK {
		t.Fatal("LOOKUP small", st)
	}
	for off := 0; off < acked; off += 4096 {
		n := min(4096, acked-off)
		st, data, _ := c.read(fh, uint64(off), uint32(n))
		if st != nfs3OK || len(data) != n {
			t.Fatalf("READ small at %d: %d, %d bytes", off, st, len(data))
		}
		for i, b := range data {
			if b != byte(off+i) {
				t.Fatalf("acknowledged byte %d lost: %x", off+i, b)
			}
		}
	}
}

// After S4 the small writes may no longer run out; the logical budget is then
// exhausted on purpose, so the test always restarts an exhausted volume.
func TestExhaustedVolumeReopens(t *testing.T) {
	t.Skip(knownF1)
	b := nfsbudget.Default()
	r := newRigBudget(t, b)
	acked := exhaustSmallWrites(t, r, 2000)
	c := r.dial()
	root := c.mnt("/")
	if acked == 2000 {
		if st, _ := writeEnd(t, c, root, "fill", uint64(b.LogicalBytes)-uint64(acked)); st != nfs3OK {
			t.Fatal("fill to the budget", st)
		}
		if st, _ := writeEnd(t, c, root, "over", 1); st != nfs3ErrNoSpc {
			t.Fatal("growth past the budget", st)
		}
	}
	r.stop()
	if v, err := nfsdev.OpenWithBudget(context.Background(), r.dir, b); err != nil {
		t.Fatalf("a volume with %d acknowledged writes does not reopen with the same settings: %v", acked, err)
	} else if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	r.start()
	c = r.dial()
	root = c.mnt("/")
	checkSmall(t, c, root, acked)
	if st := c.dirop(procRemove, root, "small"); st != nfs3OK {
		t.Fatal("REMOVE after reopen", st)
	}
	// Whether the removal returns budget is TestRemoveReleasesBudget (F3).
}

func TestRemoveReleasesBudget(t *testing.T) {
	t.Skip(knownF3)
	r := newRig(t, nil) // 4 MiB dev budget
	c := r.dial()
	root := c.mnt("/")
	if st, _ := writeEnd(t, c, root, "a", 3<<20); st != nfs3OK {
		t.Fatal("3 MiB file", st)
	}
	if st := c.dirop(procRemove, root, "a"); st != nfs3OK {
		t.Fatal("REMOVE", st)
	}
	if st, _ := writeEnd(t, c, root, "b", 3<<20); st != nfs3OK {
		t.Fatalf("3 MiB after removing 3 MiB: %d", st)
	}
}

// TestNFS11F1Evidence records what NFS11-F1 leaves behind: the volume is
// preserved and its journal intact, so it is "not openable", not "lost". It
// takes about 3 minutes and asserts today's failure, so it runs only on
// request: HFS_NFS11_F1_EVIDENCE=1 go test ./internal/nfsfront -run F1Evidence -v
func TestNFS11F1Evidence(t *testing.T) {
	if os.Getenv("HFS_NFS11_F1_EVIDENCE") == "" {
		t.Skip("evidence run for finding NFS11-F1 (about 3 minutes); set HFS_NFS11_F1_EVIDENCE=1")
	}
	b := nfsbudget.Default()
	r := newRigBudget(t, b)
	acked := exhaustSmallWrites(t, r, 2000)
	t.Logf("acknowledged writes before NOSPC: %d", acked)
	r.stop()
	source := filepath.Join(r.dir, "source")
	before := treeDigest(t, source)
	commits, frames := verifyJournal(t, r.dir, b)
	t.Logf("journal verified to its end: %d frames, %d commits; source digest %x", frames, commits, before)
	if commits < acked+1 { // the CREATE commits too
		t.Fatalf("journal holds %d commits for %d acknowledged writes", commits, acked)
	}
	workspaces := entries(t, filepath.Join(r.dir, "workspaces"))
	v, err := nfsdev.OpenWithBudget(context.Background(), r.dir, b)
	if err == nil {
		_ = v.Close()
		t.Fatal("the volume reopened: NFS11-F1 is fixed, remove the skip in TestExhaustedVolumeReopens")
	}
	t.Logf("reopen with the same settings: %v", err)
	if !errors.Is(err, fsapi.NoSpace) && !strings.Contains(err.Error(), "NO_SPACE") {
		t.Fatalf("reopen failed for another reason: %v", err)
	}
	if after := treeDigest(t, source); after != before {
		t.Fatal("the failed reopen changed the source journal")
	}
	if c2, f2 := verifyJournal(t, r.dir, b); c2 != commits || f2 != frames {
		t.Fatal("journal changed after the failed reopen")
	}
	if got := entries(t, filepath.Join(r.dir, "workspaces")); len(got) != len(workspaces)+1 {
		t.Fatalf("failed workspace not preserved: %v -> %v", workspaces, got)
	}
	t.Log("source journal unchanged and fully verified; the failed workspace is kept for inspection")
	// r.vol is nil after stop; the rig's cleanup has nothing more to close.
}

func treeDigest(t *testing.T, root string) [32]byte {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, _ = fmt.Fprintf(h, "%s\x00", strings.TrimPrefix(p, root))
		_, err = io.Copy(h, f)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range des {
		names = append(names, d.Name())
	}
	sort.Strings(names)
	return names
}

// verifyJournal reads the volume's owner stream from its first frame to its
// end through the segment reader, which checks every frame, and counts the
// commits.
func verifyJournal(t *testing.T, dir string, b nfsbudget.Budget) (commits, frames int) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "volume.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ IDs []string }
	if err := json.Unmarshal(raw, &m); err != nil || len(m.IDs) < 3 {
		t.Fatal("manifest", err)
	}
	var ids [3]fsapi.UUID
	for i := range ids {
		if ids[i], err = fsapi.ParseUUID(m.IDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	src, err := vfs.NewOS(context.Background(), filepath.Join(dir, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	stream := segment.Stream{Volume: ids[0], Generation: ids[1], Configuration: ids[2], Epoch: 1, Kind: 1}
	limits := segment.Limits{Segments: int(b.JournalBytes() / nfsbudget.SegmentBytes), Bytes: b.JournalBytes()}
	first := fsapi.Position{Volume: ids[0], Generation: ids[1], Configuration: ids[2], Epoch: 1, Sequence: 1}
	rd, err := segment.OpenReader(context.Background(), src, stream, segment.RecoveryOptions{Limits: limits}, first)
	if err != nil {
		t.Fatal("open journal", err)
	}
	defer rd.Close()
	for {
		e, err := rd.Next(context.Background())
		if err == io.EOF {
			return commits, frames
		}
		if err != nil {
			t.Fatalf("journal frame %d: %v", frames+1, err)
		}
		frames++
		if _, ok := e.Record.Payload.(record.Commit); ok {
			commits++
		}
	}
}
