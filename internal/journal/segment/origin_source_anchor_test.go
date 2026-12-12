package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// anchorFixture is one rolling origin source of three-frame instances on a
// simulator, with helpers that perform the RC05 trim steps by hand (the trim
// executor itself is RC20).
type anchorFixture struct {
	ctx    context.Context
	sim    *vfs.Simulator
	stream record.OriginStream
	limit  OriginLimits
	frames map[uint64][]byte
}

func newAnchorFixture(t *testing.T) *anchorFixture {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	return &anchorFixture{ctx: context.Background(), sim: sim, stream: stream, limit: OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8}, frames: map[uint64][]byte{}}
}

func (f *anchorFixture) open() (*OriginSource, error) {
	return OpenRollingOriginSource(f.ctx, f.sim, f.stream, f.limit)
}

func (f *anchorFixture) mustOpen(t *testing.T) *OriginSource {
	t.Helper()
	s, err := f.open()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *anchorFixture) append(t *testing.T, s *OriginSource, from, to uint64) {
	t.Helper()
	for n := from; n <= to; n++ {
		f.appendFrame(t, s, originFrame(t, n))
	}
}

func (f *anchorFixture) appendFrame(t *testing.T, s *OriginSource, b []byte) record.NormalRef {
	t.Helper()
	ref, err := s.Append(f.ctx, b)
	if err != nil {
		t.Fatalf("append %d: %v", ref.Sequence, err)
	}
	f.frames[ref.Sequence] = b
	return ref
}

