package daemoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

func scanJournal(t *testing.T) (*vfs.OS, string, record.NormalAuthority, record.OriginStream) {
	t.Helper()
	root := t.TempDir()
	journal, err := vfs.NewOS(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	stream := record.OriginStream{Cluster: uuidN(1), Volume: uuidN(2), Generation: uuidN(3), Configuration: uuidN(4), Epoch: 1, Origin: uuidN(5), Journal: uuidN(6)}
	a := record.NormalAuthority{Cluster: stream.Cluster, Volumes: []record.NormalVolume{{Volume: stream.Volume, Generation: stream.Generation, Configuration: stream.Configuration, Epoch: 1}}}
	dir := filepath.Join(root, segment.OriginDirectory(stream))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return journal, dir, a, stream
}

func TestOrderedRestartReadOnlyScan(t *testing.T) {
	journal, dir, a, stream := scanJournal(t)
	prev := record.Launch{Node: stream.Origin, Incarnation: uuidN(99)}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: uuidN(101), Creator: prev, Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(1)), raw, 0600); err != nil {
		t.Fatal(err)
	}
	second := nextFrame(t, stream, 2)[:10]
	name := filepath.Join(dir, segment.FrameName(2))
	if err := os.WriteFile(name, second, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := orderedRestart(journal, uuidN(7), segment.OriginLimits{})
	ctx := t.Context()
	if _, err := cfg.Disk.Scan(ctx, stream); err == nil {
		t.Fatal("unlisted stream accepted")
	}
	streams, err := cfg.Streams(ctx, a, prev)
	if err != nil || len(streams) != 1 || streams[0] != stream {
		t.Fatalf("listed %v %v", streams, err)
	}
	scan, err := cfg.Disk.Scan(ctx, stream)
	if err != nil || len(scan.Frames) != 1 || !bytes.Equal(scan.Frames[0].Raw, raw) || scan.Inspection.Torn == nil || scan.Inspection.Torn.Sequence != 2 {
		t.Fatalf("inspection %+v %v", scan.Inspection, err)
	}
	if err := cfg.Disk.Release(ctx, stream, *scan.Inspection.Torn); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if _, err := cfg.Disk.Append(ctx, stream, raw); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(name); err != nil || !bytes.Equal(got, second) {
		t.Fatalf("partial frame %x %v", got, err)
	}
	if _, err := cfg.Disk.Scan(ctx, stream); err == nil {
		t.Fatal("stream reused without relisting")
	}
}

func TestOrderedRestartScanRefusals(t *testing.T) {
	journal, dir, a, stream := scanJournal(t)
	prev := record.Launch{Node: stream.Origin, Incarnation: uuidN(99)}
	cfg := orderedRestart(journal, uuidN(7), segment.OriginLimits{})
	ctx := t.Context()
	for _, name := range []string{segment.FrameName(1), segment.OriginAnchorName(1)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not a frame"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.Streams(ctx, a, prev); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.Disk.Scan(ctx, stream); err == nil {
			t.Fatal(name)
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	cfg = orderedRestart(journal, stream.Journal, segment.OriginLimits{})
	if list, err := cfg.Streams(ctx, a, prev); err != nil || len(list) != 0 {
		t.Fatalf("current %v %v", list, err)
	}
	if _, err := cfg.Disk.Scan(ctx, stream); err == nil {
		t.Fatal("scanned current journal")
	}
}
