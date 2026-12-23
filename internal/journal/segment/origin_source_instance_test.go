package segment

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A sealed instance reads back as its exact seal and frames; an open one, an
// unknown one and damage on disk do not.
func TestSealedInstanceReadsExactBytes(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream := mustRef(t, originFrame(t, 1)).Stream
	mkdirOrigin(t, sim, stream)
	s, err := OpenRollingOriginSource(t.Context(), sim, stream, OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8})
	if err != nil {
		t.Fatal(err)
	}
	frames := appendOrigin(t, s, 1, 7)
	in, err := s.SealedInstance(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if in.Instance != s.Instances()[1] || !bytes.Equal(in.Frames, slices.Concat(frames[3:6]...)) || len(in.Seal) != OriginSealSize {
		t.Fatalf("%+v", in.Instance)
	}
	for _, index := range []int{-1, 2, 3} {
		if _, err := s.SealedInstance(t.Context(), index); err == nil {
			t.Errorf("instance %d is not sealed", index)
		}
	}
	other := originFrame(t, 6)
	name := OriginDirectory(stream) + "/" + originName(5)
	f, err := sim.Open(t.Context(), name, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), other, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SealedInstance(t.Context(), 1); err == nil {
		t.Fatal("damage not seen")
	}
}

// A seal that matches its bytes proves nothing about a frame that is missing,
// repeated, of another stream or of a lying length.
func TestVerifySealedInstanceIsExact(t *testing.T) {
	a, b, c := originFrame(t, 1), originFrame(t, 2), originFrame(t, 3)
	stream := mustRef(t, a).Stream
	other := stream
	other.Epoch++
	length := func(n uint32) []byte { x := slices.Clone(c); binary.BigEndian.PutUint32(x[16:], n); return x }
	seal := func(frames []byte) []byte {
		return originSeal{first: 1, last: 3, bytes: uint64(len(frames)), sha256: sha256.Sum256(frames)}.encode()
	}
	for name, frames := range map[string][]byte{"gap": slices.Concat(a, c), "repeated": slices.Concat(a, a, b), "short": slices.Concat(a, b), "more": slices.Concat(a, b, c, c),
		"huge": slices.Concat(a, b, length(1<<30)), "zero": slices.Concat(a, b, length(0)), "tail": slices.Concat(a, b, c[:10])} {
		if _, _, err := VerifySealedInstance(stream, seal(frames), frames); err == nil {
			t.Errorf("%s verified", name)
		}
	}
	good := slices.Concat(a, b, c)
	if _, refs, err := VerifySealedInstance(stream, seal(good), good); err != nil || len(refs) != 3 || refs[2] != mustRef(t, c) {
		t.Fatal(err)
	}
	if _, _, err := VerifySealedInstance(other, seal(good), good); err == nil {
		t.Fatal("another stream verified")
	}
	if _, _, err := VerifySealedInstance(stream, seal(good), slices.Concat(a, b, originFrame(t, 4))); err == nil {
		t.Fatal("other bytes than the seal's verified")
	}
	// Another valid frame 3 of the same length: only the digest tells.
	r, err := record.DecodeNormal(c)
	if err != nil {
		t.Fatal(err)
	}
	r.Operation[15] ^= 1
	swapped, err := record.EncodeNormal(r)
	if err != nil || len(swapped) != len(c) {
		t.Fatal(len(swapped), err)
	}
	if _, _, err := VerifySealedInstance(stream, seal(good), slices.Concat(a, b, swapped)); err == nil {
		t.Fatal("another frame 3 verified")
	}
}
