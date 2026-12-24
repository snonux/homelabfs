package closurestore

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Only sealed instances are archived; a second checkpoint reuses the first
// one's artifacts without reading the stream; coverage ends at the last seal.
func TestArchiveCoversSealedInstances(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	first, _, _ := f.s.Current()
	if a := first.Manifest.Archive; len(a) != 2 || a[0].First != 1 || a[1].Last != 6 || a[1].FirstIndex != 1 {
		t.Fatalf("archive %+v", a)
	}
	for through, ok := range map[uint64]bool{0: false, 1: true, 6: true, 7: false, 8: false} {
		if err := f.s.VerifyArchive(t.Context(), testStream, 1, through); (err == nil) != ok || err != nil && !errors.Is(err, ErrRefused) {
			t.Errorf("through %d: %v", through, err)
		}
	}
	other := testStream
	other.Journal = id(60)
	if err := f.s.VerifyArchive(t.Context(), other, 1, 1); !errors.Is(err, ErrRefused) {
		t.Fatalf("a stream no checkpoint lists: %v", err)
	}
	f.append(3)
	refs, err := f.s.Archive(t.Context(), testStream, onlyNew{f.src})
	if err != nil || len(refs) != 3 || !slices.Equal(refs[:2], first.Manifest.Archive) {
		t.Fatalf("%+v, %v", refs, err)
	}
}

// onlyNew fails when an instance that is archived already is read again.
type onlyNew struct{ *segment.OriginSource }

func (o onlyNew) SealedInstance(ctx context.Context, index int) (segment.SealedInstance, error) {
	if index < 2 {
		return segment.SealedInstance{}, errInjected
	}
	return o.OriginSource.SealedInstance(ctx, index)
}

// After a trim the newest checkpoint no longer names the old instances: the
// proof takes them from its predecessors.
func TestVerifyArchiveWalksTheChain(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	first, _, _ := f.s.Current()
	f.append(6)
	publish := func(from int) error {
		refs, err := f.s.Archive(t.Context(), testStream, f.src)
		if err != nil {
			t.Fatal(err)
		}
		baseline, err := f.s.Put(t.Context(), []byte{byte(from), 1})
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.s.Publish(t.Context(), f.manifest(baseline, refs[from:]), nil)
		return err
	}
	if err := publish(2); err != nil {
		t.Fatal(err)
	}
	f.open()
	if err := f.s.VerifyArchive(t.Context(), testStream, 1, 12); err != nil {
		t.Fatal(err)
	}
	for through, want := range map[uint64]bool{3: true, 12: true, 13: false} {
		if ok, err := f.s.Archived(t.Context(), testStream, through); err != nil || ok != want {
			t.Fatalf("archived through %d: %v, %v", through, ok, err)
		}
	}
	if c, err := f.s.Checkpoint(t.Context(), first.Digest); err != nil || c.Digest != first.Digest {
		t.Fatalf("the predecessor: %v", err)
	}
	// Without the predecessor's part there is a gap, never a proof.
	if err := f.w.Unlink(t.Context(), f.s.dir+"/"+manifestName(first.Digest)); err != nil {
		t.Fatal(err)
	}
	if err := f.s.VerifyArchive(t.Context(), testStream, 1, 12); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a missing predecessor: %v", err)
	}
	g := newFixture(t, vfs.Config{}, 13)
	f = g
	if err := publish(1); err != nil {
		t.Fatal(err)
	}
	if err := f.s.VerifyArchive(t.Context(), testStream, 1, 12); !errors.Is(err, ErrRefused) {
		t.Fatalf("a gap at the anchor: %v", err)
	}
}

// A checkpoint that names another frame at its cut disproves the archive.
func TestVerifyArchiveChecksTheCut(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 6)
	f.append(1) // seals 4..6
	refs, err := f.s.Archive(t.Context(), testStream, f.src)
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := f.s.Put(t.Context(), []byte("b"))
	if err != nil {
		t.Fatal(err)
	}
	m := f.manifest(baseline, refs)
	m.Sources[0].Through = 6
	last := *m.Sources[0].Last
	last.Sequence = 6
	m.Sources[0].Last = &last
	if _, err := f.s.Publish(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.s.VerifyArchive(t.Context(), testStream, 1, 6); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("another frame at the cut: %v", err)
	}
}

// publishEdited publishes a checkpoint of the whole stream after edit.
func (f *fixture) publishEdited(edit func(*record.ClosureCheckpoint)) {
	f.t.Helper()
	refs, err := f.s.Archive(f.t.Context(), testStream, f.src)
	if err != nil {
		f.t.Fatal(err)
	}
	baseline, err := f.s.Put(f.t.Context(), []byte("b"))
	if err != nil {
		f.t.Fatal(err)
	}
	m := f.manifest(baseline, refs)
	edit(&m)
	if _, err := f.s.Publish(f.t.Context(), m, nil); err != nil {
		f.t.Fatal(err)
	}
}