func (f *anchorFixture) ref(t *testing.T, n uint64) record.NormalRef {
	t.Helper()
	ref, err := record.NormalReference(f.frames[n])
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func (f *anchorFixture) read(t *testing.T, name string) []byte {
	t.Helper()
	file, err := f.sim.Open(f.ctx, OriginDirectory(f.stream)+"/"+name, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	b := make([]byte, 4096)
	n, err := file.ReadAt(f.ctx, b, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	return b[:n]
}

func (f *anchorFixture) sealHash(t *testing.T, index uint64) [32]byte {
	return sha256.Sum256(f.read(t, originSealName(int(index))))
}

func (f *anchorFixture) write(t *testing.T, name string, data []byte) {
	t.Helper()
	file, err := f.sim.Open(f.ctx, OriginDirectory(f.stream)+"/"+name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(f.ctx, data, 0); err != nil {
		t.Fatal(err)
	}
	if err := file.Sync(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.sim.SyncDir(f.ctx, OriginDirectory(f.stream)); err != nil {
		t.Fatal(err)
	}
}

func (f *anchorFixture) unlink(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := f.sim.Unlink(f.ctx, OriginDirectory(f.stream)+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.sim.SyncDir(f.ctx, OriginDirectory(f.stream)); err != nil {
		t.Fatal(err)
	}
}

func (f *anchorFixture) unlinkFrames(t *testing.T, from, to uint64) {
	t.Helper()
	for n := from; n <= to; n++ {
		f.unlink(t, originName(n))
	}
}

func (f *anchorFixture) writeAnchor(t *testing.T, a OriginAnchor) {
	t.Helper()
	b, err := EncodeOriginAnchor(a)
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, OriginAnchorName(a.Index), b)
}

var anchorCheckpoint = sha256.Sum256([]byte("closure checkpoint"))

// releaseFrame is a SourceRelease of this stream's frames 1..through, whose
// last instance is index, as frame seq of the same stream.
func (f *anchorFixture) releaseFrame(t *testing.T, seq, through, index uint64) []byte {
	t.Helper()
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	r := originFixture()
	r.Sequence = seq
	r.Payload = record.SourceRelease{Authority: sha256.Sum256([]byte("authority")), Stream: f.stream, Through: through, Last: f.ref(t, through), Index: index, Seal: f.sealHash(t, index), Checkpoint: anchorCheckpoint, Lease: id(0x31), Floors: floors}
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// released builds frames 1..9 (instances 0:[1-3], 1:[4-6], 2:[7-9]) where
// frame 9 releases 1..6, and returns the matching RELEASE anchor at index 2.
func (f *anchorFixture) released(t *testing.T) OriginAnchor {
	t.Helper()
	s := f.mustOpen(t)
	f.append(t, s, 1, 8)
	basis := f.appendFrame(t, s, f.releaseFrame(t, 9, 6, 1))
	return OriginAnchor{Index: 2, First: 7, PreviousSeal: f.sealHash(t, 1), LastHash: f.ref(t, 6).SHA256, Basis: AnchorRelease, Ref: basis, Checkpoint: anchorCheckpoint}
}

func TestOriginSourceOpensAfterReleaseTrim(t *testing.T) {
	f := newAnchorFixture(t)
	a := f.released(t)
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	f.sim.Crash()
	s := f.mustOpen(t)
	assertInstances(t, s.Instances(), []OriginInstance{{Index: 2, First: 7, Last: 9}})
	if got := s.Anchors(); len(got) != 1 || got[0] != a {
		t.Fatalf("anchors %+v", got)
	}
	cur, err := s.Cursor(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, ref, err := cur.Next(f.ctx); err != nil || ref.Sequence != 7 || !bytes.Equal(b, f.frames[7]) {
		t.Fatalf("cursor must start at the anchored base: %d %v", ref.Sequence, err)
	}
	if _, err := s.Cursor(f.ctx, &record.NormalRef{Stream: f.stream, Sequence: 5}); err == nil {
		t.Fatal("cursor resumed below the anchored base")
	}
	if _, err := s.Read(f.ctx, f.ref(t, 5)); err == nil {
		t.Fatal("released frame readable")
	}
	if _, err := s.Append(f.ctx, f.frames[5]); err == nil {
		t.Fatal("append below the anchored base accepted")
	}
	if _, err := s.Append(f.ctx, f.frames[8]); err != nil {
		t.Fatal("identical replay in the suffix failed", err)
	}
	// The suffix keeps rolling with absolute instance indexes and reopens.
	f.append(t, s, 10, 13)
	want := []OriginInstance{{Index: 2, First: 7, Last: 9, Sealed: true}, {Index: 3, First: 10, Last: 12, Sealed: true}, {Index: 4, First: 13, Last: 13}}
	assertInstances(t, s.Instances(), want)
	f.sim.Crash()
	assertInstances(t, f.mustOpen(t).Instances(), want)
}

func TestOriginSourceOpensMidTrim(t *testing.T) {
	for _, test := range []struct {
		name   string
		frames uint64 // frames 1..frames are unlinked
		seals  []uint64
		lower  []OriginInstance
	}{
		{"anchor only", 0, nil, []OriginInstance{{Index: 0, First: 1, Last: 3, Sealed: true}, {Index: 1, First: 4, Last: 6, Sealed: true}}},
		{"first instance gone", 3, []uint64{0}, []OriginInstance{{Index: 1, First: 4, Last: 6, Sealed: true}}},
		{"frames of first instance gone, seal left", 3, nil, nil},
		{"partial first instance", 2, nil, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.writeAnchor(t, f.released(t))
			f.unlinkFrames(t, 1, test.frames)
			for _, i := range test.seals {
				f.unlink(t, originSealName(int(i)))
			}
			s, err := f.open()
			if test.lower == nil {
				if !errors.Is(err, ErrCorrupt) {
					t.Fatalf("want ErrCorrupt for an unlink that is not whole-instance ascending, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertInstances(t, s.LowerInstances(), test.lower)
			assertInstances(t, s.Instances(), []OriginInstance{{Index: 2, First: 7, Last: 9}})
		})
	}
}

func TestOriginSourceRefusesUnanchoredGap(t *testing.T) {
	f := newAnchorFixture(t)
	f.released(t)
	f.unlinkFrames(t, 1, 3)
	f.unlink(t, originSealName(0))
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unanchored gap must fail closed, got %v", err)
	}
}

func TestOriginSourceRefusesBadAnchors(t *testing.T) {
	for _, test := range []struct {
		name  string
		setup func(*testing.T, *anchorFixture, OriginAnchor)
	}{
		{"previous seal", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			a.PreviousSeal[0] ^= 1
			f.writeAnchor(t, a)
		}},
		{"last hash", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			a.LastHash[0] ^= 1
			f.writeAnchor(t, a)
		}},
		{"basis checkpoint", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			a.Checkpoint[0] ^= 1
			f.writeAnchor(t, a)
			f.unlinkFrames(t, 1, 6)
			f.unlink(t, originSealName(0), originSealName(1))
		}},
		{"basis outside retained suffix", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			a.Ref.Sequence = 20
			f.writeAnchor(t, a)
		}},
		{"basis is not the release", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			a.Ref = f.ref(t, 8)
			a.Ref.Kind = record.NormalSourceReleaseKind
			f.writeAnchor(t, a)
		}},
		{"first not at a seal end", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			a.First = 6
			f.writeAnchor(t, a)
		}},
		{"middle instance gone", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			f.writeAnchor(t, a)
			f.unlinkFrames(t, 4, 6)
			f.unlink(t, originSealName(1))
		}},
		{"lower instance unsealed", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			f.writeAnchor(t, a)
			f.unlink(t, originSealName(1))
		}},
		{"anchor name", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			b, err := EncodeOriginAnchor(a)
			if err != nil {
				t.Fatal(err)
			}
			f.write(t, OriginAnchorName(3), b)
		}},
		{"anchor checksum", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			b, err := EncodeOriginAnchor(a)
			if err != nil {
				t.Fatal(err)
			}
			b[originAnchorSize-1] ^= 1
			f.write(t, OriginAnchorName(a.Index), b)
		}},
		{"second anchor not increasing", func(t *testing.T, f *anchorFixture, a OriginAnchor) {
			f.writeAnchor(t, a)
			low := a
			low.Index, low.First = 1, 7
			f.writeAnchor(t, low)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAnchorFixture(t)
			test.setup(t, f, f.released(t))
			_, err := f.open()
			t.Log(err)
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("want ErrCorrupt, got %v", err)
			}
		})
	}
}

