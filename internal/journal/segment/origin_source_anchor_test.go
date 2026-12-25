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
	"slices"
	"testing"
	"time"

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
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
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

func TestOriginSourceLastFrame(t *testing.T) {
	want := func(s *OriginSource, ref *record.NormalRef) {
		t.Helper()
		got, err := s.LastFrame(t.Context())
		if err != nil || (got == nil) != (ref == nil) || got != nil && *got != *ref {
			t.Fatalf("last frame %+v, %v; want %+v", got, err, ref)
		}
	}
	f := newAnchorFixture(t)
	want(f.mustOpen(t), nil)
	a := f.released(t)
	nine := f.ref(t, 9)
	want(f.mustOpen(t), &nine)
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	want(f.mustOpen(t), &nine)

	// A copy whose basis is elsewhere can lose every frame.
	f = newAnchorFixture(t)
	a, _ = f.copyReleased(t)
	f.append(t, f.mustOpen(t), 10, 10) // seals the instance of 7 to 9
	a.Index, a.First, a.PreviousSeal, a.LastHash = 3, 10, f.sealHash(t, 2), f.ref(t, 9).SHA256
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 10)
	f.unlink(t, originSealName(0), originSealName(1), originSealName(2))
	s := f.mustOpen(t)
	want(s, nil)
	if s.Next() != 10 {
		t.Fatalf("next %d", s.Next())
	}
}

// TestOriginSourceOpensMidTrim walks every crash point of the decided
// per-instance unlink order (Checkpoints.md E2, "Per-instance unlink order"):
// for each released instance, ascending, unlink its frames (any subset may be
// gone before the directory sync), sync, unlink its seal, sync. Instance 0 is
// 1..3 and instance 1 is 4..6; the RELEASE anchor is at index 2, first 7.
func TestOriginSourceOpensMidTrim(t *testing.T) {
	full0 := OriginInstance{Index: 0, First: 1, Last: 3, Sealed: true}
	full1 := OriginInstance{Index: 1, First: 4, Last: 6, Sealed: true}
	for _, test := range []struct {
		name   string
		frames []uint64 // unlinked frames
		seals  []int    // unlinked seals
		lower  []OriginInstance
	}{
		{"P0 anchor written, nothing unlinked", nil, nil, []OriginInstance{full0, full1}},
		{"P1 first frame of instance 0 gone", []uint64{1}, nil, []OriginInstance{full1}},
		{"P1 unsynced subset of instance 0 gone", []uint64{2}, nil, []OriginInstance{full1}},
		{"P1 all but last frame of instance 0 gone", []uint64{1, 2}, nil, []OriginInstance{full1}},
		{"P2 frames of instance 0 gone, seal left", []uint64{1, 2, 3}, nil, []OriginInstance{full1}},
		{"P3 instance 0 gone", []uint64{1, 2, 3}, []int{0}, []OriginInstance{full1}},
		{"P1 boundary instance 1 partly gone", []uint64{1, 2, 3, 4}, []int{0}, []OriginInstance{}},
		{"P1 boundary frame at first-1 gone", []uint64{1, 2, 3, 6}, []int{0}, []OriginInstance{}},
		{"P2 frames of instance 1 gone, seal left", []uint64{1, 2, 3, 4, 5, 6}, []int{0}, []OriginInstance{}},
		{"P3 instance 1 gone", []uint64{1, 2, 3, 4, 5, 6}, []int{0, 1}, []OriginInstance{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.writeAnchor(t, f.released(t))
			for _, n := range test.frames {
				f.unlink(t, originName(n))
			}
			for _, i := range test.seals {
				f.unlink(t, originSealName(i))
			}
			f.sim.Crash()
			s, err := f.open()
			if err != nil {
				t.Fatalf("crash point refused: %v", err)
			}
			assertInstances(t, s.LowerInstances(), test.lower)
			assertInstances(t, s.Instances(), []OriginInstance{{Index: 2, First: 7, Last: 9}})
		})
	}
}

