package receiver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"math/rand/v2"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// memFiles serves files from memory; a test changes them between two requests.
type memFiles struct {
	segment.Backend
	files map[string][]byte
	fail  int // so many opens from now on fail
}

type memFile struct {
	vfs.File
	data []byte
}

func (d *memFiles) Open(_ context.Context, name string, _ int, _ fs.FileMode) (vfs.File, error) {
	if d.fail > 0 {
		d.fail--
		return nil, errors.New("injected")
	}
	data, ok := d.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return memFile{data: data}, nil
}

func (f memFile) Close() error { return nil }
func (f memFile) Stat(context.Context) (vfs.Info, error) {
	return vfs.Info{Size: int64(len(f.data))}, nil
}
func (f memFile) ReadAt(_ context.Context, b []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, nil
	}
	return copy(b, f.data[off:]), nil
}

func refOf(name string, data []byte) record.ArtifactRef {
	return record.ArtifactRef{Name: name, Length: uint64(len(data)), SHA256: sha256.Sum256(data), ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(chunkTable(data, stagePiece))}
}

// Files are replaced, damaged, shortened, removed and mended between the requests and in
// the middle of a scan, which goes on over whatever is there. An answer with data is right
// each time, against a plain model, and after the last mend everything is served.
func TestReviewTransferFilesThatChangeUnderAScan(t *testing.T) {
	random := rand.New(rand.NewPCG(47, 1))
	right := map[string][]byte{}
	for name, n := range map[string]int{"empty": 0, "one": 1, "chunk": 4 << 20, "more": 4<<20 + 1, "long": 13 << 20} {
		right[name] = make([]byte, n)
		_, _ = rand.NewChaCha8([32]byte{byte(n)}).Read(right[name])
	}
	names := []string{"empty", "one", "chunk", "more", "long"}
	ok, busy, not := 0, 0, 0
	for range 12 {
		disk := &memFiles{files: map[string][]byte{}}
		h := &StageFiles{b: disk, path: func(a record.ArtifactRef) string { return a.Name }, refs: map[string]record.ArtifactRef{}, scans: map[string]*tableScan{}}
		for name, data := range right {
			h.refs[name], disk.files[name] = refOf(name, data), data
		}
		ask := func(more bool) StageCode {
			name := names[random.IntN(len(names))]
			req := StageRequest{Part: StagePart(2 + random.IntN(2)), Artifact: name, Index: uint64(random.IntN(5)), Count: 1}
			c, err := h.Piece(t.Context(), req, func() bool { return more })
			whole := right[name]
			if req.Part == PartTable {
				whole = chunkTable(whole, stagePiece)
			}
			at := min(req.Index*stagePiece, uint64(len(whole)))
			want := whole[at:min(at+stagePiece, uint64(len(whole)))]
			if c.Code == StageOK && (!bytes.Equal(c.Data, want) || c.Length != uint64(len(whole)) || req.Index != 0 && len(want) == 0) {
				t.Fatalf("part %d of %q, chunk %d: %d wrong bytes", req.Part, name, req.Index, len(c.Data))
			}
			if c.Code != StageOK && len(c.Data) != 0 || c.Code == StageBusy && err != nil {
				t.Fatal(c.Code, len(c.Data), err)
			}
			if err == nil && c.Code == StageNotHeld && len(want) != 0 {
				t.Fatalf("part %d of %q, chunk %d is not held and nobody says why", req.Part, name, req.Index)
			}
			return c.Code
		}
		for range 100 {
			name := names[random.IntN(len(names))]
			data := bytes.Clone(right[name])
			switch random.IntN(12) {
			case 0:
				if len(data) > 0 {
					data[random.IntN(len(data))] ^= 1
				}
			case 1:
				data = data[:random.IntN(len(data)+1)]
			case 2:
				data = append(data, 0)
			case 3:
				disk.fail = 1
			case 4:
				data = nil
			}
			if disk.files[name] = data; data == nil {
				delete(disk.files, name)
			}
			switch ask(random.IntN(3) == 0) {
			case StageOK:
				ok++
			case StageBusy:
				busy++
			default:
				not++
			}
			for _, s := range h.scans { // the time of a retry comes
				s.failed = time.Time{}
			}
		}
		disk.fail = 0
		for name, data := range right {
			disk.files[name] = data
			for _, part := range []StagePart{PartTable, PartChunk} {
				// A scan that went over a changed file fails once and begins again.
				for try := 0; ; try++ {
					c, err := h.Piece(t.Context(), StageRequest{Part: part, Artifact: name, Count: 1}, func() bool { return true })
					if c.Code == StageOK {
						break
					}
					if try == 1 {
						t.Fatalf("mended %q: code %d, %v", name, c.Code, err)
					}
					h.scans[name].failed = time.Time{}
				}
			}
		}
	}
	if ok < 100 || busy < 20 || not < 100 {
		t.Fatalf("a weak run: %d, %d, %d", ok, busy, not)
	}
}

// The bytes that a scan keeps of a baseline (learn) are only those of a baseline that a
// receiver would take, and they go when the scan ends or fails.
func TestReviewTransferScanKeepsNoLargeBaseline(t *testing.T) {
	magic := func(n int) []byte {
		data := make([]byte, n)
		copy(data, "HFSNBASE")
		return data
	}
	if !baseline.IsBaseline(magic(4 << 20)) {
		t.Skip("another magic")
	}
	for name, tc := range map[string]struct {
		data []byte
		kept bool
	}{
		"at the bound":     {magic(maxStagePart), true},
		"beyond the bound": {magic(maxStagePart + 1), false},
		"opaque":           {make([]byte, 12<<20), false},
	} {
		disk := &memFiles{files: map[string][]byte{"b": tc.data}}
		a := refOf("b", tc.data)
		h := &StageFiles{b: disk, m: record.ClosureCheckpoint{Baseline: a}, path: func(a record.ArtifactRef) string { return a.Name }, refs: map[string]record.ArtifactRef{"b": a}, scans: map[string]*tableScan{}}
		req := StageRequest{Part: PartTable, Artifact: "b", Count: 1}
		for range 2 {
			if c, err := h.Piece(t.Context(), req, func() bool { return false }); c.Code != StageBusy || err != nil {
				t.Fatal(name, c.Code, err)
			}
		}
		if s := h.scans["b"]; (len(s.base) != 0) != tc.kept || len(s.base) > maxStagePart {
			t.Fatalf("%s: a scan keeps %d bytes", name, len(s.base))
		}
		if tc.kept { // a failed read drops them and the table
			disk.fail = 1
			if c, err := h.Piece(t.Context(), req, func() bool { return false }); c.Code != StageNotHeld || err == nil || len(h.scans["b"].base)+len(h.scans["b"].table) != 0 {
				t.Fatal(name, c.Code, err)
			}
			h.scans["b"].failed = time.Time{}
		}
		if c, err := h.Piece(t.Context(), req, func() bool { return true }); c.Code != StageOK || err != nil || h.scans["b"].base != nil {
			t.Fatal(name, c.Code, err)
		}
	}
}
