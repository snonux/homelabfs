package fsservice

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

func mixedArchive(t *testing.T, v closure.View, s closure.Stream) (record.ArchiveRef, []byte) {
	t.Helper()
	s.Frames = s.Frames[:2]
	refs, data := mixedArchiveInstances(t, v, s, 1)
	if len(refs) != 1 {
		t.Fatalf("archive: %v", refs)
	}
	return refs[0], data[refs[0].Artifact]
}

func mixedArchiveInstances(t *testing.T, v closure.View, s closure.Stream, size int) ([]record.ArchiveRef, map[record.ArtifactRef][]byte) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, segment.OriginDirectory(s.Stream)), 0700); err != nil {
		t.Fatal(err)
	}
	disk, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := disk.Close(); err != nil {
			t.Error(err)
		}
	}()
	src, err := segment.OpenRollingOriginSource(t.Context(), disk, s.Stream, segment.OriginLimits{
		Instance: segment.Limits{Segments: size, Bytes: 1 << 20}, Instances: len(s.Frames) + 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range s.Frames {
		if _, err := src.Append(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
	}
	return readMixedArchives(t, v, s.Stream, disk, src)
}

func readMixedArchives(t *testing.T, v closure.View, stream record.OriginStream, disk *vfs.OS, src *segment.OriginSource) ([]record.ArchiveRef, map[record.ArtifactRef][]byte) {
	t.Helper()
	store, err := closurestore.Open(t.Context(), disk, v.Authority.Cluster, v.Authority.Closure)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	refs, err := store.Archive(t.Context(), stream, src)
	if err != nil {
		t.Fatal(err)
	}
	data := make(map[record.ArtifactRef][]byte)
	for _, a := range refs {
		data[a.Artifact], err = store.Get(t.Context(), a.Artifact)
		if err != nil {
			t.Fatal(err)
		}
	}
	return refs, data
}

func archiveView(t *testing.T) (TransactionRecovery, closure.View, *TransactionHistory) {
	t.Helper()
	return archiveViewOf(t, openTx(t, nil, nil))
}

func archiveViewOf(t *testing.T, f *txFixture) (TransactionRecovery, closure.View, *TransactionHistory) {
	t.Helper()
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatal(out)
	}
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	v := checkpointEvidence(t, f, &in)
	h, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return in, v, h
}

func archivedRecovery(t *testing.T) (TransactionRecovery, record.ArchiveRef, []byte) {
	t.Helper()
	in, v, h := archiveView(t)
	for _, s := range v.Streams {
		if len(s.Frames) < 2 {
			continue
		}
		a, data := mixedArchive(t, v, s)
		m := look5cCheckpoint(h.Baseline()).Manifest
		meta := closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers, Archive: []record.ArchiveRef{a}}
		cp, err := closure.CaptureMixed(v, meta, h.recovered.CheckpointFacts(v.Cut))
		if err != nil {
			t.Fatal(err)
		}
		in.Evidence.Checkpoint = &cp
		return in, a, data
	}
	t.Fatal("no two frames to roll")
	return in, record.ArchiveRef{}, nil
}

func TestMixedCheckpointArchiveBytes(t *testing.T) {
	in, a, data := archivedRecovery(t)
	cp := in.Evidence.Checkpoint
	in.Evidence.Archives = map[record.ArtifactRef][]byte{a.Artifact: data}
	if _, err := RecoverTransactions(t.Context(), in); err != nil {
		t.Fatalf("real archive: %v", err)
	}
	for _, what := range []string{"missing", "extra", "damaged", "wrong index", "wrong range", "no checkpoint"} {
		t.Run(what, func(t *testing.T) {
			ev := in.Evidence
			ev.Archives = map[record.ArtifactRef][]byte{a.Artifact: data}
			cp.Manifest.Archive[0] = a
			switch what {
			case "missing":
				delete(ev.Archives, a.Artifact)
			case "extra":
				ev.Archives[record.ArtifactRef{}] = data
			case "damaged":
				ev.Archives[a.Artifact] = data[:len(data)-1]
			case "wrong index":
				cp.Manifest.Archive[0].FirstIndex, cp.Manifest.Archive[0].LastIndex = 1, 1
			case "wrong range":
				cp.Manifest.Archive[0].Last++
			case "no checkpoint":
				ev.Checkpoint = nil
			}
			if _, err := record.EncodeMixedClosureCheckpoint(*cp); err != nil {
				t.Fatal(err)
			}
			trial := in
			trial.Evidence = ev
			if _, err := RecoverTransactions(t.Context(), trial); !errors.Is(err, fsapi.Stale) {
				t.Errorf("archive mismatch: %v", err)
			}
		})
	}
}
