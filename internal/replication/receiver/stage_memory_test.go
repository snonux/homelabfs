package receiver

import (
	"context"
	"crypto/sha256"
	"io"
	"io/fs"
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// zeros is a disk on which every file is size zero bytes. It keeps the largest read.
type zeros struct {
	segment.Backend
	size    int64
	largest int
}

type zeroFile struct {
	vfs.File
	d *zeros
}

func (d *zeros) Open(context.Context, string, int, fs.FileMode) (vfs.File, error) {
	return zeroFile{d: d}, nil
}

func (f zeroFile) ReadAt(_ context.Context, b []byte, off int64) (int, error) {
	f.d.largest = max(f.d.largest, len(b))
	n := max(0, min(int64(len(b)), f.d.size-off))
	clear(b[:n])
	if n < int64(len(b)) {
		return int(n), io.EOF
	}
	return int(n), nil
}

func (f zeroFile) Stat(context.Context) (vfs.Info, error) {
	return vfs.Info{Size: f.d.size, Mode: 0o600}, nil
}

func (f zeroFile) Close() error { return nil }

// A checkpoint of 200 MiB in two files is checked, and a chunk of it served, with a few pieces of
// memory. Not parallel, since it counts what the process allocates.
func TestACheckpointIsCheckedAndServedInPieces(t *testing.T) {
	const size = 25 * int64(stagePiece)
	piece := make([]byte, stagePiece)
	sum, whole, table := sha256.Sum256(piece), sha256.New(), []byte(nil)
	for range size / int64(stagePiece) {
		whole.Write(piece)
		table = append(table, sum[:]...)
	}
	a := record.ArtifactRef{Name: "baseline", Length: uint64(size), SHA256: record.Hash(whole.Sum(nil)), ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(table)}
	other := a
	other.Name = "archive"
	m := record.ClosureCheckpoint{Baseline: a, Archive: []record.ArchiveRef{{Artifact: other}}}
	d := &zeros{size: size}
	path := func(a record.ArtifactRef) string { return a.Name }

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := CheckFiles(t.Context(), d, m, path); err != nil {
		t.Fatal(err)
	}
	h := &StageFiles{b: d, m: m, path: path, refs: map[string]record.ArtifactRef{a.Name: a, other.Name: other}, scans: map[string]*tableScan{}}
	for name := range h.refs {
		c, err := h.Piece(t.Context(), StageRequest{Part: PartChunk, Artifact: name, Index: 7, Count: 1}, func() bool { return true })
		if err != nil || c.Code != StageOK || uint64(len(c.Data)) != stagePiece {
			t.Fatal(c.Code, err)
		}
	}
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 10*stagePiece || uint64(d.largest) > stagePiece {
		t.Fatalf("%d MiB allocated, the largest read has %d bytes", got>>20, d.largest)
	}
	d.size--
	if err := CheckFiles(t.Context(), d, m, path); err == nil {
		t.Fatal("a short file passes")
	}
}