// resynced builds a copy holding frames 1..4 (instance 0:[1-3] and the short
// install-time seal of instance 1:[4]) and a RESYNC anchor at index 2 whose
// suffix starts at first.
func (f *anchorFixture) resynced(t *testing.T, first uint64) OriginAnchor {
	t.Helper()
	s := f.mustOpen(t)
	f.append(t, s, 1, 4)
	h := sha256.Sum256(f.frames[4])
	seal := originSeal{index: 1, first: 4, last: 4, bytes: uint64(len(f.frames[4])), sha256: h}
	f.write(t, originSealName(1), seal.encode())
	policy := record.NormalRef{Stream: f.stream, Sequence: 3, Creator: originFixture().Creator, Kind: record.NormalReplicaPolicyKind, SHA256: sha256.Sum256([]byte("policy"))}
	policy.Stream.Origin, policy.Stream.Journal, policy.Creator.Node = id(0x41), id(0x42), id(0x41)
	return OriginAnchor{Index: 2, First: first, LastHash: sha256.Sum256([]byte("frame at first-1")), Basis: AnchorResync, Ref: policy, Checkpoint: anchorCheckpoint}
}

func TestOriginSourceOpensResyncAnchor(t *testing.T) {
	f := newAnchorFixture(t)
	a := f.resynced(t, 10)
	f.writeAnchor(t, a)
	s := f.mustOpen(t)
	if len(s.Instances()) != 0 {
		t.Fatalf("fresh resync suffix not empty: %+v", s.Instances())
	}
	assertInstances(t, s.LowerInstances(), []OriginInstance{{Index: 0, First: 1, Last: 3, Sealed: true}, {Index: 1, First: 4, Last: 4, Sealed: true}})
	if _, err := s.Append(f.ctx, originFrame(t, 9)); err == nil {
		t.Fatal("frame below the resync base accepted")
	}
	if _, err := s.Append(f.ctx, originFrame(t, 11)); err == nil {
		t.Fatal("gap after the resync base accepted")
	}
	f.append(t, s, 10, 13)
	want := []OriginInstance{{Index: 2, First: 10, Last: 12, Sealed: true}, {Index: 3, First: 13, Last: 13}}
	assertInstances(t, s.Instances(), want)
	f.sim.Crash()
	s = f.mustOpen(t)
	assertInstances(t, s.Instances(), want)
	cur, err := s.Cursor(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ref, err := cur.Next(f.ctx); err != nil || ref.Sequence != 10 {
		t.Fatalf("resync cursor start %d: %v", ref.Sequence, err)
	}
	// The old copy below the RESYNC anchor may be released from its start.
	f.unlinkFrames(t, 1, 3)
	f.unlink(t, originSealName(0))
	assertInstances(t, f.mustOpen(t).LowerInstances(), []OriginInstance{{Index: 1, First: 4, Last: 4, Sealed: true}})
}

func TestOriginSourceResyncBoundary(t *testing.T) {
	// A lower run that reaches the suffix start overlaps the suffix.
	f := newAnchorFixture(t)
	f.writeAnchor(t, f.resynced(t, 4))
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("overlapping lower run accepted: %v", err)
	}
	// A run that ends exactly at first-1 is contiguous and accepted.
	f = newAnchorFixture(t)
	f.writeAnchor(t, f.resynced(t, 5))
	if _, err := f.open(); err != nil {
		t.Fatalf("run ending at first-1: %v", err)
	}
	// The open last instance of the old copy must be sealed at install.
	f = newAnchorFixture(t)
	a := f.resynced(t, 10)
	f.unlink(t, originSealName(1))
	f.writeAnchor(t, a)
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unsealed lower instance accepted: %v", err)
	}
}

