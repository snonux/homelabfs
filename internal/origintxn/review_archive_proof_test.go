package origintxn

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The second instance can have a valid seal and a valid reference, with
// only its last frame differing. The mixed facts and the journal stay put.
func TestReviewMixedArchiveDifferentHistory(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, in := mixedRecover(t, w)
	var s closure.Stream
	for _, candidate := range v.Streams {
		if len(candidate.Frames) > len(s.Frames) {
			s = candidate
		}
	}
	if len(s.Frames) < 5 {
		t.Fatalf("need five frames, got %d", len(s.Frames))
	}
	s.Frames = slices.Clone(s.Frames[:5])
	one, two := reviewArchivePair(t, v, s)
	in.Checkpoint = reviewArchiveCapture(t, v, r, one.ref, two.ref)
	in.Archives = map[record.ArtifactRef][]byte{one.ref.Artifact: one.data, two.ref.Artifact: two.data}
	if got, err := Recover(in); err != nil || got.Baseline() != r.Baseline() {
		t.Fatalf("two complete instances: %v", err)
	}
	f, err := record.DecodeNormal(s.Frames[3])
	if err != nil {
		t.Fatal(err)
	}
	f.Payload = record.OriginSeal{Segment: id(88), First: 3, Last: 3, Bytes: 1, SHA256: record.Hash{1}}
	s.Frames[3], err = record.EncodeNormal(f)
	if err != nil {
		t.Fatal(err)
	}
	same, other := reviewArchivePair(t, v, s)
	if same.ref != one.ref || other.ref == two.ref {
		t.Fatal("wanted a different history in the second instance alone")
	}
	in.Checkpoint = reviewArchiveCapture(t, v, r, same.ref, other.ref)
	in.Archives = nil
	if _, err := Recover(in); err != nil {
		t.Fatalf("metadata only: %v", err)
	}
	in.Archives = map[record.ArtifactRef][]byte{same.ref.Artifact: same.data, other.ref.Artifact: other.data}
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Fatalf("same positions, different history: %v", err)
	}
	in.Checkpoint = reviewArchiveCapture(t, v, r, one.ref, two.ref)
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Fatalf("equal count, different set: %v", err)
	}
}

func reviewArchiveCapture(t *testing.T, v closure.View, r *Recovered, refs ...record.ArchiveRef) *record.MixedClosureCheckpoint {
	t.Helper()
	meta := mixedMeta()
	meta.Archive = refs
	cp, err := closure.CaptureMixed(v, meta, r.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	return &cp
}

type reviewArchive struct {
	ref  record.ArchiveRef
	data []byte
}

func reviewArchivePair(t *testing.T, v closure.View, s closure.Stream) (reviewArchive, reviewArchive) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, segment.OriginDirectory(s.Stream)), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	disk, err := vfs.NewOS(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := disk.Close(); err != nil {
			t.Error(err)
		}
	}()
	src, err := segment.OpenRollingOriginSource(ctx, disk, s.Stream, segment.OriginLimits{Instance: segment.Limits{Segments: 2}, Instances: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, frame := range s.Frames {
		if _, err := src.Append(ctx, frame); err != nil {
			t.Fatal(err)
		}
	}
	store, err := closurestore.Open(ctx, disk, v.Authority.Cluster, v.Authority.Closure)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	refs, err := store.Archive(ctx, s.Stream, src)
	if err != nil || len(refs) != 2 {
		t.Fatalf("archive: %d %v", len(refs), err)
	}
	var out [2]reviewArchive
	for i, a := range refs {
		raw, err := store.Get(ctx, a.Artifact)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = reviewArchive{a, raw}
	}
	return out[0], out[1]
}

// Both streams are listed. The archive is genuine and either source range
// can accommodate it. Only the identity in the archive distinguishes them.
func TestReviewMixedArchiveOtherListedStream(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, in := mixedRecover(t, w)
	var src, other closure.Stream
	for _, s := range v.Streams {
		switch {
		case len(s.Frames) >= 5 && len(src.Frames) == 0:
			src = s
		case len(s.Frames) >= 2:
			other = s
		}
	}
	if len(src.Frames) < 5 || len(other.Frames) < 2 {
		t.Fatal("need two nonempty streams")
	}
	src.Frames = src.Frames[:5]
	first, _ := reviewArchivePair(t, v, src)
	first.ref.Stream = other.Stream
	in.Checkpoint = reviewArchiveCapture(t, v, r, first.ref)
	if _, err := Recover(in); err != nil {
		t.Fatalf("metadata only: %v", err)
	}
	in.Archives = map[record.ArtifactRef][]byte{first.ref.Artifact: first.data}
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Fatalf("different stream at same range: %v", err)
	}
}

// A second sealed end of the same stream must not hide a conflict in
// the first end at one of the archived positions.
func TestReviewMixedArchiveContradictoryEnds(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, in := mixedRecover(t, w)
	for _, s := range v.Streams {
		if len(s.Frames) < 5 || s.Stream.Origin != v.Authority.Sequencer.Node {
			continue
		}
		s.Frames = s.Frames[:5]
		one, two := reviewArchivePair(t, v, s)
		in.Checkpoint = reviewArchiveCapture(t, v, r, one.ref, two.ref)
		in.Archives = map[record.ArtifactRef][]byte{one.ref.Artifact: one.data, two.ref.Artifact: two.data}
		if _, err := Recover(in); err != nil {
			t.Fatal(err)
		}
		for i := range in.Witnesses {
			d := &in.Witnesses[i].Disk
			for j, e := range d.Ends {
				if e.Stream != s.Stream {
					continue
				}
				d.Ends = append(d.Ends, e)
				d.Ends[j].Frames = maps.Clone(e.Frames)
				f, err := record.DecodeNormal(s.Frames[1])
				if err != nil {
					t.Fatal(err)
				}
				f.Payload = record.OriginSeal{Segment: id(89), First: 1, Last: 1, Bytes: 1, SHA256: record.Hash{1}}
				raw, err := record.EncodeNormal(f)
				if err != nil {
					t.Fatal(err)
				}
				d.Ends[j].Frames[2], err = record.NormalReference(raw)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := Recover(in); err == nil {
					t.Fatal("the last sealed end hid a different archived frame at sequence two")
				}
				return
			}
		}
	}
	t.Fatal("no suitable sequencer stream")
}
