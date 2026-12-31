package keepstore

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// startNote is the file that commits a start, version 1: the magic, the start's digest and the hash
// of its frame.
type startNote struct{ digest, frame record.Hash }

const startMagic = "HFSSTRT\x01"

func (n startNote) encode() []byte {
	return slices.Concat([]byte(startMagic), n.digest[:], n.frame[:])
}

func decodeStartNote(raw []byte) (n startNote, err error) {
	if len(raw) != len(startMagic)+2*sha256.Size || string(raw[:len(startMagic)]) != startMagic {
		return n, errForm
	}
	raw = raw[len(startMagic):]
	copy(n.digest[:], raw)
	copy(n.frame[:], raw[sha256.Size:])
	return n, nil
}

const (
	hashSuffix    = ".part"
	payloadSuffix = ".payload"
)

func digestBytes(raw []byte) record.Hash     { return sha256.Sum256(raw) }
func hashName(h record.Hash) string          { return hex.EncodeToString(h[:]) + hashSuffix }
func payloadName(h [sha256.Size]byte) string { return hex.EncodeToString(h[:]) + payloadSuffix }

// nameOf is the name that a part of the kind of name has with the bytes raw.
func nameOf(name string, raw []byte) string {
	if strings.HasSuffix(name, payloadSuffix) {
		return payloadName(storage.PayloadDigest(raw))
	}
	return hashName(digestBytes(raw))
}

func isPart(name string) bool {
	digest, ok := strings.CutSuffix(name, hashSuffix)
	if !ok {
		digest, ok = strings.CutSuffix(name, payloadSuffix)
	}
	raw, err := hex.DecodeString(digest)
	return ok && err == nil && len(raw) == sha256.Size && digest == hex.EncodeToString(raw)
}

// tableSize is that of a table of n operations.
func tableSize(n uint64) int64 { return 16 + 48*int64(n) } //nolint:gosec // it was checked by the decoder

// keptOf checks what a recovery asks of a start inside an authority. The table may be missing.
func keptOf(start origintxn.Start) (keptStart, error) {
	m, c := start.Checkpoint.Manifest, start.Checkpoint.Mixed
	if c.Version != 3 || c.Start == nil || c.Inside == nil {
		return keptStart{}, fmt.Errorf("%w: a start that is not inside an authority", origintxn.ErrUnsupported)
	}
	if d, err := record.MixedClosureCheckpointDigest(start.Checkpoint); err != nil || d != start.Digest {
		return keptStart{}, fmt.Errorf("%w: the start has another digest", origintxn.ErrContradiction)
	}
	k := keptStart{cluster: m.Cluster, closure: m.Closure, serial: m.Cut.Slot.Serial, digest: start.Digest, predecessor: m.Predecessor, sources: m.Sources}
	k.highest = map[record.Hash]uint64{}
	for _, x := range c.Highest {
		k.highest[x.Authority] = x.Serial
	}
	for _, a := range c.Start.Alive {
		k.line = append(k.line, a.Authority)
	}
	if n := len(k.line); n == 0 || k.line[n-1] != m.Authority || m.Cut.Slot.Authority != m.Authority || m.IssuedThrough != k.serial || len(m.Unresolved) > 0 {
		return keptStart{}, fmt.Errorf("%w: the start is not at the end of what it speaks of", origintxn.ErrContradiction)
	}
	if !slices.EqualFunc(m.Volumes, c.Start.Images, func(v record.VolumeCut, x record.MixedImage) bool { return v.Volume == x.Volume }) {
		return keptStart{}, fmt.Errorf("%w: the start has not one image for each volume", origintxn.ErrContradiction)
	}
	return k, nil
}

// partsOf is a whole start as it is written, the frame last. The table and the images have to be
// those that the start names.
func (s *Starts) partsOf(start origintxn.Start, images []storage.Snapshot) (keptStart, []part, error) {
	k, err := keptOf(start)
	if err != nil {
		return k, nil, err
	}
	c := start.Checkpoint.Mixed
	if !c.HasOperations() {
		return k, nil, fmt.Errorf("%w: the start's table of operations is not there", origintxn.ErrContradiction)
	}
	if len(images) != len(c.Start.Images) {
		return k, nil, fmt.Errorf("%w: %d images, the start names %d", origintxn.ErrContradiction, len(images), len(c.Start.Images))
	}
	var parts []part
	for _, x := range c.Start.Images {
		i := slices.IndexFunc(images, func(y storage.Snapshot) bool { return record.UUID(y.Image.Volume) == x.Volume })
		if i < 0 {
			return k, nil, fmt.Errorf("%w: no image of volume %x", origintxn.ErrContradiction, x.Volume[:4])
		}
		if err := storage.ValidateSnapshot(images[i], s.images, s.limits.Bytes); err != nil {
			return k, nil, fmt.Errorf("the image of volume %x: %w", x.Volume[:4], err)
		}
		raw, err := storage.EncodeFloored(images[i].Image, s.images)
		if err != nil {
			return k, nil, fmt.Errorf("the image of volume %x: %w", x.Volume[:4], err)
		}
		if digestBytes(raw) != x.SHA256 {
			return k, nil, fmt.Errorf("%w: another image of volume %x than the start names", origintxn.ErrContradiction, x.Volume[:4])
		}
		for j, p := range images[i].Image.Payloads {
			parts = append(parts, part{payloadName(p.SHA256), images[i].Data[j]})
		}
		parts = append(parts, part{hashName(x.SHA256), raw})
	}
	table, err := record.EncodeMixedOperations(c.Identities)
	if err != nil {
		return k, nil, fmt.Errorf("%w: %w", origintxn.ErrContradiction, err)
	}
	frame, err := record.EncodeMixedClosureCheckpoint(start.Checkpoint)
	if err != nil {
		return k, nil, fmt.Errorf("%w: %w", origintxn.ErrContradiction, err)
	}
	return k, append(parts, part{hashName(c.Start.Operations.SHA256), table}, part{hashName(digestBytes(frame)), frame}), nil
}