// TestOriginSourceRefusesOutOfOrderTrim keeps every state the decided order
// cannot produce fail closed.
func TestOriginSourceRefusesOutOfOrderTrim(t *testing.T) {
	for _, test := range []struct {
		name   string
		frames []uint64
		seals  []int
	}{
		{"seal before its frames", nil, []int{0}},
		{"next instance before the previous seal", []uint64{1, 2, 3, 4}, nil},
		{"two partial instances", []uint64{1, 4}, nil},
		{"upper instance before the lower", []uint64{4, 5, 6}, []int{1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.writeAnchor(t, f.released(t))
			for _, n := range test.frames {
				f.unlink(t, originName(n))
			}
			for _, i := range test.seals {
				f.unlink(t, originSealName(i))
			}
			if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("want ErrCorrupt, got %v", err)
			}
		})
	}
	// Two anchors (review oz4 round 2): a remnant is allowed only at the first
	// non-empty lower run. Instances 0 and 1 are whole, so the trim cannot have
	// reached instance 2 in the run below the second anchor.
	for name, frames := range map[string][]uint64{"frame 7": {7}, "frames 7-8": {7, 8}, "frames 7-9": {7, 8, 9}} {
		t.Run("second run remnant with first run whole, "+name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.twoAnchors(t)
			for _, n := range frames {
				f.unlink(t, originName(n))
			}
			f.sim.Crash()
			if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("want ErrCorrupt, got %v", err)
			}
		})
	}
	// Review oz4 round 3: once an earlier run contributed an instance, every
	// later run must be complete from its start, also after the trim removed
	// the out-of-order instance's seal (P3) or the whole run.
	type trimStep struct {
		frames []uint64
		seals  []int
	}
	for _, test := range []struct {
		name  string
		steps []trimStep
	}{
		{"a: instance 2 fully reclaimed, run 0 whole", []trimStep{{[]uint64{7, 8, 9}, []int{2}}}},
		{"b: whole second run reclaimed, run 0 whole", []trimStep{{[]uint64{7, 8, 9, 10, 11, 12}, []int{2, 3}}}},
		{"c: instance 0 reclaimed, then instance 2", []trimStep{{[]uint64{1, 2, 3}, []int{0}}, {[]uint64{7, 8, 9}, []int{2}}}},
		{"two remnants: instance 1 remnant, then frame 7", []trimStep{{[]uint64{1, 2, 3}, []int{0}}, {[]uint64{4}, nil}, {[]uint64{7}, nil}}},
	} {
		t.Run("out-of-order reclaim refused, "+test.name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.twoAnchors(t)
			for _, step := range test.steps {
				for _, n := range step.frames {
					f.unlink(t, originName(n))
				}
				for _, i := range step.seals {
					f.unlink(t, originSealName(i))
				}
			}
			f.sim.Crash()
			if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("want ErrCorrupt, got %v", err)
			}
		})
	}
	// Control: the decided ascending order (instances 0..2 fully reclaimed)
	// still opens, and so does run 0 fully reclaimed with run 1 starting at a
	// remnant.
	for name, step := range map[string]struct {
		frames []uint64
		seals  []int
	}{
		"instances 0-2 reclaimed":            {[]uint64{1, 2, 3, 4, 5, 6, 7, 8, 9}, []int{0, 1, 2}},
		"run 0 reclaimed, remnant of inst 2": {[]uint64{1, 2, 3, 4, 5, 6, 7}, []int{0, 1}},
	} {
		t.Run("ascending reclaim opens, "+name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.twoAnchors(t)
			for _, n := range step.frames {
				f.unlink(t, originName(n))
			}
			for _, i := range step.seals {
				f.unlink(t, originSealName(i))
			}
			f.sim.Crash()
			if _, err := f.open(); err != nil {
				t.Fatalf("legal trim state refused: %v", err)
			}
		})
	}
	// A remnant frame is still identity-checked.
	f := newAnchorFixture(t)
	f.writeAnchor(t, f.released(t))
	f.unlink(t, originName(1), originName(2))
	f.write(t, originName(1), originFrame(t, 2))
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("misplaced remnant frame accepted: %v", err)
	}
}

// twoAnchors builds frames 1..15 in 3-frame instances: frame 9 releases 1..6
// (instance 1) under anchor {2, 7}, frame 15 releases 1..12 (instance 3)
// under anchor {4, 13}. Nothing is unlinked.
func (f *anchorFixture) twoAnchors(t *testing.T) {
	t.Helper()
	a0 := f.released(t)
	f.writeAnchor(t, a0)
	s := f.mustOpen(t)
	f.append(t, s, 10, 14)
	basis := f.appendFrame(t, s, f.releaseFrame(t, 15, 12, 3))
	f.writeAnchor(t, OriginAnchor{Index: 4, First: 13, PreviousSeal: f.sealHash(t, 3), LastHash: f.ref(t, 12).SHA256, Basis: AnchorRelease, Ref: basis, Checkpoint: anchorCheckpoint})
}

