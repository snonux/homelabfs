package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/snapshot/book"
)

func trackSnapshotPins(opts *serveOptions) { opts.trackSnapshotPins = true }

func missingSnapshotBook(t *testing.T) *snapshotCluster {
	t.Helper()
	s := newSnapshotCluster(t, withFixedCapture)
	s.hold(uuidN(0x51), s.auth)
	s.stop()
	path := filepath.Join(s.configs[0].ControlDir, snapshotBookName)
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	s.edit = trackSnapshotPins
	return s
}

func requirePinDoubt(t *testing.T, s *snapshotCluster) {
	t.Helper()
	if phases := s.bookPhases(0, uuidN(0x51)); !slices.Contains(phases, "HELD") {
		t.Fatalf("no recovered hold: %v", phases)
	}
	if pins, err := s.serves[0].snapshot.Pins(); !errors.Is(err, book.ErrPinDoubt) || pins != nil {
		t.Fatalf("pins after book loss: %v, %v", pins, err)
	}
}

func TestSnapshotPinHistoryRecordsOnly(t *testing.T) {
	s := missingSnapshotBook(t)
	startSolo(t, s.serveCluster, 0, s.options(nil), func(*Config) {})
	requirePinDoubt(t, s)
}

func TestSnapshotPinHistorySequencer(t *testing.T) {
	s := missingSnapshotBook(t)
	for range 2 {
		s.restarted(0, 1, withFixedCapture)
		requirePinDoubt(t, s)
	}
}

func TestSnapshotPinHistoryNewBook(t *testing.T) {
	s := &snapshotCluster{serveCluster: newServeCluster(t), edit: trackSnapshotPins}
	s.begin(withFixedCapture)
	s.hold(uuidN(0x51), s.auth)
	if pins, err := s.serves[0].snapshot.Pins(); err != nil || len(pins) != 1 {
		t.Fatalf("new book: %v, %v", pins, err)
	}
}