func TestVerifyOriginAnchorBasis(t *testing.T) {
	f := newAnchorFixture(t)
	a := f.released(t)
	if err := VerifyOriginAnchorBasis(a, f.stream, f.frames[9]); err != nil {
		t.Fatal(err)
	}
	if err := VerifyOriginAnchorBasis(a, f.stream, f.frames[8]); err == nil {
		t.Fatal("non-release basis accepted")
	}
	// RESYNC basis: the BASELINE_REQUIRED policy naming the checkpoint and the
	// suffix start of this stream.
	seqStream := f.stream
	seqStream.Origin, seqStream.Journal = id(0x41), id(0x42)
	ck := record.Hash(anchorCheckpoint)
	policy := record.ReplicaPolicy{Authority: sha256.Sum256([]byte("authority")), Volume: f.stream.Volume, Replica: f.stream.Origin, Serial: 1, Policy: record.PolicyBaselineRequired, Reason: record.PolicyReasonOperator, Checkpoint: &ck, Suffix: []record.StreamStart{{Stream: f.stream, Start: 10}}}
	frame, err := record.EncodeNormal(record.NormalRecord{Stream: seqStream, Sequence: 3, Operation: id(7), Creator: record.Launch{Node: id(0x41), Incarnation: id(0x43)}, Payload: policy})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	r := OriginAnchor{Index: 2, First: 10, Basis: AnchorResync, Ref: ref, Checkpoint: anchorCheckpoint}
	if err := VerifyOriginAnchorBasis(r, f.stream, frame); err != nil {
		t.Fatal(err)
	}
	r.First = 11
	if err := VerifyOriginAnchorBasis(r, f.stream, frame); err == nil {
		t.Fatal("resync basis with another suffix start accepted")
	}
}

