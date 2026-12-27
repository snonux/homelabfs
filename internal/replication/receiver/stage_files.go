package receiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// StageFiles serves one closure checkpoint D from its files, as StageHolder does
// from memory. It checks what a request needs and not the whole checkpoint: the
// manifest hashes to D when it is made, an artifact's table to the ChunkRoot that
// the manifest names, and each chunk to its entry in that table every time it is
// read. So bytes that differ from what D names are never served, and a damaged
// file refuses only what depends on it.
//
// No file has the table. An artifact of one chunk needs none, because its table is
// its own hash. A longer one is read once more to make it (scan), 4 MiB at a time,
// which may take minutes: the caller limits how long one request may read, gets
// StageBusy, and the next request goes on where this one ended.
//
// In memory are the manifest, 32 bytes for each chunk, and during the scan of a
// baseline that names claim artifacts its bytes, at most 64 MiB. It is not safe for
// concurrent use, and a reply may share its memory.
type StageFiles struct {
	b        segment.Backend
	d        record.Hash
	m        record.ClosureCheckpoint
	manifest []byte
	path     func(record.ArtifactRef) string
	refs     map[string]record.ArtifactRef // those of the manifest, then the baseline's too
	listed   bool                          // the baseline was asked for the artifacts that it names
	listErr  error                         // it did not say, though its bytes are right
	scans    map[string]*tableScan
}

// tableScan is the table of one artifact, as far as it was read.
type tableScan struct {
	table []byte
	whole bool   // and it matches ChunkRoot
	base  []byte // the bytes so far of a baseline that names artifacts (learn)
	// err is why the scan failed. It counts for scanRetry: a scan is expensive and a
	// peer asks again soon, but a file may be mended.
	err    error
	failed time.Time
}

const scanRetry = time.Minute

// errStageTurn ends the work for one request, whose answer is StageBusy.
var errStageTurn = errors.New("receiver: the holder is still reading")

// NewStageFiles serves d, whose manifest must be manifest. path names the file of
// an artifact; the caller keeps the files or removes them, as it likes.
func NewStageFiles(b segment.Backend, d record.Hash, manifest []byte, path func(record.ArtifactRef) string) (*StageFiles, error) {
	m, err := record.DecodeClosureCheckpoint(manifest)
	if err != nil {
		return nil, err
	}
	if got, err := record.ClosureCheckpointDigest(m); err != nil || got != d {
		return nil, errors.Join(fmt.Errorf("receiver: the manifest is not that of checkpoint %x: %w", d, segment.ErrCorrupt), err)
	}
	refs, err := stageArtifacts(m)
	if err != nil {
		return nil, err
	}
	h := &StageFiles{b: b, d: d, m: m, manifest: manifest, path: path, refs: map[string]record.ArtifactRef{}, scans: map[string]*tableScan{}}
	if err := h.add(refs); err != nil {
		return nil, err
	}
	return h, nil
}

// Checkpoint is the digest D that h serves.
func (h *StageFiles) Checkpoint() record.Hash { return h.d }

// Predecessor is the digest that D names as its predecessor, or nil.
func (h *StageFiles) Predecessor() *record.Hash { return h.m.Predecessor }

func (h *StageFiles) add(refs []record.ArtifactRef) error {
	if _, err := stageBytes(0, refs); err != nil { // bounds the tables
		return err
	}
	for _, a := range refs {
		h.refs[a.Name] = a
	}
	return nil
}

// Piece answers for the chunk req.Index; req.Count does not matter. more says
// whether the caller lets it read on, and is asked between two reads of a scan.
// The error is why something that D names is not held, or that of ctx.
func (h *StageFiles) Piece(ctx context.Context, req StageRequest, more func() bool) (StageChunk, error) {
	c := StageChunk{Checkpoint: req.Checkpoint, Part: req.Part, Artifact: req.Artifact, Index: req.Index, Code: StageNotHeld}
	if req.Checkpoint != h.d {
		return c, nil
	}
	if req.Part == PartManifest {
		if req.Artifact == "" {
			cutPart(&c, h.manifest)
		}
		return c, nil
	}
	if req.Part != PartTable && req.Part != PartChunk {
		return c, nil
	}
	err := h.artifactPiece(ctx, &c, more)
	if errors.Is(err, errStageTurn) {
		c.Code, err = StageBusy, nil
	}
	return c, err
}

// cutPart puts the chunk c.Index of part into c, if part has it.
func cutPart(c *StageChunk, part []byte) {
	c.Length = uint64(len(part))
	if c.Index != 0 && c.Index >= (c.Length+stagePiece-1)/stagePiece {
		return
	}
	start := c.Index * stagePiece
	c.Code, c.Data = StageOK, part[start:min(start+stagePiece, c.Length)]
}

