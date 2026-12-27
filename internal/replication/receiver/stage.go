package receiver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Chunked, resumable staging of one pinned closure checkpoint D (task RC21,
// docs/spec/Checkpoints.md E5). Every file of a stage is published the same
// way: written to tmp-<random> in its directory, synced, verified, renamed to
// its final name only when that name is absent, and the directory synced. A
// final name therefore exists only with verified, synced bytes; a present
// final file that no longer verifies is disk corruption (STAGING_BLOCKED).

// ErrStagingBlocked marks a stage whose present final file fails
// verification. The stage is preserved untouched and needs the operator.
var ErrStagingBlocked = errors.New("receiver: staging blocked")

// ErrNoHolder means no configured holder returned a verified part this
// round; staging stays STAGING and a later call resumes it.
// ErrResyncPending refuses Ingest into a copy whose authoritative RESYNC
// anchor belongs to an install whose root pointer is not yet published; the
// copy keeps its pre-install Through and checkpoint until then.
var ErrResyncPending = errors.New("receiver: resync install pending")

var ErrNoHolder = errors.New("receiver: no holder served the stage part")

// StagePart and StageCode are the Part and Code fields of the StageRequest /
// StageChunk control bodies (Normal-format.md "Staging control bodies").
type StagePart uint8

const (
	PartManifest StagePart = 1
	PartTable    StagePart = 2
	PartChunk    StagePart = 3
)

type StageCode uint16

const (
	StageOK      StageCode = 0
	StageNotHeld StageCode = 1
	StageBusy    StageCode = 2
)

// StageRequest asks a holder of D for Count consecutive 4 MiB pieces of one
// part, starting at Index. Artifact is empty for the manifest.
type StageRequest struct {
	Checkpoint record.Hash
	Part       StagePart
	Artifact   string
	Index      uint64
	Count      uint32
}

// StageChunk is one idempotent, stateless reply piece: Length is the whole
// part's length and Data is empty unless Code is StageOK.
type StageChunk struct {
	Checkpoint record.Hash
	Part       StagePart
	Artifact   string
	Index      uint64
	Length     uint64
	Code       StageCode
	Data       []byte
}

// StageSource is one holder that may serve pieces of D. Task 4m5 sends them as
// HFSNCTL kinds 32 and 33 on a bulk connection, where a StageChunk of here is cut
// further to fit a message.
type StageSource interface {
	Fetch(context.Context, StageRequest) ([]StageChunk, error)
}

const (
	stagePiece   = uint64(record.ClosureChunkSize)
	maxStagePart = 64 << 20 // assembled MANIFEST/TABLE bound
	maxStageReq  = 16
	intentName   = "INTENT"
	manifestName = "manifest"
	stagedName   = "STAGED"
	pointerName  = "ROOT"
)

var (
	intentMagic  = [8]byte{'H', 'F', 'S', 'N', 'S', 'T', 'G', 'I'}
	stagedMagic  = [8]byte{'H', 'F', 'S', 'N', 'S', 'T', 'G', 'D'}
	pointerMagic = [8]byte{'H', 'F', 'S', 'N', 'R', 'O', 'O', 'T'}
)

// GatedDirectory is the per-volume-history gated tree of r's stages,
// install roots and root pointer.
func GatedDirectory(cluster, volume, generation record.UUID) string {
	return fmt.Sprintf("%s/%s/%s/%s", gatedRoot, cluster, volume, generation)
}

// StageDirectory is the private stage root of checkpoint d.
func StageDirectory(cluster, volume, generation record.UUID, d record.Hash) string {
	return fmt.Sprintf("%s/%x", GatedDirectory(cluster, volume, generation), d)
}

// stageArtifacts lists every artifact the manifest names (the baseline and
// each archive artifact), once per name. Two different refs under one name
// are refused.
func stageArtifacts(m record.ClosureCheckpoint) ([]record.ArtifactRef, error) {
	out := []record.ArtifactRef{m.Baseline}
	seen := map[string]record.ArtifactRef{m.Baseline.Name: m.Baseline}
	for _, a := range m.Archive {
		if old, ok := seen[a.Artifact.Name]; ok {
			if old != a.Artifact {
				return nil, fmt.Errorf("receiver: artifact name %q names two artifacts", a.Artifact.Name)
			}
			continue
		}
		seen[a.Artifact.Name] = a.Artifact
		out = append(out, a.Artifact)
	}
	return out, nil
}

// chunkCount is the number of ChunkSize chunks of an artifact.
func chunkCount(a record.ArtifactRef) uint64 {
	return (a.Length + uint64(a.ChunkSize) - 1) / uint64(a.ChunkSize)
}

// chunkLength is the exact length of chunk i.
func chunkLength(a record.ArtifactRef, i uint64) uint64 {
	return min(uint64(a.ChunkSize), a.Length-i*uint64(a.ChunkSize))
}

func chunkName(i uint64) string { return fmt.Sprintf("%020d.chunk", i) }

// chunkTable is the concatenated chunk SHA-256 values of data.
func chunkTable(data []byte, size uint64) []byte {
	var table []byte
	for off := uint64(0); off < uint64(len(data)); off += size {
		sum := sha256.Sum256(data[off:min(off+size, uint64(len(data)))])
		table = append(table, sum[:]...)
	}
	return table
}

// StageHolder serves the pinned artifacts of one closure checkpoint D. Its
// replies are idempotent and keep no per-receiver state.
type StageHolder struct {
	d         record.Hash
	manifest  []byte
	artifacts map[string]holderArtifact
	previous  []byte // the manifest that D names as its predecessor, or nil
	previousD record.Hash
}

type holderArtifact struct{ data, table []byte }

// NewStageHolder checks every direct and indirect artifact against its
// length, SHA-256 and chunk root before serving anything.
func NewStageHolder(manifest []byte, artifacts map[string][]byte) (*StageHolder, error) {
	m, err := record.DecodeClosureCheckpoint(manifest)
	if err != nil {
		return nil, err
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		return nil, err
	}
	refs, err := StageArtifacts(m, artifacts[m.Baseline.Name])
	if err != nil {
		return nil, err
	}
	h := &StageHolder{d: d, manifest: bytes.Clone(manifest), artifacts: map[string]holderArtifact{}}
	for _, a := range refs {
		data := artifacts[a.Name]
		table := chunkTable(data, uint64(a.ChunkSize))
		if uint64(len(data)) != a.Length || sha256.Sum256(data) != a.SHA256 || sha256.Sum256(table) != a.ChunkRoot {
			return nil, fmt.Errorf("receiver: holder artifact %q does not match the manifest", a.Name)
		}
		h.artifacts[a.Name] = holderArtifact{data: bytes.Clone(data), table: table}
	}
	return h, nil
}

// Checkpoint is the digest D this holder serves.
func (h *StageHolder) Checkpoint() record.Hash { return h.d }

// KeepPredecessor adds the manifest that D names as its predecessor. A
// replica that missed that checkpoint needs it to verify D's first slot, and
// nothing else of it. Other bytes are refused.
func (h *StageHolder) KeepPredecessor(manifest []byte) error {
	m, err := record.DecodeClosureCheckpoint(h.manifest)
	if err != nil {
		return err
	}
	prev, err := record.DecodeClosureCheckpoint(manifest)
	if err != nil {
		return err
	}
	d, err := record.ClosureCheckpointDigest(prev)
	if err != nil {
		return err
	}
	if m.Predecessor == nil || *m.Predecessor != d {
		return fmt.Errorf("receiver: checkpoint %x does not name %x as its predecessor", h.d, d)
	}
	h.previous, h.previousD = bytes.Clone(manifest), d
	return nil
}

// Fetch returns one reply per requested piece; an unknown checkpoint,
// artifact or piece index is NOT_HELD.
func (h *StageHolder) Fetch(_ context.Context, req StageRequest) ([]StageChunk, error) {
	if req.Count < 1 || req.Count > maxStageReq {
		return nil, fmt.Errorf("receiver: stage request count %d", req.Count)
	}
	part, ok := h.part(req)
	out := make([]StageChunk, 0, req.Count)
	if req.Index > ^uint64(0)-uint64(req.Count-1) {
		return nil, fmt.Errorf("receiver: stage index overflows")
	}
	for k := range req.Count {
		i := req.Index + uint64(k)
		c := StageChunk{Checkpoint: req.Checkpoint, Part: req.Part, Artifact: req.Artifact, Index: i, Length: uint64(len(part)), Code: StageNotHeld}
		start := i * stagePiece
		if ok && (i == 0 || i <= ^uint64(0)/stagePiece && start < uint64(len(part))) {
			c.Code, c.Data = StageOK, bytes.Clone(part[min(start, uint64(len(part))):min(start+stagePiece, uint64(len(part)))])
		}
		out = append(out, c)
	}
	return out, nil
}

func (h *StageHolder) part(req StageRequest) ([]byte, bool) {
	if h.previous != nil && req.Checkpoint == h.previousD {
		return h.previous, req.Part == PartManifest && req.Artifact == ""
	}
	if req.Checkpoint != h.d {
		return nil, false
	}
	switch req.Part {
	case PartManifest:
		return h.manifest, req.Artifact == ""
	case PartTable, PartChunk:
		a, ok := h.artifacts[req.Artifact]
		if req.Part == PartTable {
			return a.table, ok
		}
		return a.data, ok
	}
	return nil, false
}

// encodeIntent is the INTENT file: magic, version, D, r's launch at intent,
// the exact BASELINE_REQUIRED policy frame, then SHA-256 of all before it
// (layout decided 2026-12-12 under the owner's delegation; the owner may
// override).
func encodeIntent(d record.Hash, launch record.Launch, policy []byte) []byte {
	b := append([]byte(nil), intentMagic[:]...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = append(b, d[:]...)
	b = append(b, launch.Node[:]...)
	b = append(b, launch.Incarnation[:]...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(policy)))
	b = append(b, policy...)
	sum := sha256.Sum256(b)
	return append(b, sum[:]...)
}

func decodeIntent(b []byte) (record.Hash, record.Launch, []byte, error) {
	var d record.Hash
	var l record.Launch
	const head = 8 + 4 + 4 + 32 + 16 + 16 + 4
	if len(b) < head+32 || !bytes.Equal(b[:8], intentMagic[:]) || binary.BigEndian.Uint32(b[8:]) != 1 || binary.BigEndian.Uint32(b[12:]) != 0 {
		return d, l, nil, fmt.Errorf("receiver: stage intent header: %w", ErrStagingBlocked)
	}
	if sum := sha256.Sum256(b[:len(b)-32]); !bytes.Equal(sum[:], b[len(b)-32:]) || uint64(binary.BigEndian.Uint32(b[head-4:])) != uint64(len(b)-head-32) {
		return d, l, nil, fmt.Errorf("receiver: stage intent digest: %w", ErrStagingBlocked)
	}
	copy(d[:], b[16:48])
	copy(l.Node[:], b[48:64])
	copy(l.Incarnation[:], b[64:80])
	return d, l, bytes.Clone(b[head : len(b)-32]), nil
}

// encodeStaged is the STAGED file: magic, version, D, then per artifact its
// name (u8 length) and SHA-256, then SHA-256 of all before it.
func encodeStaged(d record.Hash, refs []record.ArtifactRef) []byte {
	b := append([]byte(nil), stagedMagic[:]...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, uint32(len(refs)))
	b = append(b, d[:]...)
	for _, a := range refs {
		b = append(b, byte(len(a.Name)))
		b = append(b, a.Name...)
		b = append(b, a.SHA256[:]...)
	}
	sum := sha256.Sum256(b)
	return append(b, sum[:]...)
}

// encodePointer is the root pointer: magic, version, D, the encoded policy
// ref that is the RESYNC anchors' basis, then SHA-256 of all before it.
func encodePointer(d record.Hash, policy record.NormalRef) ([]byte, error) {
	ref, err := record.EncodeNormalRef(policy)
	if err != nil {
		return nil, err
	}
	b := append([]byte(nil), pointerMagic[:]...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = append(b, d[:]...)
	b = append(b, ref...)
	sum := sha256.Sum256(b)
	return append(b, sum[:]...), nil
}

func decodePointer(b []byte) (record.Hash, record.NormalRef, error) {
	var d record.Hash
	if len(b) < 48+32 || !bytes.Equal(b[:8], pointerMagic[:]) || binary.BigEndian.Uint32(b[8:]) != 1 || binary.BigEndian.Uint32(b[12:]) != 0 {
		return d, record.NormalRef{}, fmt.Errorf("receiver: root pointer header: %w", segment.ErrCorrupt)
	}
	if sum := sha256.Sum256(b[:len(b)-32]); !bytes.Equal(sum[:], b[len(b)-32:]) {
		return d, record.NormalRef{}, fmt.Errorf("receiver: root pointer digest: %w", segment.ErrCorrupt)
	}
	copy(d[:], b[16:48])
	ref, err := record.DecodeNormalRef(b[48 : len(b)-32])
	return d, ref, err
}

func newTempName() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// exists reports whether name is present.
func exists(ctx context.Context, b segment.Backend, name string) (bool, error) {
	_, err := b.Stat(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// readBounded reads one private regular file of at most limit bytes.
func readBounded(ctx context.Context, b segment.Backend, name string, limit int64) (_ []byte, retErr error) {
	f, err := b.Open(ctx, name, os.O_RDONLY, 0)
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
	if info.Size > limit {
		return nil, fmt.Errorf("receiver file %s too large: %w", name, ErrStagingBlocked)
	}
	data := make([]byte, int(info.Size))
	if n, err := f.ReadAt(ctx, data, 0); err != nil && (!errors.Is(err, io.EOF) || n != len(data)) {
		return nil, err
	}
	return data, nil
}

// failFunc is a crash-test failpoint: called after each durable step.
type failFunc func(string) error

func (f failFunc) at(point string) error {
	if f == nil {
		return nil
	}
	return f(point)
}

// publishVerified publishes data under dir/name: an existing final name must
// hold exactly data (otherwise ErrStagingBlocked, untouched); a missing one
// is written through a synced tmp file, renamed, and the directory synced.
// "Without replacing" is Stat then Rename (the backend has no no-replace
// link); it holds because the stage has a single writer, serialized by
// resyncMu.
func publishVerified(ctx context.Context, b segment.Backend, dir, name string, data []byte, fail failFunc) error {
	target := dir + "/" + name
	present, err := exists(ctx, b, target)
	if err != nil {
		return err
	}
	if present {
		old, err := readBounded(ctx, b, target, int64(len(data)))
		if err != nil || !bytes.Equal(old, data) {
			return errors.Join(fmt.Errorf("receiver: final %s differs: %w", target, ErrStagingBlocked), err)
		}
		return b.SyncDir(ctx, dir)
	}
	return publish(ctx, b, dir, name, data, fail)
}

// publish makes data durable as dir/name through a temporary file of the same
// directory, replacing what is there.
func publish(ctx context.Context, b segment.Backend, dir, name string, data []byte, fail failFunc) error {
	return vfs.PublishFile(ctx, b, dir+"/tmp-"+newTempName(), dir+"/"+name, data, func(step string) error { return fail.at(step + ":" + name) })
}