// The proof ends at the checkpoint's cut, starts at its anchor, and holds a
// reference to the bounds its artifact really has.
func TestVerifyArchiveHoldsReferencesToTheirBytes(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	f.publishEdited(func(m *record.ClosureCheckpoint) {
		last, err := record.NormalReference(frame(t, testStream, 5))
		if err != nil {
			t.Fatal(err)
		}
		m.Sources[0].Through, m.Sources[0].Last = 5, &last
	})
	if err := f.s.VerifyArchive(t.Context(), testStream, 1, 5); err != nil {
		t.Fatal(err)
	}
	if err := f.s.VerifyArchive(t.Context(), testStream, 1, 6); !errors.Is(err, ErrRefused) {
		t.Fatalf("past the cut: %v", err)
	}
	f = newFixture(t, vfs.Config{}, 7)
	f.publishEdited(func(m *record.ClosureCheckpoint) { m.Sources[0].Anchor = 4 })
	for from, ok := range map[uint64]bool{0: false, 1: false, 3: false, 4: true, 5: true, 6: true, 7: false} {
		if err := f.s.VerifyArchive(t.Context(), testStream, from, 6); (err == nil) != ok || err != nil && !errors.Is(err, ErrRefused) {
			t.Errorf("frames %d to 6 of a chain from 4: %v", from, err)
		}
	}
	f = newFixture(t, vfs.Config{}, 7)
	f.publishEdited(func(m *record.ClosureCheckpoint) { m.Archive = m.Archive[:1]; m.Archive[0].Last = 6 })
	if err := f.s.VerifyArchive(t.Context(), testStream, 1, 6); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a reference past its artifact: %v", err)
	}
	f.open()
	if _, err := f.s.Archive(t.Context(), testStream, f.src); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a wrong reference reused: %v", err)
	}
}

// The proof reads the archives of its range only: damage below it, which an
// earlier proof was for, does not count.
func TestVerifyArchiveReadsItsRange(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 10)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, _, _ := f.s.Current()
	name := artifactName(c.Manifest.Archive[0].Artifact.SHA256)
	raw, err := f.s.read(t.Context(), name, 0, MaxArtifact)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	f.overwrite(name, raw)
	for from, ok := range map[uint64]bool{3: false, 4: true, 5: true} {
		if err := f.s.VerifyArchive(t.Context(), testStream, from, 9); (err == nil) != ok || err != nil && !errors.Is(err, ErrCorrupt) {
			t.Errorf("from %d: %v", from, err)
		}
	}
}

