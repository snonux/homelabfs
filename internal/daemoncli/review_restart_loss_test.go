package daemoncli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ReadDir can return the same entries in a different order each time.
// Only the two replica journal names are presented in the opposite order.
type reviewCopyOrder struct {
	segment.Backend
	group string
	looks int
}

type reviewCopyDir struct {
	vfs.Dir
	parent *reviewCopyOrder
}

func (d *reviewCopyOrder) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	dir, err := d.Backend.OpenDir(ctx, name)
	if err != nil || name != d.group {
		return dir, err
	}
	return reviewCopyDir{dir, d}, nil
}

func (d reviewCopyDir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	entries, err := d.Dir.ReadDir(ctx, n)
	if len(entries) == 2 {
		d.parent.looks++
		if (entries[0].Name > entries[1].Name) != (d.parent.looks == 2) {
			entries[0], entries[1] = entries[1], entries[0]
		}
	}
	return entries, err
}

func TestReviewRestartTraceSurvivesReorderedCopies(t *testing.T) {
	j, dir, a, own := scanJournal(t)
	a.Closure = uuidN(21)
	prev := record.Launch{Node: own.Origin, Incarnation: uuidN(99)}
	foreign := own
	foreign.Origin = uuidN(8)
	a.Admitted = []record.UUID{own.Origin, foreign.Origin}
	a.Volumes[0].Replicas = a.Admitted
	root := strings.TrimSuffix(dir, segment.OriginDirectory(own))
	for i := range byte(2) {
		own.Journal, foreign.Journal = uuidN(6+i), uuidN(10+i)
		path := filepath.Join(root, segment.OriginDirectory(own))
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		data := restartCopyFrame(t, foreign, 1, 71)
		claim := restartCheckpointFrame(t, own, prev, data)
		if err := os.WriteFile(filepath.Join(path, segment.FrameName(1)), claim, 0600); err != nil {
			t.Fatal(err)
		}
		placeRestartCopy(t, root, foreign, data, "short")
	}
	group := filepath.Dir(strings.Replace(segment.OriginDirectory(foreign), "origin-v3", "replica-v3", 1))
	order := &reviewCopyOrder{Backend: j, group: group}
	cfg := orderedRestart(order, uuidN(90), segment.OriginLimits{})
	streams, err := cfg.Streams(t.Context(), a, prev)
	if err != nil || len(streams) != 2 {
		t.Fatalf("local streams %v: %v", streams, err)
	}
	if _, err := cfg.Disk.Scan(t.Context(), streams[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Disk.Scan(t.Context(), streams[1]); !errors.Is(err, segment.ErrCorrupt) {
		t.Fatalf("expected a local quarantine, got %v", err)
	}
	held := recovery.Status{Closure: a.Closure, Phase: recovery.LocalVerify, Hold: recovery.Quarantined, LocalEvidence: true}
	trace := &restartTraceDisk{Backend: j}
	err = cfg.Disk.(*restartDisk).traceLoss(t.Context(), trace, held)
	if err != nil || order.looks != 2 || !trace.synced {
		t.Fatalf("two unchanged short copies, %d enumerations, trace synced %t: %v", order.looks, trace.synced, err)
	}
}
