package handoff

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func TestHandoffSyncsExistingParents(t *testing.T) {
	const dir = "placement-v1/cluster/attempts/attempt/evidence"
	vfstest.CheckParents(t, dir, func(d vfstest.Disk) error {
		s := Store{backend: d}
		return s.ensureDir(t.Context(), dir)
	})
}

func TestLoadRequiresRecordedNameSync(t *testing.T) {
	w := newWorld(t)
	d := &f7Disk{Simulator: w.disk, path: w.store.attemptDir(testAttempt), failure: errors.New("record name sync failed")}
	w.store.backend = d
	if _, err := w.store.Create(t.Context(), testAttempt, testClosure, ctl1, testHeader()); !errors.Is(err, d.failure) {
		t.Fatal(err)
	}
	if _, err := w.store.Load(t.Context(), testAttempt, testClosure, ctl2); !errors.Is(err, d.failure) {
		t.Fatalf("load without sync: %v", err)
	}
	d.failure = nil
	if _, err := w.store.Load(t.Context(), testAttempt, testClosure, ctl2); err != nil {
		t.Fatal(err)
	}
}