// TestOriginSourceRemnantInSecondRun: with run 0 fully reclaimed, the first
// non-empty lower run (below the second anchor) may start with a remnant.
func TestOriginSourceRemnantInSecondRun(t *testing.T) {
	f := newAnchorFixture(t)
	f.twoAnchors(t)
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	f.unlink(t, originName(7))
	f.sim.Crash()
	s, err := f.open()
	if err != nil {
		t.Fatalf("remnant at the first non-empty run refused: %v", err)
	}
	assertInstances(t, s.LowerInstances(), []OriginInstance{{Index: 3, First: 10, Last: 12, Sealed: true}})
	assertInstances(t, s.Instances(), []OriginInstance{{Index: 4, First: 13, Last: 15}})
}

// copyReleased builds a copy holding frames 1..9 (instances 0:[1-3], 1:[4-6],
// 2:[7-9]) whose RELEASE of 1..6 sits in the holder's own stream, so the copy
// holds the anchor but not its basis frame. It returns the anchor and basis.
func (f *anchorFixture) copyReleased(t *testing.T) (OriginAnchor, []byte) {
	t.Helper()
	s := f.mustOpen(t)
	f.append(t, s, 1, 9)
	holder := f.stream
	holder.Origin, holder.Journal = id(0x51), id(0x52)
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	p := record.SourceRelease{Authority: sha256.Sum256([]byte("authority")), Stream: f.stream, Through: 6, Last: f.ref(t, 6), Index: 1, Seal: f.sealHash(t, 1), Checkpoint: anchorCheckpoint, Lease: id(0x31), Floors: floors}
	basis, ref := foreignRelease(t, holder, p)
	return OriginAnchor{Index: 2, First: 7, PreviousSeal: f.sealHash(t, 1), LastHash: f.ref(t, 6).SHA256, Basis: AnchorRelease, Ref: ref, Checkpoint: anchorCheckpoint}, basis
}

// foreignRelease encodes p as frame 2 of the holder stream.
func foreignRelease(t *testing.T, holder record.OriginStream, p record.SourceRelease) ([]byte, record.NormalRef) {
	t.Helper()
	basis, err := record.EncodeNormal(record.NormalRecord{Stream: holder, Sequence: 2, Operation: id(7), Creator: record.Launch{Node: holder.Origin, Incarnation: id(0x53)}, Payload: p})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(basis)
	if err != nil {
		t.Fatal(err)
	}
	return basis, ref
}

func TestVerifyOriginAnchorReleaseFields(t *testing.T) {
	f := newAnchorFixture(t)
	a, basis := f.copyReleased(t)
	r, err := record.DecodeNormal(basis)
	if err != nil {
		t.Fatal(err)
	}
	other := f.stream
	other.Origin, other.Journal = id(0x61), id(0x62)
	for name, edit := range map[string]func(*record.SourceRelease){
		"stream": func(p *record.SourceRelease) {
			p.Stream, p.Last.Stream, p.Last.Creator.Node = other, other, other.Origin
		},
		// Last keeps frame 6's hash, so only the Through rule can catch it.
		"through":    func(p *record.SourceRelease) { p.Through, p.Last.Sequence = 5, 5 },
		"index":      func(p *record.SourceRelease) { p.Index = 0 },
		"seal":       func(p *record.SourceRelease) { p.Seal[0] ^= 1 },
		"last hash":  func(p *record.SourceRelease) { p.Last.SHA256[0] ^= 1 },
		"checkpoint": func(p *record.SourceRelease) { p.Checkpoint[0] ^= 1 },
	} {
		t.Run(name, func(t *testing.T) {
			p := r.Payload.(record.SourceRelease)
			p.Floors = slices.Clone(p.Floors)
			edit(&p)
			frame, ref := foreignRelease(t, r.Stream, p)
			b := a
			b.Ref = ref
			if err := VerifyOriginAnchorBasis(b, f.stream, frame); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("mismatched %s accepted: %v", name, err)
			}
		})
	}
	if err := VerifyOriginAnchorBasis(a, other, basis); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("basis checked against another stream: %v", err)
	}
	b := a
	b.Ref.SHA256[0] ^= 1
	if err := VerifyOriginAnchorBasis(b, f.stream, basis); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("basis bytes that differ from the anchor ref accepted: %v", err)
	}
}

