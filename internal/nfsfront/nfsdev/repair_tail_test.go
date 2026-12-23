package nfsdev

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// TestRepairTailReadsTheKeptWorkspace (task 9c5, C7): the volume served with
// Reuse on, and its index names the last frame, which is then torn. A volume
// without that pointer has no such evidence.
func TestRepairTailReadsTheKeptWorkspace(t *testing.T) {
	for _, reuse := range []bool{true, false} {
		dir := newVolumeDir(t)
		open := OpenWithBudget
		if reuse {
			open = OpenReusing
		}
		history(t, dir, open, 0)
		files, err := filepath.Glob(filepath.Join(dir, "source", "segments", "*", "*", "*", "*", "owner", "*-open.hfj"))
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
		info, err := os.Stat(files[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = RepairTail(t.Context(), dir, nfsbudget.Default(), ""); !errors.Is(err, segment.ErrNoTornTail) {
			t.Fatalf("whole journal: %v", err)
		}
		if err = os.Truncate(files[0], info.Size()-1); err != nil {
			t.Fatal(err)
		}
		plan, err := RepairTail(t.Context(), dir, nfsbudget.Default(), "")
		if reuse {
			var r *fsservice.TailRefused
			if !errors.As(err, &r) || r.Condition != 7 {
				t.Fatalf("got %v, want C7", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err = RepairTail(t.Context(), dir, nfsbudget.Default(), plan.Digest); err != nil {
			t.Fatal(err)
		}
		v, err := OpenWithBudget(t.Context(), dir, nfsbudget.Default())
		if err != nil {
			t.Fatal(err)
		}
		if err = v.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
