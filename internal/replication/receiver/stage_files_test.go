package receiver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// failingOpen fails while fail is set, and counts.
type failingOpen struct {
	segment.Backend
	fail  bool
	opens int
}

func (d *failingOpen) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if d.opens++; d.fail {
		return nil, errors.New("injected")
	}
	return d.Backend.Open(ctx, name, flags, mode)
}

func scanFixture(t *testing.T) (*StageFiles, *failingOpen, record.ArtifactRef) {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{7, 1, 9}, 3<<20)
	if err := vfs.PublishFile(t.Context(), sim, "tmp", "a", data, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	table := chunkTable(data, stagePiece)
	a := record.ArtifactRef{Name: "a", Length: uint64(len(data)), SHA256: sha256.Sum256(data), ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(table)}
	disk := &failingOpen{Backend: sim}
	return &StageFiles{b: disk, path: func(record.ArtifactRef) string { return "a" }, refs: map[string]record.ArtifactRef{"a": a}, scans: map[string]*tableScan{}}, disk, a
}

// A scan whose disk fails is not tried again at once, and then goes on where it failed.
func TestStageScanAfterAFailedRead(t *testing.T) {
	h, disk, a := scanFixture(t)
	one := func() bool { return false }
	req := StageRequest{Part: PartTable, Artifact: "a", Count: 1}
	if c, err := h.Piece(t.Context(), req, one); err != nil || c.Code != StageBusy || c.Length != 3*sha256.Size {
		t.Fatal(c, err)
	}
	disk.fail = true
	for range 3 {
		if c, err := h.Piece(t.Context(), req, one); err == nil || c.Code != StageNotHeld {
			t.Fatal(c, err)
		}
	}
	if disk.opens != 2 {
		t.Fatalf("the file was opened %d times", disk.opens)
	}
	disk.fail = false
	h.scans["a"].failed = time.Now().Add(-scanRetry)
	c, err := h.Piece(t.Context(), req, func() bool { return true })
	if err != nil || c.Code != StageOK || !validTable(a, c.Data) || disk.opens != 4 {
		t.Fatal(c.Code, err, disk.opens)
	}
}

// A table that does not match in the end is dropped, and the scan starts again later.
func TestStageScanOfAnotherFile(t *testing.T) {
	h, disk, a := scanFixture(t)
	right := a
	a.ChunkRoot[0] ^= 1
	h.refs["a"] = a
	req := StageRequest{Part: PartTable, Artifact: "a", Count: 1}
	for range 2 {
		if c, err := h.Piece(t.Context(), req, func() bool { return true }); !errors.Is(err, segment.ErrCorrupt) || c.Code != StageNotHeld || len(c.Data) != 0 {
			t.Fatal(c, err)
		}
	}
	h.refs["a"] = right
	h.scans["a"].failed = time.Now().Add(-scanRetry)
	if c, err := h.Piece(t.Context(), req, func() bool { return true }); err != nil || c.Code != StageOK || disk.opens != 6 {
		t.Fatal(c.Code, err, disk.opens)
	}
}

// Two checkpoints that name the same artifact share its scan, and one that names another
// content under the same name does not get it.
func TestStageScanIsSharedByReference(t *testing.T) {
	h, disk, a := scanFixture(t)
	one, all := func() bool { return false }, func() bool { return true }
	req := StageRequest{Part: PartTable, Artifact: "a", Count: 1}
	if h.Unfinished() {
		t.Fatal("no scan has begun")
	}
	if c, err := h.Piece(t.Context(), req, one); err != nil || c.Code != StageBusy || !h.Unfinished() {
		t.Fatal(c, err)
	}
	next := func(a record.ArtifactRef) *StageFiles {
		n := &StageFiles{b: disk, path: h.path, refs: map[string]record.ArtifactRef{"a": a}, scans: map[string]*tableScan{}}
		n.Share(h)
		return n
	}
	same := next(a)
	if c, err := same.Piece(t.Context(), req, all); err != nil || c.Code != StageOK || !validTable(a, c.Data) || disk.opens != 3 {
		t.Fatal(c.Code, err, disk.opens)
	}
	if c, err := h.Piece(t.Context(), req, one); err != nil || c.Code != StageOK || disk.opens != 3 || h.Unfinished() {
		t.Fatal(c.Code, err, disk.opens)
	}
	a.ChunkRoot[0] ^= 1
	if c, err := next(a).Piece(t.Context(), req, all); !errors.Is(err, segment.ErrCorrupt) || c.Code != StageNotHeld || disk.opens != 6 {
		t.Fatal(c.Code, err, disk.opens)
	}
}

// Every read behind the first asks for a turn, also that of the chunk behind the scan.
func TestStagePieceReadsOnceWithoutATurn(t *testing.T) {
	h, disk, _ := scanFixture(t)
	req := StageRequest{Part: PartChunk, Artifact: "a", Index: 1, Count: 1}
	for n := 1; ; n++ {
		c, err := h.Piece(t.Context(), req, func() bool { return false })
		if err != nil || disk.opens != n {
			t.Fatalf("request %d: %v, %d reads", n, err, disk.opens)
		}
		if c.Code == StageOK {
			if n != 4 {
				t.Fatalf("%d requests", n)
			}
			return
		}
	}
}
