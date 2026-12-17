package nfsfront

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Rule (observer, from finding NFS11-F1): a volume that acknowledged writes
// must always open again with the same settings. Running out of any budget
// may refuse new growth, never a restart. NFS11-F1 (every applied operation
// wrote a full progress image until Apply.MaxProgressBytes ran out after
// about 500 small writes, at the write and again at the replay) is fixed by
// storage step S4a A2: applying an effect publishes no image.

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

// progressImages counts the catalog images in the progress roots of all
// workspaces of the volume at dir.
func progressImages(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	for _, ws := range entries(t, filepath.Join(dir, "workspaces")) {
		for _, name := range entries(t, filepath.Join(dir, "workspaces", ws, "progress")) {
			if strings.HasPrefix(name, "image-") {
				n++
			}
		}
	}
	return n
}

// After S4a the small writes no longer run out; the logical budget is then
// exhausted on purpose, so the test always restarts an exhausted volume.
func TestExhaustedVolumeReopens(t *testing.T) {
	b := nfsbudget.Default()
	r := newRigBudget(t, b)
	acked := exhaustSmallWrites(t, r, 2000)
	// Storage step S4a acceptance: applying writes publishes no image.
	if n := progressImages(t, r.dir); n != 0 {
		t.Fatalf("progress roots hold %d images after %d acknowledged writes, want 0", n, acked)
	}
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

// TestNFS11F1Evidence records that NFS11-F1 is fixed (storage step S4a A2):
// 2,000 one-byte writes are all acknowledged, the progress roots hold no
// image, the journal verifies to its end, and the volume reopens with the
// same settings into one new workspace. The reopen may append its own
// service frames (pins, releases) to the source journal, but never loses a
// frame of it. It takes about a minute, so it runs only on request:
// HFS_NFS11_F1_EVIDENCE=1 go test ./internal/nfsfront -run F1Evidence -v
func TestNFS11F1Evidence(t *testing.T) {
	if os.Getenv("HFS_NFS11_F1_EVIDENCE") == "" {
		t.Skip("evidence run for finding NFS11-F1 (about a minute); set HFS_NFS11_F1_EVIDENCE=1")
	}
	b := nfsbudget.Default()
	r := newRigBudget(t, b)
	start := time.Now()
	acked := exhaustSmallWrites(t, r, 2000)
	t.Logf("acknowledged one-byte writes: %d of 2000 in %v", acked, time.Since(start).Round(time.Millisecond))
	if acked != 2000 {
		t.Fatalf("NOSPC after %d small writes: NFS11-F1 is back", acked)
	}
	images := progressImages(t, r.dir)
	t.Logf("progress images after %d writes: %d", acked, images)
	if images != 0 {
		t.Fatalf("progress roots hold %d images", images)
	}
	r.stop()
	source := filepath.Join(r.dir, "source")
	before := treeDigest(t, source)
	commits, frames := verifyJournal(t, r.dir, b)
	t.Logf("journal verified to its end: %d frames, %d commits; source digest %x", frames, commits, before)
	if commits < acked+1 { // the CREATE commits too
		t.Fatalf("journal holds %d commits for %d acknowledged writes", commits, acked)
	}
	workspaces := entries(t, filepath.Join(r.dir, "workspaces"))
	start = time.Now()
	v, err := nfsdev.OpenWithBudget(context.Background(), r.dir, b)
	if err != nil {
		t.Fatalf("reopen with the same settings: %v", err)
	}
	t.Logf("reopen with the same settings: ok in %v", time.Since(start).Round(time.Millisecond))
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	if after := treeDigest(t, source); after == before {
		t.Log("source journal unchanged by the reopen")
	} else {
		// The reopen's own frames (pins, releases) may append; the old
		// prefix must still verify.
		c2, f2 := verifyJournal(t, r.dir, b)
		t.Logf("reopen appended to the journal: %d -> %d frames, %d -> %d commits", frames, f2, commits, c2)
		if f2 < frames || c2 < commits {
			t.Fatal("the reopen lost journal frames")
		}
	}
	if got := entries(t, filepath.Join(r.dir, "workspaces")); len(got) != len(workspaces)+1 {
		t.Fatalf("reopen did not use one new workspace: %v -> %v", workspaces, got)
	}
	if n := progressImages(t, r.dir); n != 0 {
		t.Fatalf("progress roots hold %d images after the reopen", n)
	}
	t.Log("NFS11-F1 fixed: all 2000 writes acknowledged, no progress image, journal verified, reopen ok")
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
