package powercut

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// killStarts runs rounds first to last of a start case with a kill for a cut. files is how
// many the volume has. between may change what the kill left, before the verification.
func killStarts(t *testing.T, c, rounds, files int, between func(n int, j Job)) (all []RoundEvidence) {
	t.Helper()
	root := shortDir(t)
	if c == startRemoval {
		limited(t, filepath.Join(root, "starts", "c4"))
	}
	var before *RoundEvidence
	for n := 1; n <= rounds; n++ {
		r, err := PlanStart("rehearsal", root, c, n, before)
		if err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			r.Jobs[0].Start.Past[0].N = 2 * files
		}
		r.Jobs[0].Start.PauseMS /= 10
		r.Jobs[0].Start.AfterMS /= 10
		e := rehearse(t, r, nil, func(p *os.Process) {
			cutAll(p)
			if between != nil {
				between(n, r.Jobs[0])
			}
		})
		all, before = append(all, e), &e
	}
	return all
}

// notBlunt makes the control stream of a kill look like that of a power cut: a kill takes
// nothing from memory. Only the rest of the judge is asked here.
func notBlunt(es []RoundEvidence) []RoundEvidence {
	for i := range es {
		for k := range es[i].Results {
			for m := range es[i].Results[k].Streams {
				es[i].Results[k].Streams[m].Whole = 0
			}
		}
	}
	return es
}

// TestStartsKilled runs every case with the real daemon and a kill in place of the power cut.
// Nothing is lost by a kill, so whatever the judge calls a loss or a hole is a fault of the
// tool, or of the daemon. How many rounds hit their point is a matter of the machine's speed.
func TestStartsKilled(t *testing.T) {
	for c := 1; c <= startCases; c++ {
		t.Run(startCase(c), func(t *testing.T) {
			if !inOwnNet(t) {
				return
			}
			v := JudgeStarts(notBlunt(killStarts(t, c, 4, 150, nil)), nil)[0]
			t.Log(startSaidOf(v))
			if v.Verdict == Fail {
				t.Error("a kill was called a loss")
			}
			for _, why := range v.Why {
				if strings.HasPrefix(why, "round ") && !strings.Contains(why, " fell ") && !strings.Contains(why, "missed its point") {
					t.Error(why)
				}
				if strings.Contains(why, "nobody knows where") {
					t.Error(why)
				}
			}
			if c == startAfterLast && !slices.Contains(v.Why, "4 rounds count, 8 needed") {
				t.Error("LAST and what follows cannot be missed")
			}
		})
	}
}

// TestTheJudgeSaysFail is the counter-test without a VM: the disk after the kill is made what a
// cut without the syncs would leave, and the starts after it are real.
func TestTheJudgeSaysFail(t *testing.T) {
	tests := []struct {
		name, why string
		do        func(t *testing.T, j Job)
	}{
		{"the journal has lost its end", " acknowledged: ", loseTheEnd},
		{"the index of the cut workspace is an old one", "evidence went: the workspace ", oldIndex},
	}
	for _, x := range tests {
		t.Run(strings.ReplaceAll(x.name, " ", "-"), func(t *testing.T) {
			if !inOwnNet(t) {
				return
			}
			es := notBlunt(killStarts(t, startStop, 1, 30, func(_ int, j Job) { x.do(t, j) }))
			if v := JudgeStarts(es, nil)[0]; v.Verdict != Fail || !strings.Contains(startSaidOf(v), x.why) {
				t.Errorf("want %s because of %q: %s", Fail, x.why, startSaidOf(v))
			}
		})
	}
}

// loseTheEnd puts the older journal in place of the one with all acknowledged commands.
func loseTheEnd(t *testing.T, j Job) {
	source := filepath.Join(daemonVolume(j.Dir), "source")
	if err := errors.Join(os.Rename(source, source+".whole"), os.CopyFS(source, os.DirFS(olderJournal(j.Dir))), private(source)); err != nil {
		t.Fatal(err)
	}
}

// oldIndex gives the workspace of the cut the index and the objects of the one without a
// marker, which ran before the last commands: as if its own had never been synced. So the
// daemon finds nothing in it that the older journal lacks, and removes it.
func oldIndex(t *testing.T, j Job) {
	l, err := lookAt(j.Dir)
	if err != nil {
		t.Fatal(err)
	}
	bare := l.Spaces[slices.IndexFunc(l.Spaces, func(s Space) bool { return s.Marker == "" })].ID
	for _, name := range []string{"index.db", "objects"} {
		to, from := filepath.Join(workspacesOf(j.Dir), l.Last, "data", name), filepath.Join(workspacesOf(j.Dir), bare, "data", name)
		if err := os.Rename(to, filepath.Join(j.Dir, name+".new")); err != nil {
			t.Fatal(err)
		}
		if name == "objects" {
			err = os.CopyFS(to, os.DirFS(from))
		} else {
			var raw []byte
			if raw, err = os.ReadFile(from); err == nil {
				err = os.WriteFile(to, raw, 0o600)
			}
		}
		if err = errors.Join(err, private(filepath.Dir(to))); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAFullLogKeepsTheReason: the log of a start case lies outside the dataset with the quota, and
// what a daemon says last is known even if its log takes nothing any more.
func TestAFullLogKeepsTheReason(t *testing.T) {
	if !inOwnNet(t) {
		return
	}
	r, err := PlanStart("rehearsal", shortDir(t), startRemoval, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := r.Jobs[0]
	j.Start.Past[0].N = 4
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(j.Dir, "daemon.log")
	for _, name := range []string{log, filepath.Join(j.Dir, "control")} {
		if at, err := filepath.EvalSymlinks(name); err != nil || filepath.Dir(at) != filepath.Dir(filepath.Dir(j.Dir)) {
			t.Fatalf("%s is at %s: %v", name, at, err)
		}
	}
	if err := errors.Join(os.Remove(log), os.Symlink("/dev/full", log), os.WriteFile(daemonConfig(j.Dir), []byte("{"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := serveDaemonWith(j.Dir, false, startReady, nil); err == nil || !strings.Contains(err.Error(), "homelabfs: ") {
		t.Errorf("the reason is lost: %v", err)
	}
}
