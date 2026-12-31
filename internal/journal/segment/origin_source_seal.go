package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
)

// MaxOriginInstances is the hard number of instances one rolling origin source
// may verify on restart: 1024 x 4096 frames / 64 MiB bounds the complete scan.
const MaxOriginInstances = 1024

// EarlyInstance is the Roll of a node whose journals are trimmed below agreed starts (docs/spec/Transactions/20-the-trim-in-a-daemon.md).
// It is well above the largest frame.
const EarlyInstance = 16 << 20

// originSealSize is the exact byte size of one storage-level instance seal.
const originSealSize = 8 + 4 + 4 + 4*8 + sha256.Size

var originSealMagic = [8]byte{'H', 'F', 'S', 'N', 'S', 'E', 'A', 'L'}

// OriginLimits bounds a rolling origin source. Instance bounds each instance
// (zero fields select 4096 frames / 64 MiB, also the hard maximum); Instances
// bounds the instance count (zero selects MaxOriginInstances) and Anchors the
// anchor files (zero selects 4096, also the hard maximum). Roll, if not zero, has a
// source seal its open instance before a frame that takes it above so many bytes, so
// that a trim, which takes whole instances, leaves less. It is a wish of the writer and no
// bound: every reader takes what was written without it or with another one (rollsEarly). A daemon has
// EarlyInstance and no other, or a reader without it takes a seal that was cut off for damage (sealDue).
type OriginLimits struct {
	Instance  Limits
	Instances int
	Anchors   int
	Roll      int64
}

// OriginInstance describes one verified instance of a rolling origin source.
// A sealed instance is immutable: its exact frame bytes are bound by its seal.
type OriginInstance struct {
	Index       int
	First, Last uint64
	Bytes       int64
	Sealed      bool
}

// OriginSealBytes is the size of an instance's seal (SealedInstance.Seal).
const OriginSealBytes = originSealSize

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

// sealOpen seals the current open instance before a rollover. Any failure is
// uncertain and poisons the source; a partial seal blocks reopen, but for a copy
// (openCutSeal).
func (s *OriginSource) sealOpen(ctx context.Context, write originWriter) error {
	seal := s.openSeal()
	if err := write(ctx, originSealName(int(seal.index)), seal.encode()); err != nil {
		return err
	}
	s.sealed = append(s.sealed, seal)
	s.resetOpen(s.next)
	return nil
}

// openSeal is the seal of the open instance as it is now.
func (s *OriginSource) openSeal() originSeal {
	seal := originSeal{index: s.base + uint64(len(s.sealed)), first: s.openFirst, last: s.next - 1, bytes: uint64(s.openBytes)}
	copy(seal.sha256[:], s.openHash.Sum(nil))
	return seal
}

func originSealName(index int) string { return fmt.Sprintf("x%020d.seal", index) }

// Origin directory file kinds (parseOriginName).
const (
	originFrameFile = iota
	originSealFile
	originAnchorFile
)

// SealNumber reads the name of a seal file in a stream's directory.
func SealNumber(name string) (uint64, bool) {
	kind, n, err := parseOriginName(name)
	return n, err == nil && kind == originSealFile
}

// FrameName is the name of frame n's file in a stream's directory.
func FrameName(n uint64) string { return originName(n) }

// FrameNumber reads the name of a frame file in a stream's directory.
func FrameNumber(name string) (uint64, bool) {
	kind, n, err := parseOriginName(name)
	return n, err == nil && kind == originFrameFile
}

// parseOriginName classifies one directory entry as a frame, a seal or an
// anchor. Seal and anchor indexes are absolute instance indexes: after a
// release they may exceed MaxOriginInstances, which bounds the retained
// instance count, not the index.
func parseOriginName(name string) (kind int, number uint64, err error) {
	var n uint64
	switch {
	case len(name) == 26 && name[0] == 's' && name[21:] == ".hfsn":
		_, err = fmt.Sscanf(name[1:21], "%020d", &n)
		kind = originFrameFile
	case len(name) == 26 && name[0] == 'x' && name[21:] == ".seal":
		_, err = fmt.Sscanf(name[1:21], "%020d", &n)
		kind = originSealFile
	case len(name) == 28 && name[0] == 'a' && name[21:] == ".anchor":
		_, err = fmt.Sscanf(name[1:21], "%020d", &n)
		kind = originAnchorFile
	default:
		return 0, 0, fmt.Errorf("origin source foreign filename: %w", ErrCorrupt)
	}
	if err != nil || n > math.MaxInt64 || kind == originFrameFile && n == 0 || name != canonicalOriginName(kind, n) {
		return 0, 0, fmt.Errorf("origin source foreign filename: %w", ErrCorrupt)
	}
	return kind, n, nil
}

func canonicalOriginName(kind int, n uint64) string {
	switch kind {
	case originFrameFile:
		return originName(n)
	case originSealFile:
		return originSealName(int(n))
	}
	return OriginAnchorName(n)
}
