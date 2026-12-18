package nfsfront

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
)

// newRigReusing is newRigBudget with storage step S5's Reuse switch on.
func newRigReusing(t *testing.T, b nfsbudget.Budget) *rig {
	t.Helper()
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), open: func(dir string) (*nfsdev.Volume, error) {
		return nfsdev.OpenReusing(context.Background(), dir, b)
	}}
	if err := initVolume(r.dir); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	return r
}

func reusePointer(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "workspaces", "REUSE"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

// TestReuseAcrossRestartAndFallback (S5, K3, K10): with Reuse on a restart
// serves the same workspace through the kept index (no new workspace);
// a workspace whose index.db is gone is refused, preserved as it is, and
// a new workspace rebuilt from genesis serves every acknowledged byte.
func TestReuseAcrossRestartAndFallback(t *testing.T) {
	r := newRigReusing(t, nfsbudget.Default())
	acked := exhaustSmallWrites(t, r, 300)
	if acked != 300 {
		t.Fatalf("acked %d", acked)
	}
	first := reusePointer(t, r.dir)
	if s := r.vol.Service.Reuse(); !s.Enabled || s.Reused {
		t.Fatalf("first start: %+v", s)
	}
	r.restart()
	if s := r.vol.Service.Reuse(); !s.Reused || s.Refused != "" {
		t.Fatalf("restart did not reuse: %+v", s)
	}
	ws := entries(t, filepath.Join(r.dir, "workspaces"))
	if got := reusePointer(t, r.dir); got != first || len(ws) != 2 { // the workspace and REUSE
		t.Fatalf("reuse moved workspace %s -> %s, entries %v", first, got, ws)
	}
	c := r.dial()
	checkSmall(t, c, c.mnt("/"), acked)
	r.stop()

	// Fallback: the kept checkpoint is missing.
	index := filepath.Join(r.dir, "workspaces", first, "data", "index.db")
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	before := entries(t, filepath.Join(r.dir, "workspaces", first, "data"))
	r.start()
	s := r.vol.Service.Reuse()
	if s.Reused || s.Fallbacks != 1 || !strings.Contains(s.Refused, "no index.db") {
		t.Fatalf("missing checkpoint: %+v", s)
	}
	if got := reusePointer(t, r.dir); got == first {
		t.Fatal("pointer still names the refused workspace")
	}
	if after := entries(t, filepath.Join(r.dir, "workspaces", first, "data")); !slices.Equal(before, after) {
		t.Fatalf("refused workspace changed: %v -> %v", before, after)
	}
	c = r.dial()
	checkSmall(t, c, c.mnt("/"), acked)
}

// TestReuseReopenTime measures the reopen after 2,000 one-byte writes
// (the TestNFS11F1Evidence shape) with Reuse off and on. Evidence only:
// set HFS_S5_REOPEN=1.
func TestReuseReopenTime(t *testing.T) {
	if os.Getenv("HFS_S5_REOPEN") == "" {
		t.Skip("evidence run (about a minute); set HFS_S5_REOPEN=1")
	}
	b := nfsbudget.Default()
	for _, reuse := range []bool{false, true} {
		var r *rig
		if reuse {
			r = newRigReusing(t, b)
		} else {
			r = newRigBudget(t, b)
		}
		start := time.Now()
		acked := exhaustSmallWrites(t, r, 2000)
		writes := time.Since(start)
		r.stop()
		start = time.Now()
		r.start()
		reopen := time.Since(start)
		c := r.dial()
		checkSmall(t, c, c.mnt("/"), acked)
		t.Logf("reuse %v: %d one-byte writes in %v; reopen in %v (reused %v)", reuse, acked, writes.Round(time.Millisecond), reopen.Round(time.Millisecond), r.vol.Service.Reuse().Reused)
		r.stop()
	}
}

// TestTrimAcrossRestarts (S6, B7): through the NFS front with Reuse and
// Trim on, closed segments are unlinked while serving, and every restart
// reuses the workspace from the trimmed journal and serves every
// acknowledged byte.
func TestTrimAcrossRestarts(t *testing.T) {
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), open: func(dir string) (*nfsdev.Volume, error) {
		return nfsdev.OpenTrimming(context.Background(), dir, nfsbudget.Default(), nfsdev.TrimSizes{SegmentBytes: 64 << 10, IntervalBytes: 16 << 10})
	}}
	if err := initVolume(r.dir); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	// More than the genesis segment's 1 MiB, so later 64 KiB segments
	// are sealed and trimmed.
	acked := exhaustSmallWrites(t, r, 1500)
	if acked != 1500 {
		t.Fatalf("acked %d", acked)
	}
	deadline := time.Now().Add(10 * time.Second)
	for r.vol.Service.Trim().Removed == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if st := r.vol.Service.Trim(); !st.Enabled || st.Removed == 0 || st.Failures != 0 {
		c := r.vol.Service.Status().Catalog
		t.Logf("epoch %d floor %d next %d through %d", c.Epoch, storage.MarkSequence(c.Floor), storage.MarkSequence(c.NextFloor), storage.MarkSequence(c.Through))
		t.Fatalf("trim status: %+v", st)
	}
	first := reusePointer(t, r.dir)
	for range 2 {
		r.restart()
		if s := r.vol.Service.Reuse(); !s.Reused || s.Refused != "" {
			t.Fatalf("restart did not reuse: %+v", s)
		}
		if got := reusePointer(t, r.dir); got != first {
			t.Fatalf("reuse moved workspace %s -> %s", first, got)
		}
		c := r.dial()
		checkSmall(t, c, c.mnt("/"), acked)
	}
}
