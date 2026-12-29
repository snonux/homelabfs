package normalnode

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// holdStage answers a whole request without a connection, a limit of time and the
// staging slot.
func (t *catchUpTransport) holdStage(ctx context.Context, req record.StageRequest) []receiver.StageChunk {
	one := fromRecordRequest(req)
	if !validStageRequest(one) {
		return nil
	}
	var out []receiver.StageChunk
	for one.Count = 1; len(out) < int(req.Count); one.Index++ {
		out = append(out, t.holdPiece(ctx, one, func() bool { return true }))
	}
	return out
}

// largeBaseline makes the baseline of w's checkpoint several chunks long, with its claim
// artifacts, and writes both to a new disk. It returns the manifest, the files of its
// artifacts by name and a function that names a file.
func largeBaseline(t *testing.T, seed uint64) (segment.Backend, record.Hash, []byte, map[string][]byte, func(record.ArtifactRef) string) {
	t.Helper()
	w := newCoveredWorld(t, seed)
	m, raw, err := closurestore.ReadCurrent(t.Context(), w.disk, w.authority.Cluster, w.authority.Closure)
	if err != nil {
		t.Fatal(err)
	}
	b, err := baseline.Decode(m, raw)
	if err != nil || !b.Ranged() {
		t.Fatal("need a baseline with claim artifacts", err)
	}
	const size = 9 << 20
	s := &b.Snapshot
	if len(s.Data) == 0 {
		t.Fatal("no file in the baseline")
	}
	p := &s.Image.Payloads[0]
	s.Data[0] = append(s.Data[0], make([]byte, size-len(s.Data[0]))...)
	p.Size, p.SHA256 = size, storage.PayloadDigest(s.Data[0])
	for i := range s.Image.Objects {
		if o := &s.Image.Objects[i]; o.Descriptor.Object == p.Object {
			o.Attr.Size = size
		}
	}
	data, sections, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	name := m.Baseline.Name
	m.Baseline = closurestore.Reference(data)
	m.Baseline.Name = name
	m.Catalog, m.Payload, m.Ledgers = sections.Catalog, sections.Payload, sections.Ledgers
	manifest, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{name: data}
	for _, r := range b.Ranges {
		claims, err := readDiskFile(t.Context(), w.disk, storeFile(w.authority, "artifact", r.Artifact.SHA256), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		files[r.Artifact.Name] = claims
	}
	disk := newStoreDisk(t, vfs.Config{})
	for name, data := range files {
		if err := vfs.PublishFile(t.Context(), disk, "tmp", "artifact-"+name, data, func(string) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	return disk, d, manifest, files, func(a record.ArtifactRef) string { return "artifact-" + a.Name }
}

// What is served from the files is what the holder that read and checked everything
// serves, in each order, with claim artifacts that only a baseline of several chunks
// names, and when a request may read only one chunk.
func TestStageFilesServeWhatTheWholeHolderServes(t *testing.T) {
	disk, d, manifest, files, path := largeBaseline(t, 4560)
	whole, err := receiver.NewStageHolder(manifest, files)
	if err != nil {
		t.Fatal(err)
	}
	var asks []receiver.StageRequest
	for name := range files {
		for _, part := range []receiver.StagePart{receiver.PartTable, receiver.PartChunk} {
			for _, i := range []uint64{0, 1, 2, 3, 1 << 42, ^uint64(0)} {
				asks = append(asks, receiver.StageRequest{Checkpoint: d, Part: part, Artifact: name, Index: i, Count: 1})
			}
		}
	}
	asks = append(asks, receiver.StageRequest{Checkpoint: d, Part: receiver.PartManifest, Count: 1}, receiver.StageRequest{Checkpoint: d, Part: receiver.PartManifest, Index: 1, Count: 1},
		receiver.StageRequest{Checkpoint: d, Part: receiver.PartManifest, Artifact: "x", Count: 1}, receiver.StageRequest{Checkpoint: d, Part: 9, Count: 1},
		receiver.StageRequest{Checkpoint: record.Hash{1}, Part: receiver.PartManifest, Count: 1}, receiver.StageRequest{Checkpoint: d, Part: receiver.PartChunk, Artifact: "none", Count: 1})
	for name, more := range map[string]bool{"at once": true, "one read each time": false} {
		for _, first := range asks {
			if first.Index != 0 {
				continue
			}
			h, err := receiver.NewStageFiles(disk, d, manifest, path)
			if err != nil {
				t.Fatal(err)
			}
			samePiece(t, name, whole, h, first, more)
			for _, req := range asks {
				if first == asks[0] || req == asks[0] {
					samePiece(t, name, whole, h, req, more)
				}
			}
		}
	}
}

func samePiece(t *testing.T, name string, whole *receiver.StageHolder, h *receiver.StageFiles, req receiver.StageRequest, more bool) {
	t.Helper()
	want, err := whole.Fetch(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.Piece(t.Context(), req, func() bool { return more })
	for tries := 0; got.Code == receiver.StageBusy && !more && tries < 3; tries++ {
		got, err = h.Piece(t.Context(), req, func() bool { return false })
	}
	if err != nil || got.Code != want[0].Code || got.Index != req.Index || !bytes.Equal(got.Data, want[0].Data) || got.Code == receiver.StageOK && got.Length != want[0].Length {
		t.Fatalf("%s: part %d of %q, chunk %d: code %d, length %d, %d bytes, %v; want code %d, length %d", name, req.Part, req.Artifact, req.Index, got.Code, got.Length, len(got.Data), err, want[0].Code, want[0].Length)
	}
}

// Each byte of each file is what it should be, or what depends on it is not served.
func TestStageFilesNeverServeAChangedByte(t *testing.T) {
	disk, d, manifest, files, path := largeBaseline(t, 4561)
	for name, data := range files {
		for _, at := range []int{0, len(data) / 2, len(data) - 1} {
			bad := &changedByte{Backend: disk, name: "artifact-" + name, at: int64(at)}
			h, err := receiver.NewStageFiles(bad, d, manifest, path)
			if err != nil {
				t.Fatal(err)
			}
			for other, right := range files {
				for i := 0; i*(4<<20) < len(right); i++ {
					c, err := h.Piece(t.Context(), receiver.StageRequest{Checkpoint: d, Part: receiver.PartChunk, Artifact: other, Index: uint64(i), Count: 1}, func() bool { return true })
					want := right[i<<22 : min(len(right), (i+1)<<22)]
					if c.Code == receiver.StageOK && !bytes.Equal(c.Data, want) || c.Code != receiver.StageOK && err == nil {
						t.Fatalf("byte %d of %q changed; chunk %d of %q: code %d, %v", at, name, i, other, c.Code, err)
					}
					if other == name && c.Code == receiver.StageOK {
						t.Fatalf("byte %d of %q changed and chunk %d is served without a right table", at, name, i)
					}
				}
			}
		}
	}
	other := bytes.Clone(manifest)
	other[len(other)/2] ^= 1
	if _, err := receiver.NewStageFiles(disk, d, other, path); err == nil {
		t.Fatal("took a changed manifest")
	}
}

// A shelf keeps two checkpoints, those asked for last, and nothing after the idle time.
func TestStageShelfIsBounded(t *testing.T) {
	disk, d, manifest, files, path := largeBaseline(t, 4562)
	tr := &catchUpTransport{ctx: t.Context(), staging: make(chan struct{}, 1)}
	add := func(a byte) {
		h, err := receiver.NewStageFiles(disk, d, manifest, path)
		if err != nil {
			t.Fatal(err)
		}
		tr.shelf.add(&heldStage{authority: record.Hash{a}, files: h})
	}
	add(1)
	add(2)
	tr.shelf.find(record.Hash{1}, d)
	add(3)
	for a, want := range map[byte]bool{1: true, 2: false, 3: true, 4: false} {
		if got := tr.shelf.find(record.Hash{a}, d) != nil; got != want {
			t.Fatalf("checkpoint of authority %d is kept: %v", a, got)
		}
	}
	if len(files) < 2 || len(tr.shelf.held) != maxShelf {
		t.Fatalf("%d files, %d checkpoints", len(files), len(tr.shelf.held))
	}
	kept := func() int { tr.staging <- struct{}{}; defer func() { <-tr.staging }(); return len(tr.shelf.held) }
	tr.staging <- struct{}{}
	tr.keepShelf(20 * time.Millisecond)
	<-tr.staging
	for end := time.Now().Add(10 * time.Second); kept() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the shelf keeps checkpoints that nobody asks for")
		}
	}
}

// Damage is reported once and its end once, though the checkpoint left the shelf meanwhile,
// and the end only when all of it is served again.
func TestStageDamageOutlivesTheShelf(t *testing.T) {
	var told []error
	tr := &catchUpTransport{report: func(_ string, _ record.UUID, err error) { told = append(told, err) }}
	bad := errors.New("damaged")
	one, two := receiver.StageRequest{Checkpoint: record.Hash{1}, Artifact: "a"}, receiver.StageRequest{Checkpoint: record.Hash{1}, Artifact: "b"}
	tr.tellDamage(one, true, nil)
	tr.tellDamage(one, false, bad)
	tr.tellDamage(one, false, bad)
	tr.tellDamage(two, false, bad)
	tr.shelf.held = nil
	tr.tellDamage(two, true, nil)
	if len(told) != 2 {
		t.Fatalf("one of two mended: %v", told)
	}
	one.Checkpoint = record.Hash{2} // CURRENT moved, and names the same artifact
	tr.tellDamage(one, true, nil)
	if len(told) != 3 || told[2] != nil {
		t.Fatal(told)
	}
}

// A digest that is not here displaces no checkpoint of the shelf and adds none.
func TestUnknownStageRequestKeepsTheShelf(t *testing.T) {
	b := newBigHolderNet(t)
	b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.chunk(t, 0)
	right := b.d
	for i := range byte(4) {
		b.d = record.Hash{0xee, i}
		if c := b.fetch(t, receiver.PartManifest, 0, 1)[0]; c.Code != receiver.StageNotHeld {
			t.Fatalf("unknown checkpoint: code %d", c.Code)
		}
	}
	a := b.tr[roleA]
	a.staging <- struct{}{}
	defer func() { <-a.staging }()
	if len(a.shelf.held) != 1 || a.shelf.held[0].files.Checkpoint() != right {
		t.Fatalf("%d checkpoints", len(a.shelf.held))
	}
}

// changedByte changes one byte of one file for every reader.
type changedByte struct {
	segment.Backend
	name string
	at   int64
}

type changedByteFile struct {
	vfs.File
	vfs.Statter
	at int64
}

func (d *changedByte) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Backend.Open(ctx, name, flags, mode)
	if err != nil || name != d.name {
		return f, err
	}
	return changedByteFile{f, f.(vfs.Statter), d.at}, nil
}

func (f changedByteFile) ReadAt(ctx context.Context, b []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(ctx, b, off)
	if f.at >= off && f.at < off+int64(n) {
		b[f.at-off] ^= 1
	}
	return n, err
}