func TestOriginSourceCopyReleaseAnchor(t *testing.T) {
	for _, lowerRun := range []bool{true, false} {
		f := newAnchorFixture(t)
		a, basis := f.copyReleased(t)
		f.writeAnchor(t, a)
		if !lowerRun {
			f.unlinkFrames(t, 1, 6)
			f.unlink(t, originSealName(0), originSealName(1))
		}
		s, err := f.open()
		if err != nil {
			t.Fatalf("copy release (lower run %v): %v", lowerRun, err)
		}
		assertInstances(t, s.Instances(), []OriginInstance{{Index: 2, First: 7, Last: 9}})
		if err := VerifyOriginAnchorBasis(s.Anchors()[0], f.stream, basis); err != nil {
			t.Fatalf("foreign basis: %v", err)
		}
	}
	// With the boundary instance present, the opener alone checks rule 3.
	for name, edit := range map[string]func(*OriginAnchor){
		"previous seal": func(a *OriginAnchor) { a.PreviousSeal[0] ^= 1 },
		"last hash":     func(a *OriginAnchor) { a.LastHash[0] ^= 1 },
		"first":         func(a *OriginAnchor) { a.First = 8 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newAnchorFixture(t)
			a, _ := f.copyReleased(t)
			edit(&a)
			f.writeAnchor(t, a)
			if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("bad copy anchor accepted: %v", err)
			}
		})
	}
	// The last-hash check works on a remnant boundary instance too.
	f := newAnchorFixture(t)
	a, _ := f.copyReleased(t)
	a.LastHash[0] ^= 1
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 5)
	f.unlink(t, originSealName(0))
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("bad last hash on a remnant accepted: %v", err)
	}
}

// TestOriginSourceRefusesBoundaryGap: the lower run must end exactly at
// First-1 below a RELEASE anchor; here it ends at 3 and the suffix starts at 5,
// with frame 4 missing and every other check consistent.
func TestOriginSourceRefusesBoundaryGap(t *testing.T) {
	f := newAnchorFixture(t)
	for _, n := range []uint64{1, 2, 3, 5, 6} {
		f.frames[n] = originFrame(t, n)
		f.write(t, originName(n), f.frames[n])
	}
	sum := sha256.Sum256(bytes.Join([][]byte{f.frames[1], f.frames[2], f.frames[3]}, nil))
	seal := originSeal{index: 0, first: 1, last: 3, bytes: uint64(len(f.frames[1]) + len(f.frames[2]) + len(f.frames[3])), sha256: sum}
	f.write(t, originSealName(0), seal.encode())
	foreign := record.NormalRef{Stream: f.stream, Sequence: 2, Creator: record.Launch{Node: id(0x51), Incarnation: id(0x53)}, Kind: record.NormalSourceReleaseKind}
	foreign.Stream.Origin, foreign.Stream.Journal = id(0x51), id(0x52)
	f.writeAnchor(t, OriginAnchor{Index: 1, First: 5, PreviousSeal: sha256.Sum256(seal.encode()), LastHash: sha256.Sum256(originFrame(t, 4)), Basis: AnchorRelease, Ref: foreign, Checkpoint: anchorCheckpoint})
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("gap between lower run and RELEASE suffix accepted: %v", err)
	}
}

