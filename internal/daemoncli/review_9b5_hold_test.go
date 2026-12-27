package daemoncli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// Durability review of "snapshot hold" (9b5), 2026-12-27: both sets were RELEASED
// at 052364161 and could not be restored.

// endsUsable takes a set to its end whose host odd was held in an unusual way: the
// tool may refuse there, but a set that is RELEASED must be restorable.
func (s *evidenceSet) endsUsable(f holdFiles, odd int, why string, hold func() ([]heldComponent, error)) {
	t := s.e.t
	t.Helper()
	held, err := hold()
	if err != nil {
		if !strings.Contains(err.Error(), why) {
			t.Fatalf("refused, but not for %q: %v", why, err)
		}
		return
	}
	s.acknowledge(held)
	for m := range s.e.configs {
		if m == odd {
			continue
		}
		held, err := s.holdAt(m, f)
		if err != nil {
			t.Fatal(err)
		}
		s.acknowledge(held)
	}
	st := s.e.awaitPhase(s.id, "RELEASED")
	if _, _, err := s.restored(0); err != nil {
		t.Fatalf("the set is %s with outcome %s, but it cannot be restored: %v", st.Phase, *st.Outcome, err)
	}
}

// R1: one host is given the allowlist of another plan of the same run: same
// datasets, another key. Nothing in the status or in the ack tells, so the
// sequencer releases a set whose manifest no restore accepts.
func TestReviewHoldOtherAllowlist(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	s := e.set(0x52)
	modelStorage(t, e, s)
	e.hold(s.id, e.auth)
	f := s.holdFiles()

	other := e.allow
	other.PlanSHA256 = strings.Repeat("0e", 32)
	other.Entries = slices.Clone(e.allow.Entries)
	for i := range other.Entries {
		other.Entries[i].KeyID = "the-key-of-another-plan"
	}
	raw, err := admin.EncodeSnapshotAllowlist(other)
	if err != nil {
		t.Fatal(err)
	}
	wrong := f
	wrong.allow = e.file("other-allow.json", raw)
	s.endsUsable(f, 1, "was requested with the allowlist", func() ([]heldComponent, error) { return s.holdAt(1, wrong) })
}

// R2: the daemon has another directory open than the one its path leads to now.
// That is a dataset mounted over the directory after the daemon started (its key
// was loaded late); a rename has the same effect without a mount.
func TestReviewHoldMountedOverTheDaemon(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	s := e.set(0x53)
	modelStorage(t, e, s)
	e.hold(s.id, e.auth)
	f := s.holdFiles()

	path := filepath.Join(e.configs[0].ControlDir, "normal-journal")
	s.endsUsable(f, 0, "has another directory open", func() ([]heldComponent, error) {
		if err := os.Rename(path, path+".below"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			if err := os.Rename(path+".below", path); err != nil {
				t.Error(err)
			}
		}()
		return s.holdAt(0, f)
	})
}
