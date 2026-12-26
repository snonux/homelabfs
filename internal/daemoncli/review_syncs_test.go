//go:build linux

package daemoncli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// Review of the proposal "a start without trim syncs less" (06-old-workspaces.md, not in force): what
// question 6 still sees after a power cut soon after a start, if the replay does not sync the objects
// that it makes. The journal then loses its end, back to an older copy.
//
// The index is never synced, so after a cut it may be the one of an earlier commit of the same replay
// (a replay commits after 8 MiB or 16,384 keys of index). Today the directories, which are synced, tell
// all the same that the journal had more. Without their syncs nothing does, and the evidence goes.
func TestReviewQuestionSixNeedsTheSyncsOfTheReplay(t *testing.T) {
	for _, tc := range []struct {
		name               string
		oldIndex, unsynced bool
		stays              bool
	}{
		{"index of the end, directories", false, false, true},
		{"index of the end, no directories", false, true, true}, // so one sync of the index would do
		{"earlier index, directories", true, false, true},       // today
		{"earlier index, no directories", true, true, false},    // as proposed
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, killed, index := replayedAndKilled(t)
			dir := filepath.Join(workspacesDir(c), killed, "data")
			if tc.oldIndex {
				if err := os.WriteFile(filepath.Join(dir, "index.db"), index, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.unsynced {
				dropFileObjects(t, dir)
			}
			l := swept(t, c)
			err := l.old.compare(t.Context(), oldspace.Workspace{ID: killed, State: oldspace.Marker})
			closeTrimVolume(t, l)
			closeTrimVolume(t, swept(t, c)) // the start after a clean stop removes what a kill left
			if stays := slices.Contains(workspacesOf(t, c), killed); stays != tc.stays || errors.Is(err, errAhead) != tc.stays {
				t.Fatalf("it stays: %v, want %v; the comparison says %v", stays, tc.stays, err)
			}
		})
	}
}

// replayedAndKilled is a volume whose last daemon replayed four files and was killed, and whose journal
// is then again the one that had the first file only. index is that of a workspace with that file.
func replayedAndKilled(t *testing.T) (c Config, killed string, index []byte) {
	t.Helper()
	c, older, index := volumeWithOlderJournal(t, removingVolume(t))
	killed = killedDaemon(t, c)
	if err := errors.Join(os.Rename(sourcePath(c), sourcePath(c)+".lost"), os.Rename(older, sourcePath(c))); err != nil {
		t.Fatal(err)
	}
	return c, killed, index
}

// volumeWithOlderJournal is a volume with four files. older is a copy of its journal that has the first one only,
// and index that of a workspace with that file.
func volumeWithOlderJournal(t *testing.T, c Config) (_ Config, older string, index []byte) {
	t.Helper()
	l := swept(t, c)
	putTailFiles(t, l, 0, 1)
	first := currentOf(l)
	closeTrimVolume(t, l)
	index, err := os.ReadFile(filepath.Join(workspacesDir(c), first, "data", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	older = filepath.Join(t.TempDir(), "source")
	if out, err := exec.Command("cp", "-a", sourcePath(c), older).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	l = swept(t, c)
	putTailFiles(t, l, 1, 4)
	closeTrimVolume(t, l)
	return c, older, index
}

// dropFileObjects removes the directories of the regular files, which only the replay made.
func dropFileObjects(t *testing.T, data string) {
	t.Helper()
	payloads, err := filepath.Glob(filepath.Join(data, "objects", "*", "*", "payload"))
	if err != nil || len(payloads) < 4 {
		t.Fatal(payloads, err)
	}
	for _, p := range payloads {
		if err := os.RemoveAll(filepath.Dir(p)); err != nil {
			t.Fatal(err)
		}
	}
}