func (h *StageFiles) artifactPiece(ctx context.Context, c *StageChunk, more func() bool) error {
	a, ok := h.refs[c.Artifact]
	if !ok {
		if err := h.list(ctx, more); err != nil {
			return err
		}
		if a, ok = h.refs[c.Artifact]; !ok {
			return nil
		}
	}
	c.Length = a.Length
	if c.Part == PartTable {
		c.Length = chunkCount(a) * sha256.Size
	}
	table, err := h.table(ctx, a, more)
	if err != nil {
		return err
	}
	if c.Part == PartTable {
		cutPart(c, table)
		return nil
	}
	if c.Index != 0 && c.Index >= chunkCount(a) {
		return nil
	}
	data, err := h.chunk(ctx, a, table, c.Index)
	if err != nil {
		return err
	}
	c.Code, c.Data = StageOK, data
	return nil
}

// list learns the artifacts that only the baseline names (StageArtifacts). A scan
// of the baseline has done it on the way.
func (h *StageFiles) list(ctx context.Context, more func() bool) error {
	a := h.m.Baseline
	table, err := h.table(ctx, a, more)
	if err != nil || h.listed {
		return errors.Join(err, h.listErr)
	}
	data, err := h.chunk(ctx, a, table, 0) // it has only this one
	if err != nil {
		return err
	}
	h.learn(data)
	return h.listErr
}

// learn takes the artifacts that the baseline data names. The bytes are verified.
func (h *StageFiles) learn(data []byte) {
	h.listed = true
	if !baseline.IsBaseline(data) {
		return // an older one, which names none
	}
	refs, err := StageArtifacts(h.m, data)
	if err == nil {
		err = h.add(refs)
	}
	h.listErr = err
}

// table is the verified table of a.
func (h *StageFiles) table(ctx context.Context, a record.ArtifactRef, more func() bool) ([]byte, error) {
	s := h.scans[a.Name]
	if s == nil {
		s = &tableScan{}
		h.scans[a.Name] = s
	}
	if s.whole {
		return s.table, nil
	}
	if s.err != nil && time.Since(s.failed) < scanRetry {
		return nil, s.err
	}
	s.err = nil
	err := h.scan(ctx, a, s, more)
	switch {
	case err == nil:
		s.whole, s.base = true, nil
		return s.table, nil
	case ctx.Err() != nil || errors.Is(err, errStageTurn):
		return nil, err // the next request goes on
	case len(s.base) > 0 || uint64(len(s.table)) == chunkCount(a)*sha256.Size:
		*s = tableScan{} // a wrong table says nothing about where; a short baseline is not worth its room
	}
	s.err, s.failed = err, time.Now() // else the scan goes on at the chunk that did not read
	return nil, err
}

// scan reads a from where s ended.
func (h *StageFiles) scan(ctx context.Context, a record.ArtifactRef, s *tableScan, more func() bool) error {
	n := chunkCount(a)
	if n == 1 {
		s.table = append([]byte(nil), a.SHA256[:]...)
	}
	lists := n > 1 && a == h.m.Baseline && !h.listed
	var buf []byte
	for i := uint64(len(s.table) / sha256.Size); i < n; i++ {
		var err error
		if buf, err = h.read(ctx, a, i, buf); err != nil {
			return err
		}
		sum := sha256.Sum256(buf)
		s.table = append(s.table, sum[:]...)
		// A baseline over the bound names nothing that a receiver takes (discoverClaims).
		if lists && (len(s.base) > 0 || i == 0 && baseline.IsBaseline(buf) && a.Length <= maxStagePart) {
			s.base = append(s.base, buf...)
		}
		if i+1 < n && !more() {
			return errStageTurn
		}
	}
	if !validTable(a, s.table) {
		return fmt.Errorf("receiver: artifact %q does not match its chunk root: %w", a.Name, segment.ErrCorrupt)
	}
	if lists {
		h.learn(s.base)
	}
	return nil
}

// chunk reads chunk i of a and checks it. An empty artifact has one empty chunk.
func (h *StageFiles) chunk(ctx context.Context, a record.ArtifactRef, table []byte, i uint64) ([]byte, error) {
	data, err := h.read(ctx, a, i, nil)
	if err != nil {
		return nil, err
	}
	want := a.SHA256
	if a.Length != 0 {
		want = tableHash(table, i)
	}
	if sha256.Sum256(data) != want {
		return nil, fmt.Errorf("receiver: chunk %d of artifact %q does not match its hash: %w", i, a.Name, segment.ErrCorrupt)
	}
	return data, nil
}

// read reads chunk i of a, into buf if that has room. It opens the file each time,
// since a transfer may last long and the file may be mended or removed meanwhile.
func (h *StageFiles) read(ctx context.Context, a record.ArtifactRef, i uint64, buf []byte) (_ []byte, retErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := h.b.Open(ctx, h.path(a), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, fmt.Errorf("receiver requires descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if uint64(info.Size) != a.Length {
		return nil, fmt.Errorf("receiver: artifact %q has %d bytes and not %d: %w", a.Name, info.Size, a.Length, segment.ErrCorrupt)
	}
	n := chunkLength(a, i)
	if uint64(cap(buf)) < n {
		buf = make([]byte, n)
	}
	buf = buf[:n]
	if got, err := f.ReadAt(ctx, buf, int64(i*stagePiece)); got != len(buf) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	return buf, nil
}
