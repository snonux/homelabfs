package powercut

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// objectNames are the objects that a workspace has.
func objectNames(t *testing.T, dir, id string) (names []string) {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(workspacesOf(dir), id, "data", "objects", "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range found {
		names = append(names, filepath.Base(p))
	}
	return names
}

// TestReviewTheOlderJournalHidesARefusedStart: after the cut a reservation file is torn that the
// journal cites, as if its sync had been lost. A start on what the cut left is refused for it. The
// verifier first starts the daemon twice with the older journal, which does not cite the file, so
// that start removes it, and the start that is judged finds nothing any more.
func TestReviewTheOlderJournalHidesARefusedStart(t *testing.T) {
	if !inOwnNet(t) {
		return
	}
	r, err := PlanStart("rehearsal", shortDir(t), startAfterLast, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := &r.Jobs[0]
	j.Start.Past[0].N, j.Point, j.Start.AfterMS = 20, pointServed, 700
	refusal := ""
	e := rehearse(t, r, nil, func(p *os.Process) {
		cutAll(p)
		l, err := lookAt(j.Dir)
		if err != nil {
			t.Error(err)
			return
		}
		old := l.Spaces[slices.IndexFunc(l.Spaces, func(s Space) bool { return s.Marker == "" })].ID
		before := objectNames(t, j.Dir, old)
		made := slices.DeleteFunc(objectNames(t, j.Dir, l.Last), func(n string) bool { return slices.Contains(before, n) })
		if len(made) == 0 {
			t.Error("the round made no file")
			return
		}
		torn := filepath.Join(daemonVolume(j.Dir), "reservations", "allocation-"+made[0]+".hfr")
		if err := os.WriteFile(torn, []byte("HFSRSV01"), 0o600); err != nil {
			t.Error(err)
			return
		}
		if d, err := serveDaemonWith(j.Dir, false, startReady, nil); err != nil {
			refusal = err.Error()
		} else if err := d.stop(); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(torn); err != nil {
			t.Error("the refused start removed the file:", err)
		}
	})
	if !strings.Contains(refusal, "is cited by the journal") {
		t.Fatalf("a start on what the cut left was not refused: %q", refusal)
	}
	if got := e.Results[0]; got.Outcome != OutcomeRefused {
		t.Errorf("a start on what the cut left is refused (%.200s), and the verifier says %q", refusal[max(0, len(refusal)-200):], got.Outcome)
	}
}
