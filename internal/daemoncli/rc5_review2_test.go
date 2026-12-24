package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/keptstore"
)

// Review of rc5, round 2: N3. Both sides now make their mark first and then look for
// the other's. What is left when one stops, or is killed between its mark and its look?

// lateReplication is what replication-serve does when it read its configuration before
// REUSE was there: it makes its directory and looks again.
func lateReplication(t *testing.T, c Config) error {
	t.Helper()
	root, err := openJournalRoot(t.Context(), filepath.Join(c.ControlDir, "normal-journal"))
	if err != nil {
		t.Fatal(err)
	}
	if err = root.Close(); err != nil {
		t.Fatal(err)
	}
	return checkTrimData(t.Context(), replicated(c))
}

func startError(t *testing.T, c Config) error {
	t.Helper()
	l, err := openLocal(t.Context(), c)
	if err == nil {
		closeTrimVolume(t, l)
	}
	return err
}

// TestRC5Review2RefusedReplicationLeavesMark: the replication stops, as it should, and
// has written nothing. Its empty directory stays, and from then on it refuses trim to
// a volume that needs it. The message calls it the data of a replication.
func TestRC5Review2RefusedReplicationLeavesMark(t *testing.T) {
	c, _, last := trimmedByKey(t)
	if err := lateReplication(t, c); err == nil {
		t.Fatal("replication beside a trimmed volume")
	}
	left, err := os.ReadDir(filepath.Join(c.ControlDir, "normal-journal"))
	if err != nil || len(left) != 0 {
		t.Fatalf("fixture: %v %v", left, err)
	}
	c.Trim = false
	l := openTrimVolume(t, c)
	if got := readNumber(t, l, numbered(t, l, false)); got != last {
		t.Fatalf("read %d, want %d", got, last)
	}
	closeTrimVolume(t, l)
	c.Trim = true
	if err := startError(t, c); err != nil {
		t.Errorf("no replication ever ran, and trim is refused for good: %v", err)
	}
}

// TestRC5Review2TrimStartKilledAfterMark: REUSE is there, nothing was dropped, and the
// start died before it looked. Neither key is lost for good: a start without both
// takes REUSE away, serves, and then either may be set.
func TestRC5Review2TrimStartKilledAfterMark(t *testing.T) {
	for _, replication := range []bool{true, false} {
		c := trimVolume(t)
		c.Trim = true
		l := openTrimVolume(t, c)
		writeNumber(t, l, numbered(t, l, true), 7)
		closeTrimVolume(t, l)
		if err := checkTrimData(t.Context(), replicated(c)); err == nil || !strings.Contains(err.Error(), keptstore.Pointer) {
			t.Fatalf("all_origin beside REUSE: %v", err)
		}
		c.Trim = false
		l = openTrimVolume(t, c)
		if got := readNumber(t, l, numbered(t, l, false)); got != 7 {
			t.Fatalf("read %d", got)
		}
		closeTrimVolume(t, l)
		if present(filepath.Join(workspacesDir(c), keptstore.Pointer)) {
			t.Fatal("REUSE stays")
		}
		if replication {
			if err := lateReplication(t, c); err != nil {
				t.Fatalf("all_origin refused for good: %v", err)
			}
			continue
		}
		c.Trim = true
		if err := startError(t, c); err != nil {
			t.Fatalf("trim refused for good: %v", err)
		}
	}
}
