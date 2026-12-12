package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// MaxOriginInstances is the hard number of instances one rolling origin source
// may verify on restart: 1024 x 4096 frames / 64 MiB bounds the complete scan.
const MaxOriginInstances = 1024

// originSealSize is the exact byte size of one storage-level instance seal.
const originSealSize = 8 + 4 + 4 + 4*8 + sha256.Size

var originSealMagic = [8]byte{'H', 'F', 'S', 'N', 'S', 'E', 'A', 'L'}

// OriginLimits bounds a rolling origin source. Instance bounds each instance
// (zero fields select 4096 frames / 64 MiB, also the hard maximum); Instances
// bounds the instance count (zero selects MaxOriginInstances).
type OriginLimits struct {
	Instance  Limits
	Instances int
}

// OriginInstance describes one verified instance of a rolling origin source.
// A sealed instance is immutable: its exact frame bytes are bound by its seal.
type OriginInstance struct {
	Index       int
	First, Last uint64
	Bytes       int64
	Sealed      bool
}

// originSeal is the storage-level manifest of one sealed instance. It is not a
// normal record and occupies no source sequence; every field is recomputable
// from the instance's exact frame bytes, so restart verifies it in full.
type originSeal struct {
	index       uint64
	first, last uint64
	bytes       uint64
	sha256      [sha256.Size]byte
}

func (s originSeal) encode() []byte {
	b := make([]byte, 0, originSealSize)
	b = append(b, originSealMagic[:]...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, 0)
	for _, v := range []uint64{s.index, s.first, s.last, s.bytes} {
		b = binary.BigEndian.AppendUint64(b, v)
	}
	return append(b, s.sha256[:]...)
}

func decodeOriginSeal(b []byte) (originSeal, error) {
	if len(b) != originSealSize || !bytes.Equal(b[:8], originSealMagic[:]) || binary.BigEndian.Uint32(b[8:]) != 1 || binary.BigEndian.Uint32(b[12:]) != 0 {
		return originSeal{}, fmt.Errorf("origin source seal header: %w", ErrCorrupt)
	}
	s := originSeal{index: binary.BigEndian.Uint64(b[16:]), first: binary.BigEndian.Uint64(b[24:]), last: binary.BigEndian.Uint64(b[32:]), bytes: binary.BigEndian.Uint64(b[40:])}
	copy(s.sha256[:], b[48:])
	if s.first == 0 || s.last < s.first || s.last-s.first >= 4096 || s.bytes < 200 || s.bytes > 64<<20 {
		return originSeal{}, fmt.Errorf("origin source seal bounds: %w", ErrCorrupt)
	}
	return s, nil
}

// readSeals reads seals 0..count-1 and checks their exact contiguity over the
// discovered frame prefix 1..frames. Frame bytes are verified by the caller.
func (s *OriginSource) readSeals(ctx context.Context, count int, frames uint64) ([]originSeal, error) {
	seals := make([]originSeal, 0, count)
	next := uint64(1)
	for i := range count {
		data, err := s.readFile(ctx, originSealName(i), originSealSize, originSealSize)
		if err != nil {
			return nil, err
		}
		seal, err := decodeOriginSeal(data)
		if err != nil {
			return nil, err
		}
		if seal.index != uint64(i) || seal.first != next || seal.last > frames {
			return nil, fmt.Errorf("origin source seal contiguity: %w", ErrCorrupt)
		}
		// The seal was written after its frames were synced; resync only the
		// seal itself, which an uncertain earlier attempt may have left unsynced.
		if err := syncExisting(ctx, s.backend, OriginDirectory(s.stream)+"/"+originSealName(i), nil); err != nil {
			return nil, err
		}
		seals = append(seals, seal)
		next = seal.last + 1
	}
	return seals, nil
}

// sealOpen seals the current open instance before a rollover. Any failure is
// uncertain and poisons the source; a partial seal blocks reopen.
func (s *OriginSource) sealOpen(ctx context.Context) error {
	seal := originSeal{index: uint64(len(s.sealed)), first: s.openFirst, last: s.next - 1, bytes: uint64(s.openBytes)}
	copy(seal.sha256[:], s.openHash.Sum(nil))
	if err := s.write(ctx, originSealName(len(s.sealed)), seal.encode()); err != nil {
		return err
	}
	s.sealed = append(s.sealed, seal)
	s.resetOpen(s.next)
	return nil
}

func originSealName(index int) string { return fmt.Sprintf("x%020d.seal", index) }

// parseOriginName classifies one directory entry as a frame or a seal.
func parseOriginName(name string) (frame bool, number uint64, err error) {
	var n uint64
	switch {
	case len(name) == 26 && name[0] == 's' && name[21:] == ".hfsn":
		_, err = fmt.Sscanf(name[1:21], "%020d", &n)
		frame = true
	case len(name) == 26 && name[0] == 'x' && name[21:] == ".seal":
		_, err = fmt.Sscanf(name[1:21], "%020d", &n)
	default:
		return false, 0, fmt.Errorf("origin source foreign filename: %w", ErrCorrupt)
	}
	if err != nil || (frame && (n == 0 || name != originName(n))) || (!frame && (n >= MaxOriginInstances || name != originSealName(int(n)))) {
		return false, 0, fmt.Errorf("origin source foreign filename: %w", ErrCorrupt)
	}
	return frame, n, nil
}
