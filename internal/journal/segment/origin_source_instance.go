package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// OriginSealSize is the exact size of an encoded instance seal.
const OriginSealSize = originSealSize

// MaxSealedInstanceBytes bounds the frames of one sealed instance.
const MaxSealedInstanceBytes = 64 << 20

// SealedInstance is one immutable instance as the archive keeps it: its exact
// 80-byte seal and its exact frames, concatenated in sequence order.
type SealedInstance struct {
	Instance OriginInstance
	Seal     []byte
	Frames   []byte
}

// SealedInstance reads the sealed instance index, a lower one included, and
// verifies it against its seal. The lock is held per file only, so appends go
// on; the caller excludes a trim.
func (s *OriginSource) SealedInstance(ctx context.Context, index int) (SealedInstance, error) {
	seal, ok := s.sealAt(index)
	if !ok {
		return SealedInstance{}, fmt.Errorf("origin source has no sealed instance %d", index)
	}
	frames := make([]byte, 0, seal.bytes)
	for n := seal.first; n <= seal.last; n++ {
		raw, err := s.lockedFrame(ctx, n)
		if err != nil {
			return SealedInstance{}, err
		}
		if uint64(len(frames)+len(raw)) > seal.bytes {
			return SealedInstance{}, fmt.Errorf("origin source sealed instance size: %w", ErrCorrupt)
		}
		frames = append(frames, raw...)
	}
	out := SealedInstance{Seal: seal.encode(), Frames: frames}
	var err error
	out.Instance, _, err = VerifySealedInstance(s.stream, out.Seal, frames)
	return out, err
}

func (s *OriginSource) sealAt(index int) (originSeal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, seals := range [][]originSeal{s.lower, s.sealed} {
		for _, seal := range seals {
			if index >= 0 && seal.index == uint64(index) {
				return seal, true
			}
		}
	}
	return originSeal{}, false
}

func (s *OriginSource) lockedFrame(ctx context.Context, n uint64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return s.readFrame(ctx, n)
}

// VerifySealedInstance checks frames against seal: the digest, the exact
// length, and that they are stream's frames First..Last, each one decodable and
// none missing. It returns the instance and the reference of every frame.
func VerifySealedInstance(stream record.OriginStream, seal, frames []byte) (OriginInstance, []record.NormalRef, error) {
	s, err := decodeOriginSeal(seal)
	if err != nil {
		return OriginInstance{}, nil, err
	}
	if sum := sha256.Sum256(frames); uint64(len(frames)) != s.bytes || !bytes.Equal(sum[:], s.sha256[:]) {
		return OriginInstance{}, nil, fmt.Errorf("sealed instance digest: %w", ErrCorrupt)
	}
	refs := make([]record.NormalRef, 0, s.last-s.first+1)
	for n := s.first; n <= s.last; n++ {
		const lengthAt = 16 // of the normal frame envelope
		if len(frames) < lengthAt+4 {
			return OriginInstance{}, nil, fmt.Errorf("sealed instance ends before frame %d: %w", n, ErrCorrupt)
		}
		size := uint64(binary.BigEndian.Uint32(frames[lengthAt:]))
		if size > uint64(len(frames)) {
			return OriginInstance{}, nil, fmt.Errorf("sealed instance frame %d length: %w", n, ErrCorrupt)
		}
		ref, err := record.NormalReference(frames[:size])
		if err != nil {
			return OriginInstance{}, nil, err
		}
		if ref.Stream != stream || ref.Sequence != n {
			return OriginInstance{}, nil, fmt.Errorf("sealed instance frame %d identity: %w", n, ErrCorrupt)
		}
		refs, frames = append(refs, ref), frames[size:]
	}
	if len(frames) != 0 {
		return OriginInstance{}, nil, fmt.Errorf("sealed instance holds more frames than its seal: %w", ErrCorrupt)
	}
	return OriginInstance{Index: int(s.index), First: s.first, Last: s.last, Bytes: int64(s.bytes), Sealed: true}, refs, nil
}