// TestOriginSourceRefusesBadSealLayout reaches two layout checks that other
// checks would otherwise mask.
func TestOriginSourceRefusesBadSealLayout(t *testing.T) {
	// A lower run that starts late must not start at the segment's first
	// sequence: here seal index 1 claims frames 1..3 with instance 0 absent.
	f := newAnchorFixture(t)
	for n := uint64(1); n <= 5; n++ {
		f.frames[n] = originFrame(t, n)
		f.write(t, originName(n), f.frames[n])
	}
	sum := sha256.Sum256(bytes.Join([][]byte{f.frames[1], f.frames[2], f.frames[3]}, nil))
	seal := originSeal{index: 1, first: 1, last: 3, bytes: uint64(len(f.frames[1]) + len(f.frames[2]) + len(f.frames[3])), sha256: sum}
	f.write(t, originSealName(1), seal.encode())
	foreign := record.NormalRef{Stream: f.stream, Sequence: 2, Creator: record.Launch{Node: id(0x51), Incarnation: id(0x53)}, Kind: record.NormalSourceReleaseKind}
	foreign.Stream.Origin, foreign.Stream.Journal = id(0x51), id(0x52)
	f.writeAnchor(t, OriginAnchor{Index: 2, First: 4, PreviousSeal: sha256.Sum256(seal.encode()), LastHash: sha256.Sum256(f.frames[3]), Basis: AnchorRelease, Ref: foreign, Checkpoint: anchorCheckpoint})
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("late run starting at the segment start accepted: %v", err)
	}
	// A seal above the contiguous top run is a stray, even if no frame count
	// disagrees.
	f = newAnchorFixture(t)
	f.append(t, f.mustOpen(t), 1, 8)
	stray := originSeal{index: 5, first: 4, last: 6, bytes: 1000}
	f.write(t, originSealName(5), stray.encode())
	if _, err := f.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("stray seal above the top run accepted: %v", err)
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
	// A lower run that reaches the suffix start overlaps the suffix. The
	// exact file count also rejects any overlap (the overlapping frames would
	// be counted twice), so the explicit RESYNC boundary rule is redundant
	// with it; this case passes through both and does not isolate the rule.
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
	r.First = 10
	r.Checkpoint[0] ^= 1
	if err := VerifyOriginAnchorBasis(r, f.stream, frame); err == nil {
		t.Fatal("resync basis with another checkpoint accepted")
	}
	// An INCREMENTAL policy never justifies a RESYNC anchor. (The codec already
	// forbids a checkpoint on INCREMENTAL, so the explicit policy check and the
	// checkpoint check are equivalent here.)
	policy.Policy, policy.Checkpoint, policy.Suffix = record.PolicyIncremental, nil, []record.StreamStart{}
	frame, err = record.EncodeNormal(record.NormalRecord{Stream: seqStream, Sequence: 3, Operation: id(7), Creator: record.Launch{Node: id(0x41), Incarnation: id(0x43)}, Payload: policy})
	if err != nil {
		t.Fatal(err)
	}
	if r.Ref, err = record.NormalReference(frame); err != nil {
		t.Fatal(err)
	}
	r.Checkpoint = anchorCheckpoint
	if err := VerifyOriginAnchorBasis(r, f.stream, frame); err == nil {
		t.Fatal("INCREMENTAL policy accepted as a RESYNC basis")
	}
	// A RELEASE anchor cannot be justified by a policy, nor RESYNC by a release.
	rel := r
	rel.Basis = AnchorRelease
	if err := VerifyOriginAnchorBasis(rel, f.stream, frame); err == nil {
		t.Fatal("policy accepted as a RELEASE basis")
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

// TestInspectOriginSourceSyncsNothing: LOCAL_VERIFY is read-only, including
// the seal and anchor files plan reads.
func TestInspectOriginSourceSyncsNothing(t *testing.T) {
	f := newAnchorFixture(t)
	f.writeAnchor(t, f.released(t))
	rec := &syncRecorder{Backend: f.sim, synced: map[string]int{}}
	if _, err := InspectOriginSource(f.ctx, rec, f.stream, f.limit); err != nil {
		t.Fatal(err)
	}
	if len(rec.synced) != 0 {
		t.Fatalf("inspection synced %v", rec.synced)
	}
}

// While somebody writes, whoever has an end gets its error and does not wait for the disk.
func TestOriginSourceIsLookedAtNoLongerThanAsked(t *testing.T) {
	f := newAnchorFixture(t)
	s := f.mustOpen(t)
	f.append(t, s, 1, 1)
	first := f.ref(t, 1)
	looks := map[string]func(context.Context) error{
		"LastFrame": func(ctx context.Context) error {
			got, err := s.LastFrame(ctx)
			if err == nil && *got != first {
				t.Errorf("%+v", got)
			}
			return err
		},
		"NextWithin": func(ctx context.Context) error {
			next, err := s.NextWithin(ctx)
			if err == nil && next != 2 {
				t.Errorf("next %d", next)
			}
			return err
		},
		"ErrWithin": func(ctx context.Context) error {
			broken, err := s.ErrWithin(ctx)
			if broken != nil {
				t.Error(broken)
			}
			return err
		},
	}
	for name, look := range looks {
		s.mu.Lock() // as an append does over its syncs
		ctx, end := context.WithTimeout(t.Context(), 10*time.Millisecond)
		if err := look(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s beside an append: %v", name, err)
		}
		end()
		s.mu.Unlock()
		if err := look(t.Context()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	s.err = errors.New("uncertain")
	if broken, err := s.ErrWithin(t.Context()); err != nil || broken == nil {
		t.Errorf("%v, %v", broken, err)
	}
}