// anchorLiteral hand-assembles one RELEASE anchor without EncodeOriginAnchor.
func anchorLiteral() []byte {
	h := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	u64 := func(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
	stream := bytes.Join([][]byte{u(1), u(2), u(3), u(4), u64(1), u(5), u(6)}, nil)
	ref := bytes.Join([][]byte{stream, u64(9), u(5), u(8), {0, 32}, h(0xb9)}, nil)
	b := bytes.Join([][]byte{[]byte("HFSNANCH"), {0, 0, 0, 1}, {0, 0, 0, 0}, u64(2), u64(7), h(0xa1), h(0xa2), {1}, make([]byte, 7), ref, h(0xc1)}, nil)
	sum := sha256.Sum256(b)
	return append(b, sum[:]...)
}

const anchorLiteralSHA256 = "77eec13940172de9d854392209b4a876fad20e8d0b6346cc2982422ad38da47b"

func TestOriginAnchorGolden(t *testing.T) {
	b := anchorLiteral()
	sum := sha256.Sum256(b)
	if len(b) != originAnchorSize || hex.EncodeToString(sum[:]) != anchorLiteralSHA256 {
		t.Fatalf("anchor literal changed: %d %x", len(b), sum)
	}
	a, err := DecodeOriginAnchor(b)
	if err != nil {
		t.Fatal(err)
	}
	if a.Index != 2 || a.First != 7 || a.Basis != AnchorRelease || a.Ref.Sequence != 9 || a.Ref.Kind != record.NormalSourceReleaseKind {
		t.Fatalf("decoded anchor %+v", a)
	}
	again, err := EncodeOriginAnchor(a)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("anchor roundtrip changed: %v", err)
	}
	resealed := func(edit func([]byte)) []byte {
		c := bytes.Clone(b)
		edit(c)
		s := sha256.Sum256(c[:originAnchorSize-32])
		copy(c[originAnchorSize-32:], s[:])
		return c
	}
	for name, bad := range map[string][]byte{
		"short":            b[:originAnchorSize-1],
		"checksum":         append(bytes.Clone(b[:originAnchorSize-1]), b[originAnchorSize-1]^1),
		"magic":            resealed(func(c []byte) { c[0] = 'X' }),
		"version":          resealed(func(c []byte) { c[11] = 2 }),
		"reserved":         resealed(func(c []byte) { c[15] = 1 }),
		"first one":        resealed(func(c []byte) { binary.BigEndian.PutUint64(c[24:], 1) }),
		"release index 0":  resealed(func(c []byte) { binary.BigEndian.PutUint64(c[16:], 0) }),
		"basis kind":       resealed(func(c []byte) { c[96] = 3 }),
		"reserved tail":    resealed(func(c []byte) { c[103] = 1 }),
		"basis ref kind":   resealed(func(c []byte) { c[104+144+1] = byte(record.NormalReplicaPolicyKind) }),
		"resync prev seal": resealed(func(c []byte) { c[96] = 2; c[104+144+1] = byte(record.NormalReplicaPolicyKind) }),
	} {
		if _, err := DecodeOriginAnchor(bad); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: want ErrCorrupt, got %v", name, err)
		}
	}
}

func FuzzDecodeOriginAnchor(f *testing.F) {
	f.Add(anchorLiteral())
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := DecodeOriginAnchor(data)
		if err != nil {
			return
		}
		again, err := EncodeOriginAnchor(a)
		if err != nil || !bytes.Equal(again, data) {
			t.Fatalf("noncanonical anchor roundtrip: %v", err)
		}
	})
}

func TestInspectAnchoredOriginSource(t *testing.T) {
	f := newAnchorFixture(t)
	a := f.released(t)
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	got, err := InspectOriginSource(f.ctx, f.sim, f.stream, f.limit)
	if err != nil || got.VerifiedThrough != 9 || got.Last == nil || *got.Last != f.ref(t, 9) {
		t.Fatalf("anchored inspection %+v: %v", got, err)
	}
	// A fresh resync suffix has no ref at first-1 to report.
	f = newAnchorFixture(t)
	f.writeAnchor(t, f.resynced(t, 10))
	if _, err := InspectOriginSource(f.ctx, f.sim, f.stream, f.limit); !errors.Is(err, ErrAnchoredInspection) {
		t.Fatalf("empty anchored suffix: %v", err)
	}
}
