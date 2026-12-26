package handoff

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

type f7Disk struct {
	*vfs.Simulator
	path    string
	failure error
}

func (d *f7Disk) SyncDir(ctx context.Context, path string) error {
	if path == d.path && d.failure != nil {
		return d.failure
	}
	return d.Simulator.SyncDir(ctx, path)
}

// A matching file left by a failed parent sync cannot yet be named by a
// COMPLETE record. The retry must finish the missing sync before returning.
func TestReviewF7ReusedEvidenceNeedsSyncedName(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	d := &f7Disk{Simulator: disk, path: "attempt/evidence", failure: errors.New("evidence name sync refused")}
	l := &Log{store: &Store{backend: d}, dir: "attempt"}
	ctx := t.Context()
	data := []byte("evidence")
	for i := range 2 {
		if _, err := l.putEvidence(ctx, data); !errors.Is(err, d.failure) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	d.failure = nil
	if _, err := l.putEvidence(ctx, data); err != nil {
		t.Fatal(err)
	}
}