// Two checkpoints of one chain that name different frames at a cut, or
// different archives of one instance, disprove each other.
func TestVerifyArchiveComparesTheChain(t *testing.T) {
	for name, edit := range map[string]func(f *fixture, m *record.ClosureCheckpoint){
		"frame": func(f *fixture, m *record.ClosureCheckpoint) {
			last := *m.Sources[0].Last
			last.SHA256[0] ^= 1
			m.Sources[0].Last = &last
		},
		"archive": func(f *fixture, m *record.ClosureCheckpoint) {
			other, err := f.s.Put(t.Context(), []byte("another archive"))
			if err != nil {
				t.Fatal(err)
			}
			m.Archive[1].Artifact = other
		},
	} {
		f := newFixture(t, vfs.Config{}, 7)
		if err := f.checkpoint(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.publishEdited(func(m *record.ClosureCheckpoint) {
			edit(f, m)
			m.Archive = m.Archive[1:] // so the proof needs the predecessor
		})
		if err := f.s.VerifyArchive(t.Context(), testStream, 1, 3); !errors.Is(err, ErrCorrupt) {
			t.Errorf("another %s: %v", name, err)
		}
	}
}

// Archives that overlap prove no range: one of the two is wrong.
func TestOverlappingArchivesAreNotContiguous(t *testing.T) {
	refs := []record.ArchiveRef{{First: 1, Last: 3}, {First: 3, Last: 6}}
	if contiguous(refs, 2, 6) || !contiguous(refs, 2, 3) {
		t.Fatal("overlap")
	}
}

// lowerOnly shows a source's instances as an interrupted trim leaves them: the
// first one below the anchor, whole.
type lowerOnly struct{ *segment.OriginSource }

func (l lowerOnly) LowerInstances() []segment.OriginInstance { return l.OriginSource.Instances()[:1] }
func (l lowerOnly) Instances() []segment.OriginInstance      { return l.OriginSource.Instances()[1:] }

// Whole instances below the anchor are archived too, first.
func TestArchiveIncludesLowerInstances(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	refs, err := f.s.Archive(t.Context(), testStream, lowerOnly{f.src})
	if err != nil || len(refs) != 2 || refs[0].First != 1 || refs[1].First != 4 {
		t.Fatalf("%+v, %v", refs, err)
	}
}

// The archive format refuses every unknown or damaged part, also one whose
// artifact digest was made to match.
func TestDecodeArchiveFailsClosed(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	refs, err := f.s.Archive(t.Context(), testStream, f.src)
	if err != nil {
		t.Fatal(err)
	}
	good, err := f.s.Get(t.Context(), refs[0].Artifact)
	if err != nil {
		t.Fatal(err)
	}
	in, frames, err := DecodeArchive(testStream, good)
	if err != nil || in.First != 1 || in.Last != 3 || len(frames) != 3 {
		t.Fatalf("%+v, %v", in, err)
	}
	other := testStream
	other.Origin = id(50)
	if _, _, err := DecodeArchive(other, good); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("another stream: %v", err)
	}
	edit := func(f func(b []byte)) []byte { b := slices.Clone(good); f(b); return b }
	for name, b := range map[string][]byte{
		"empty": nil, "header only": good[:archivePrefix], "short": good[:len(good)-1], "long": append(slices.Clone(good), 0),
		"magic": edit(func(b []byte) { b[0]++ }), "version": edit(func(b []byte) { b[11]++ }), "reserved": edit(func(b []byte) { b[15]++ }),
		"seal version": edit(func(b []byte) { b[archiveHeader+11]++ }), "first": edit(func(b []byte) { b[archiveHeader+31]++ }),
		"last": edit(func(b []byte) { b[archiveHeader+39]++ }), "bytes": edit(func(b []byte) { b[archiveHeader+47]-- }),
		"frame": edit(func(b []byte) { b[archivePrefix+100]++ }),
	} {
		if _, _, err := DecodeArchive(testStream, b); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What the store publishes is what the E5 stage holder serves: the same
// lengths, digests and chunk roots.
func TestArtifactsAreStageable(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, _, _ := f.s.Current()
	parts := map[string][]byte{}
	for _, ref := range artifacts(c.Manifest) {
		data, err := f.s.Get(t.Context(), ref)
		if err != nil {
			t.Fatal(err)
		}
		parts[ref.Name] = data
	}
	if _, err := receiver.NewStageHolder(c.Object, parts); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, int(record.ClosureChunkSize)+5)
	ref, err := f.s.Put(t.Context(), big)
	if err != nil {
		t.Fatal(err)
	}
	m := c.Manifest
	m.Baseline, parts[ref.Name] = ref, big
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.NewStageHolder(raw, parts); err != nil {
		t.Fatalf("two chunks: %v", err)
	}
}

// ToArchive is exactly what Archive then writes, and nothing for what is archived.
func TestToArchive(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	need := func(when string, want uint64) {
		t.Helper()
		if got, err := f.s.ToArchive(testStream, f.src); err != nil || got != want {
			t.Errorf("%s: %d bytes, %v, want %d", when, got, err, want)
		}
	}
	before, err := f.s.ToArchive(testStream, f.src)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := f.s.Archive(t.Context(), testStream, f.src)
	if err != nil || len(refs) != 2 {
		t.Fatalf("%+v %v", refs, err)
	}
	if wrote := refs[0].Artifact.Length + refs[1].Artifact.Length; before != wrote {
		t.Errorf("%d bytes announced, %d written", before, wrote)
	}
	need("archived", 0)
	f.append(3)
	if got, err := f.s.ToArchive(testStream, f.src); err != nil || got == 0 {
		t.Errorf("a new instance: %d %v", got, err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ToArchive(testStream, f.src); err == nil {
		t.Error("a closed store answers")
	}
}

// An artifact that an attempt left behind is found by its hash, one that is damaged or missing
// is not, and nothing is written. Each instance is read once.
func TestFindArchived(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 10)
	refs, err := f.s.Archive(t.Context(), testStream, f.src)
	if err != nil || len(refs) != 3 {
		t.Fatalf("%+v %v", refs, err)
	}
	file := func(n int) string { return f.s.dir + "/" + artifactName(refs[n].Artifact.SHA256) }
	if err := f.s.b.Unlink(t.Context(), file(1)); err != nil {
		t.Fatal(err)
	}
	d, err := f.s.b.Open(t.Context(), file(2), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.WriteAt(t.Context(), []byte{0xff}, 150); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(d.Sync(t.Context()), d.Close(), f.s.Close()); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), f.s.b, f.s.cluster, f.s.closure)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	all := refs[0].Artifact.Length + refs[1].Artifact.Length + refs[2].Artifact.Length
	if got, err := s.ToArchive(testStream, f.src); err != nil || got != all {
		t.Fatalf("before: %d %v, want %d", got, err, all)
	}
	src := &countingReads{OriginSource: f.src}
	for range 2 {
		if err := s.FindArchived(t.Context(), testStream, src); err != nil {
			t.Fatal(err)
		}
		if got, err := s.ToArchive(testStream, f.src); err != nil || got != all-refs[0].Artifact.Length {
			t.Errorf("after: %d %v", got, err)
		}
	}
	if src.reads != 3 {
		t.Errorf("%d reads of 3 instances", src.reads)
	}
	if err := s.b.Unlink(t.Context(), file(2)); err != nil {
		t.Fatal(err)
	}
	if again, err := s.Archive(t.Context(), testStream, f.src); err != nil || !slices.Equal(again, refs) {
		t.Errorf("%+v %v", again, err)
	}
}

type countingReads struct {
	*segment.OriginSource
	reads int
}

func (c *countingReads) SealedInstance(ctx context.Context, index int) (segment.SealedInstance, error) {
	c.reads++
	return c.OriginSource.SealedInstance(ctx, index)
}
