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
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

type restartTraceDisk struct {
	segment.Backend
	synced bool
	fail   error
}

func (d *restartTraceDisk) SyncDir(ctx context.Context, path string) error {
	if path == receiver.LostRoot {
		if d.fail != nil {
			return d.fail
		}
		d.synced = true
	}
	return d.Backend.SyncDir(ctx, path)
}

func restartLossFixture(t *testing.T, mode string) (*restartDisk, *restartTraceDisk, func()) {
	t.Helper()
	j, dir, a, s := scanJournal(t)
	a.Closure = uuidN(21)
	prev := record.Launch{Node: s.Origin, Incarnation: uuidN(99)}
	other := s
	other.Origin, other.Journal = uuidN(8), uuidN(9)
	a.Admitted = []record.UUID{s.Origin, other.Origin}
	a.Volumes[0].Replicas = a.Admitted
	data := restartCopyFrame(t, other, 1, 71)
	own := restartCheckpointFrame(t, s, prev, data)
	if mode == "unconfirmed damaged" {
		own = restartCopyFrame(t, s, 1, 71)
	}
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(1)), own, 0600); err != nil {
		t.Fatal(err)
	}
	root := strings.TrimSuffix(dir, segment.OriginDirectory(s))
	placeRestartCopy(t, root, other, data, mode)
	cfg := orderedRestart(j, uuidN(7), segment.OriginLimits{})
	if _, err := cfg.Streams(t.Context(), a, prev); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Disk.Scan(t.Context(), s); err == nil {
		t.Fatal("inconsistent inventory passed")
	}
	if _, err := j.Stat(t.Context(), receiver.LostRoot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("scan must remain read-only", err)
	}
	return cfg.Disk.(*restartDisk), &restartTraceDisk{Backend: j}, func() { placeRestartCopy(t, root, other, data, "complete") }
}

func TestOrderedRestartTracesOnlyRepeatedConfirmationLoss(t *testing.T) {
	held := recovery.Status{Closure: uuidN(21), Phase: recovery.LocalVerify, Hold: recovery.Quarantined, LocalEvidence: true}
	for _, mode := range []string{"changed", "absent", "short", "unconfirmed damaged", "closure store", "wrong epoch"} {
		t.Run(mode, func(t *testing.T) {
			d, disk, _ := restartLossFixture(t, mode)
			if err := d.traceLoss(t.Context(), disk, recovery.Status{}); err != nil || disk.synced {
				t.Fatal("no local quarantine", err)
			}
			want := mode == "changed" || mode == "absent" || mode == "short"
			if err := d.traceLoss(t.Context(), disk, held); err != nil || disk.synced != want {
				t.Fatalf("trace synced %v, want %v: %v", disk.synced, want, err)
			}
		})
	}
	d, disk, restore := restartLossFixture(t, "absent")
	restore()
	if err := d.traceLoss(t.Context(), disk, held); err != nil || disk.synced {
		t.Fatal("second inventory fits the confirmation", err)
	}
	d, disk, _ = restartLossFixture(t, "short")
	disk.fail = errors.New("cannot sync trace")
	if err := d.traceLoss(t.Context(), disk, held); !errors.Is(err, disk.fail) {
		t.Fatal("failed trace must reach caller", err)
	}
}

func TestOrderedRestartNeedsTheSameConfirmation(t *testing.T) {
	d, disk, _ := restartLossFixture(t, "absent")
	held := recovery.Status{Closure: uuidN(21), Phase: recovery.LocalVerify, Hold: recovery.Quarantined, LocalEvidence: true}
	foreign := held
	foreign.Closure = uuidN(22)
	if err := d.traceLoss(t.Context(), disk, foreign); err != nil || disk.synced {
		t.Fatal("foreign quarantine", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.traceLoss(ctx, disk, held); err == nil || disk.synced {
		t.Fatal("canceled second read", err)
	}
	// Change only the local checkpoint's identity. Both scans would
	// otherwise name the same missing frame on the same origin.
	d.copies.disputed.local.SHA256[0] ^= 1
	if err := d.traceLoss(t.Context(), disk, held); err == nil || disk.synced {
		t.Fatal("different local confirmation", err)
	}
}
