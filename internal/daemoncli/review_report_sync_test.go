package daemoncli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestReviewReportSyncMissingBarrier(t *testing.T) {
	service, _, _, _, _, peer, cfg := reportService(t)
	cfg.SyncReports = nil
	st, err := service.node.RunRestart(t.Context(), cfg)
	if len(peer.got) != 0 || st.Readiness().ServingReady {
		t.Fatalf("sent %d reports with a disk scanner but no durability check, status %+v, error %v", len(peer.got), st, err)
	}
}

// An opener that sees the spool cannot take an uncertain sync for
// proof that publication never used that directory.
type reviewSpoolDisk struct {
	segment.Backend
	failed bool
}

func (d *reviewSpoolDisk) SyncDir(ctx context.Context, name string) error {
	if name == segment.OriginSpool {
		d.failed = true
		return &fs.PathError{Op: "syncdir", Path: name, Err: fs.ErrNotExist}
	}
	return d.Backend.SyncDir(ctx, name)
}

func TestReviewReportSyncPresentSpool(t *testing.T) {
	j, _, a, s := scanJournal(t)
	ctx := t.Context()
	if err := j.Mkdir(ctx, segment.OriginSpool, 0700); err != nil {
		t.Fatal(err)
	}
	d := &reviewSpoolDisk{Backend: j}
	cfg := orderedRestart(d, uuidN(7), segment.OriginLimits{})
	prev := record.Launch{Node: s.Origin, Incarnation: uuidN(99)}
	if _, err := cfg.Streams(ctx, a, prev); err != nil {
		t.Fatal(err)
	}
	scan, err := cfg.Disk.Scan(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	err = cfg.SyncReports(ctx, []recovery.ReportPrefix{scan.Prefix()})
	if !d.failed || err == nil {
		t.Fatalf("spool sync failed = %t, report barrier error = %v", d.failed, err)
	}
}

// A stream can have a private directory but no frames. Its appearance
// between scans still contradicts the immutable inventory.
func TestReviewReportSyncChangedCopyInventory(t *testing.T) {
	for _, mode := range []string{"short", "complete"} {
		t.Run(mode, func(t *testing.T) {
			j, dir, a, s := scanJournal(t)
			ctx := t.Context()
			prev := record.Launch{Node: s.Origin, Incarnation: uuidN(99)}
			other := s
			other.Origin, other.Journal = uuidN(8), uuidN(9)
			a.Admitted = []record.UUID{s.Origin, other.Origin}
			a.Volumes[0].Replicas = a.Admitted
			cfg := orderedRestart(j, uuidN(7), segment.OriginLimits{})
			if _, err := cfg.Streams(ctx, a, prev); err != nil {
				t.Fatal(err)
			}
			scan, err := cfg.Disk.Scan(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			want := []recovery.ReportPrefix{scan.Prefix()}
			if err := cfg.SyncReports(ctx, want); err != nil {
				t.Fatal("unchanged inventory", err)
			}
			root := strings.TrimSuffix(dir, segment.OriginDirectory(s))
			placeRestartCopy(t, root, other, restartCopyFrame(t, other, 1, 71), mode)
			if err := cfg.SyncReports(ctx, want); err == nil {
				t.Fatal("new replica stream went unnoticed")
			}
		})
	}
}

// A rename after the last file sync must not lend that sync to another
// descriptor, even when the replacement carries byte-identical data.
type reviewReportReplacement struct {
	segment.Backend
	frame, replacement string
	moved              bool
}

func (d *reviewReportReplacement) SyncDir(ctx context.Context, name string) error {
	if name == "." && !d.moved {
		if err := os.Rename(d.replacement, d.frame); err != nil {
			return err
		}
		d.moved = true
	}
	return d.Backend.SyncDir(ctx, name)
}

func TestReviewReportSyncReplacementAfterSync(t *testing.T) {
	j, dir, a, s := scanJournal(t)
	root := strings.TrimSuffix(dir, segment.OriginDirectory(s))
	d := &reviewReportReplacement{Backend: j, frame: filepath.Join(dir, segment.FrameName(1)), replacement: filepath.Join(root, "replacement")}
	raw := restartCopyFrame(t, s, 1, 71)
	for _, name := range []string{d.frame, d.replacement} {
		if err := os.WriteFile(name, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := orderedRestart(d, uuidN(7), segment.OriginLimits{})
	ctx := t.Context()
	if _, err := cfg.Streams(ctx, a, record.Launch{Node: s.Origin, Incarnation: uuidN(99)}); err != nil {
		t.Fatal(err)
	}
	scan, err := cfg.Disk.Scan(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	err = cfg.SyncReports(ctx, []recovery.ReportPrefix{scan.Prefix()})
	if !d.moved || !errors.Is(err, errRestartInventory) {
		t.Fatalf("replaced = %v, error = %v", d.moved, err)
	}
}
