package daemoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func reviewInstalledTip(t *testing.T) (*installReplica, string) {
	t.Helper()
	journal, dir, a, stream := scanJournal(t)
	a.Admitted = []record.UUID{stream.Origin, uuidN(8)}
	a.Volumes[0].Replicas = a.Admitted
	old := record.Launch{Node: stream.Origin, Incarnation: uuidN(99)}
	next := record.Launch{Node: stream.Origin, Incarnation: uuidN(100)}
	cfg := orderedRestart(journal, uuidN(7), segment.OriginLimits{})
	if _, err := cfg.Streams(t.Context(), a, old); err != nil {
		t.Fatal(err)
	}
	scan, err := cfg.Disk.Scan(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	reports, err := recovery.BuildReports(scan, recovery.ReportInput{
		Previous: old, Successor: next, Attempt: uuidN(111), Authority: record.Hash{1}, Exclusion: record.Hash{2}})
	if err != nil || len(reports) != 1 {
		t.Fatalf("want one report, got %d, %v", len(reports), err)
	}
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(1)), reports[0].Raw, 0600); err != nil {
		t.Fatal(err)
	}
	d := &installReplica{restartDisk: cfg.Disk.(*restartDisk), report: reports[0].Ref, appended: true}
	if err := d.checkInstalledReport(t.Context()); err != nil {
		t.Fatalf("original installation, %v", err)
	}
	return d, dir
}

func TestReviewActivationEvidenceTip(t *testing.T) {
	for _, mode := range []string{"copy", "journal", "full frame", "partial frame", "limit"} {
		t.Run(mode, func(t *testing.T) {
			d, dir := reviewInstalledTip(t)
			s := d.report.Stream
			original := d.origins[0]
			name := filepath.Join(dir, segment.FrameName(2))
			var tail []byte
			want := errRestartInventory
			switch mode {
			case "copy":
				other := s
				other.Origin, other.Journal = uuidN(8), uuidN(9)
				root := strings.TrimSuffix(dir, segment.OriginDirectory(s))
				placeRestartCopy(t, root, other, restartCopyFrame(t, other, 1, 90), "extra valid")
			case "journal":
				if err := os.Mkdir(filepath.Join(filepath.Dir(dir), uuidN(88).String()), 0700); err != nil {
					t.Fatal(err)
				}
			case "full frame", "partial frame", "limit":
				tail = nextFrame(t, s, 2)
				if mode == "partial frame" {
					tail = tail[:10]
				}
				if err := os.WriteFile(name, tail, 0600); err != nil {
					t.Fatal(err)
				}
				if mode == "limit" {
					want, tail = segment.ErrLimit, nil
					if err := os.Truncate(name, 64<<20); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := d.checkInstalledReport(t.Context()); !errors.Is(err, want) || d.origins[0] != original {
				t.Fatalf("wanted unchanged inspection and %v, got %v", want, err)
			}
			if tail != nil {
				if back, err := os.ReadFile(name); err != nil || !bytes.Equal(back, tail) {
					t.Fatal("tip was changed", err)
				}
			}
		})
	}
}
