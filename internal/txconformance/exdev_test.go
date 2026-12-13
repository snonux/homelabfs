//go:build unix

package txconformance_test

import (
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/txconformance"
)

// crossMountDirs returns two existing directories on distinct mounts. An
// operator can name two HomelabFS mounts through
// HOMELABFS_TXCONF_EXDEV_DIRS="dirA:dirB". Nothing sets it today: the Linux
// FUSE matrix does not run these cases. Running them there needs two
// simultaneous mounts in tools/ci and moved to W8 (task u15; orchestrator
// decision 2026-12-13 under the owner's delegation). Without the variable this
// is a plain cross-filesystem baseline (the temporary directory against
// /dev/shm) that involves no FUSE, and it skips when both share a filesystem.
func crossMountDirs(t *testing.T) (string, string) {
	if dirs := os.Getenv("HOMELABFS_TXCONF_EXDEV_DIRS"); dirs != "" {
		a, b, ok := strings.Cut(dirs, ":")
		if !ok {
			t.Fatalf("HOMELABFS_TXCONF_EXDEV_DIRS=%q is not dirA:dirB", dirs)
		}
		return a, b
	}
	a, b := t.TempDir(), "/dev/shm"
	if distinct, err := txconformance.DistinctMounts(a, b); err != nil || !distinct {
		t.Skipf("no second local filesystem for a plain EXDEV baseline (%v)", err)
	}
	return a, b
}

func TestCrossMountPOSIXReportsEXDEV(t *testing.T) {
	a, b := crossMountDirs(t)
	results := txconformance.CrossMountPOSIX(a, b)
	if len(results) != 4 {
		t.Fatalf("got %d EXDEV cases, want 4", len(results))
	}
	for _, r := range results {
		if r.Status != txconformance.Pass {
			t.Errorf("%s: %s %s", r.Case, r.Status, r.Detail)
		}
	}
}

func TestCrossMountPOSIXRefusesSameMount(t *testing.T) {
	dir := t.TempDir()
	for _, r := range txconformance.CrossMountPOSIX(dir, dir) {
		if r.Status != txconformance.Fail || !strings.Contains(r.Detail, "same mount") {
			t.Errorf("%s on one mount: %s %s", r.Case, r.Status, r.Detail)
		}
	}
}
