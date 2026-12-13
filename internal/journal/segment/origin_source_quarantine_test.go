package segment

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// suffixFixture appends complete frames 1..complete on a simulator whose
// unsynced namespace changes are lost on crash, and optionally leaves a
// partial frame complete+1 behind (synced, as a crash after a short write).
func suffixFixture(t *testing.T, complete uint64, torn bool) (*vfs.Simulator, record.OriginStream, []byte) {
	t.Helper()
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	s, err := OpenOriginSource(ctx, sim, stream, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= complete; n++ {
		if _, err := s.Append(ctx, tornFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	if !torn {
		return sim, stream, nil
	}
	partial := tornFrame(t, complete+1)
	partial = partial[:len(partial)/2]
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(complete+1), partial)
	if err := sim.SyncDir(ctx, OriginDirectory(stream)); err != nil {
		t.Fatal(err)
	}
	return sim, stream, partial
}

func refsOf(t *testing.T, from, to uint64) []record.NormalRef {
	t.Helper()
	var out []record.NormalRef
	for n := from; n <= to; n++ {
		ref, err := record.NormalReference(tornFrame(t, n))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ref)
	}
	return out
}

func allowSuffix(context.Context, []record.NormalRef, *record.TornTail) error { return nil }

func TestOriginReadLocalListsFramesAndTornWithoutChange(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := suffixFixture(t, 3, true)
	got, err := ReadOriginLocal(ctx, sim, stream, OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if got.First != 1 || len(got.Frames) != 3 || got.Torn == nil || *got.Torn != sealedTorn(stream, 4, partial) || got.Sealed != 0 {
		t.Fatalf("local = first %d frames %d torn %+v sealed %d", got.First, len(got.Frames), got.Torn, got.Sealed)
	}
	for i, f := range got.Frames {
		if string(f) != string(tornFrame(t, uint64(i+1))) {
			t.Fatalf("frame %d differs", i+1)
		}
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(4), partial)
}

func TestOriginQuarantineSuffixPreservesFramesAndTornAndContinues(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := suffixFixture(t, 5, true)
	torn := sealedTorn(stream, 6, partial)
	q := SuffixQuarantine{From: 4, Frames: refsOf(t, 4, 5), Torn: &torn, Authorize: allowSuffix}
	if _, err := QuarantineOriginSuffix(ctx, sim, stream, q); err != nil {
		t.Fatal(err)
	}
	sim.Crash() // everything the call reported must already be durable
	for n := uint64(4); n <= 5; n++ {
		assertFrameBytes(t, sim, SuffixEvidencePath(q.Frames[n-4]), tornFrame(t, n))
	}
	assertFrameBytes(t, sim, SuffixTornEvidencePath(torn), partial)
	for n := uint64(4); n <= 6; n++ {
		if _, err := sim.Stat(ctx, OriginDirectory(stream)+"/"+originName(n)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("frame %d still in the stream directory: %v", n, err)
		}
	}
	s, err := OpenOriginSource(ctx, sim, stream, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	// The stream continues at From under a new creator; old refs are kept.
	next := originFixture()
	next.Sequence, next.Creator.Incarnation = 4, id(99)
	next.Payload = record.NormalFrontier{Stream: next.Stream, Received: 3, Durable: 3}
	b, err := record.EncodeNormal(next)
	if err != nil {
		t.Fatal(err)
	}
	if ref, err := s.Append(ctx, b); err != nil || ref.Sequence != 4 {
		t.Fatalf("continue: %+v %v", ref, err)
	}
}

func TestOriginQuarantineSuffixTornOnlyAndFramesOnly(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := suffixFixture(t, 2, true)
	torn := sealedTorn(stream, 3, partial)
	if s, err := QuarantineOriginSuffix(ctx, sim, stream, SuffixQuarantine{From: 3, Torn: &torn, Authorize: allowSuffix}); err != nil || s.next != 3 {
		t.Fatalf("torn only: %v", err)
	}
	sim, stream, _ = suffixFixture(t, 4, false)
	if s, err := QuarantineOriginSuffix(ctx, sim, stream, SuffixQuarantine{From: 2, Frames: refsOf(t, 2, 4), Authorize: allowSuffix}); err != nil || s.next != 2 {
		t.Fatalf("frames only: %v", err)
	}
}

// TestOriginQuarantineSuffixRefusals: each refusal leaves every file where
// it was.
func TestOriginQuarantineSuffixRefusals(t *testing.T) {
	ctx := context.Background()
	deny := func(context.Context, []record.NormalRef, *record.TornTail) error { return errors.New("no authority") }
	wrong := refsOf(t, 3, 4)
	wrong[1].SHA256[0] ^= 1
	for name, q := range map[string]SuffixQuarantine{
		"no-authorize":   {From: 3, Frames: refsOf(t, 3, 4)},
		"denied":         {From: 3, Frames: refsOf(t, 3, 4), Authorize: deny},
		"wrong-bytes":    {From: 3, Frames: wrong, Authorize: allowSuffix},
		"not-a-suffix":   {From: 3, Frames: refsOf(t, 3, 3), Authorize: allowSuffix},
		"past-the-end":   {From: 3, Frames: refsOf(t, 3, 5), Authorize: allowSuffix},
		"empty":          {From: 3, Authorize: allowSuffix},
		"wrong-sequence": {From: 2, Frames: refsOf(t, 3, 4), Authorize: allowSuffix},
		"missing-torn":   {From: 5, Torn: &record.TornTail{Sequence: 5, Length: 1}, Authorize: allowSuffix},
	} {
		t.Run(name, func(t *testing.T) {
			sim, stream, _ := suffixFixture(t, 4, false)
			if q.Torn != nil {
				q.Torn.Stream = stream
			}
			if _, err := QuarantineOriginSuffix(ctx, sim, stream, q); !errors.Is(err, ErrSuffixRefused) {
				t.Fatalf("err = %v, want ErrSuffixRefused", err)
			}
			for n := uint64(1); n <= 4; n++ {
				assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(n), tornFrame(t, n))
			}
			if _, err := sim.Stat(ctx, SuffixEvidenceDirectory(stream)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("evidence tree created on refusal: %v", err)
			}
		})
	}
}

// TestOriginQuarantineSuffixRefusesSealedFrames: a divergent frame inside a
// sealed instance cannot leave without breaking the seal digest.
func TestOriginQuarantineSuffixRefusesSealedFrames(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	limit := OriginLimits{Instance: Limits{Segments: 2, Bytes: 64 << 10}, Instances: 4}
	s, err := OpenRollingOriginSource(ctx, sim, stream, limit)
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= 3; n++ {
		if _, err := s.Append(ctx, tornFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := QuarantineOriginSuffix(ctx, sim, stream, SuffixQuarantine{Limits: limit, From: 2, Frames: refsOf(t, 2, 3), Authorize: allowSuffix}); !errors.Is(err, ErrSuffixRefused) {
		t.Fatalf("sealed frame quarantined: %v", err)
	}
	if s, err := QuarantineOriginSuffix(ctx, sim, stream, SuffixQuarantine{Limits: limit, From: 3, Frames: refsOf(t, 3, 3), Authorize: allowSuffix}); err != nil || s.next != 3 {
		t.Fatalf("open-instance frame: %v", err)
	}
}

// failRename fails the n-th Rename (counting from 1) without performing it.
type failRename struct {
	Backend
	n, calls int
}

var errInjected = errors.New("injected crash")

func (b *failRename) Rename(ctx context.Context, from, to string) error {
	if b.calls++; b.calls == b.n {
		return errInjected
	}
	return b.Backend.Rename(ctx, from, to)
}

// TestOriginQuarantineSuffixCrashAtEveryRename: a crash before each rename
// (unsynced namespace changes lost) leaves the stream a contiguous prefix
// that reopens, and the retry completes from whichever copies exist.
func TestOriginQuarantineSuffixCrashAtEveryRename(t *testing.T) {
	ctx := context.Background()
	for n := 1; n <= 4; n++ {
		sim, stream, partial := suffixFixture(t, 5, true)
		torn := sealedTorn(stream, 6, partial)
		q := SuffixQuarantine{From: 3, Frames: refsOf(t, 3, 5), Torn: &torn, Authorize: allowSuffix}
		if _, err := QuarantineOriginSuffix(ctx, &failRename{Backend: sim, n: n}, stream, q); !errors.Is(err, errInjected) {
			t.Fatalf("rename %d: %v", n, err)
		}
		sim.Crash()
		if n > 1 {
			// Only complete frames remain: the stream reopens as a prefix.
			if _, err := InspectOriginSource(ctx, sim, stream, OriginLimits{}); err != nil {
				t.Fatalf("rename %d: stream after crash: %v", n, err)
			}
		}
		s, err := QuarantineOriginSuffix(ctx, sim, stream, q)
		if err != nil || s.next != 3 {
			t.Fatalf("rename %d: retry: %v", n, err)
		}
		for i, ref := range q.Frames {
			assertFrameBytes(t, sim, SuffixEvidencePath(ref), tornFrame(t, uint64(3+i)))
		}
		assertFrameBytes(t, sim, SuffixTornEvidencePath(torn), partial)
	}
}

// TestOriginQuarantineSuffixRefusesExistingEvidenceTarget: a second rejoin
// that finds byte-identical frames at the same sequences (same evidence
// names) refuses rather than overwrite or drop either copy.
func TestOriginQuarantineSuffixRefusesExistingEvidenceTarget(t *testing.T) {
	ctx := context.Background()
	sim, stream, _ := suffixFixture(t, 3, false)
	refs := refsOf(t, 3, 3)
	if err := mkdirPrivate(ctx, sim, SuffixEvidenceDirectory(stream), ErrSuffixRefused); err != nil {
		t.Fatal(err)
	}
	writeRaw(t, sim, SuffixEvidencePath(refs[0]), tornFrame(t, 3))
	if _, err := QuarantineOriginSuffix(ctx, sim, stream, SuffixQuarantine{From: 3, Frames: refs, Authorize: allowSuffix}); !errors.Is(err, ErrSuffixRefused) {
		t.Fatalf("existing evidence target: %v", err)
	}
	for n := uint64(1); n <= 3; n++ {
		assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(n), tornFrame(t, n))
	}
}
