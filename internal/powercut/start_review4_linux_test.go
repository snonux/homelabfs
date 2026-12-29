package powercut

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// TestReview4TheReadsFillTheHistory: each start behind a cut of case 1 or 4 reads every file. The
// first look at an object in a start is journaled and so is its release, and without trim nothing
// ever takes them out. It counts them for a volume of a few files: about two operations for each
// file and start. From that follows after how many rounds the verifier's own commands get NO_SPACE
// (run r6, round 12), and that 3500 files leave no room for the second round.
//
// HFS_REVIEW_FILES=300 runs it as long as it takes, and says at which start the volume is full.
// HFS_REVIEW_UNPINNED=1 sets nfs_unpinned_reads, with which the reads take nothing.
func TestReview4TheReadsFillTheHistory(t *testing.T) {
	if !inOwnNet(t) {
		return
	}
	files, starts := 20, 4
	if n, err := strconv.Atoi(os.Getenv("HFS_REVIEW_FILES")); err == nil {
		files, starts = n, 40
	}
	r, err := PlanStart("rehearsal", shortDir(t), startReplay, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := r.Jobs[0]
	j.Start.Past[0].N = 2 * files
	if err := os.MkdirAll(filepath.Dir(j.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := initStart(t.Context(), 1, j); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{}
	if err := ReadJSON(daemonConfig(j.Dir), &config); err != nil {
		t.Fatal(err)
	}
	config["metrics"] = true
	unpinned := os.Getenv("HFS_REVIEW_UNPINNED") != ""
	if unpinned {
		config["nfs_unpinned_reads"] = true
	}
	if err := writeOver(daemonConfig(j.Dir), config); err != nil {
		t.Fatal(err)
	}
	env, err := daemonHere()
	if err != nil {
		t.Fatal(err)
	}
	s := j.Start.script(j.Seed)
	use := func() (n int64) {
		out, err := env.run(t.Context(), "status", "--config", daemonConfig(j.Dir))
		var status admin.Status
		if err != nil || json.Unmarshal(out, &status) != nil || len(status.Volumes) != 1 || status.Volumes[0].History == nil {
			t.Fatalf("%v: %s", err, out)
		}
		for _, l := range status.Volumes[0].History.Limits {
			if l.Name == "operations" {
				n = l.Use
			}
		}
		return n
	}
	for i := 1; i <= starts; i++ {
		var before, after int64
		err := runDaemon(j.Dir, func(d *served) error {
			before = use()
			got, err := d.client.snapshot()
			if err != nil {
				return err
			}
			if why := diff(got, s.model); why != "" {
				t.Errorf("start %d: %.300s", i, why)
			}
			after = use()
			if i%2 == 0 {
				return nil // the second start of a round only compares
			}
			return s.write(d, Stretch{modeChange, tailOps})
		})
		t.Logf("start %d (round %d): %d operations before the reads, %d behind them", i, (i+1)/2, before, after)
		if err != nil {
			if files > 20 && strings.Contains(err.Error(), "status 28") {
				t.Logf("full in start %d, round %d: %v", i, (i+1)/2, err)
				return
			}
			t.Fatal(err)
		}
		if n, want := after-before, int64(2*files); !unpinned && n != want || unpinned && n != 0 {
			t.Errorf("start %d: the reads of %d files took %d operations", i, files, n)
		}
	}
}

// TestReview4AFastMachineFillsCase2: the guard of PlanStartFiles counts the files of the plan. In
// case 2 a round writes for up to 10 s, one command every 20 ms and what it takes itself, and every
// second round makes files, which all later rounds compare. HFS_REVIEW_ROUNDS=12 runs the plan as it
// is, with a kill for the cut.
func TestReview4AFastMachineFillsCase2(t *testing.T) {
	rounds, err := strconv.Atoi(os.Getenv("HFS_REVIEW_ROUNDS"))
	if err != nil {
		t.Skip("minutes: only with HFS_REVIEW_ROUNDS")
	}
	if !inOwnNet(t) {
		return
	}
	root := shortDir(t)
	var before *RoundEvidence
	for n := 1; n <= rounds; n++ {
		r, err := PlanStart("rehearsal", root, startAfterLast, n, before)
		if err != nil {
			t.Fatal(err)
		}
		e := rehearse(t, r, nil, cutAll)
		old := e.Results[0]
		t.Logf("round %d: %d commands, %s %.200s", n, old.Logged, old.Outcome, old.Error)
		if old.Outcome != OutcomeOK {
			t.Fatalf("round %d ends the run", n)
		}
		before = &e
	}
}
