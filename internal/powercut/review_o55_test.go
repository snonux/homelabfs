package powercut

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Reviewer's attacks, round 3 (review branch only, dropped at merge). Each
// tries to get a PASS out of bad evidence. They print and assert nothing.

func attack(t *testing.T, name string, dirs ...string) {
	t.Helper()
	vs, err := JudgeAll(dirs, Options{})
	if err != nil {
		t.Logf("%-52s error: %v", name, err)
		return
	}
	all := vs[len(vs)-1]
	t.Logf("%-52s %s\n    runs: %s\n    all: %s", name, all.Verdict, strings.Join(vs[0].Why, " | "), strings.Join(all.Why, " | "))
}

func empty(t *testing.T, dir, sub string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, sub, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReviewAttacks(t *testing.T) {
	good := func() []RoundEvidence { return madeUp(12, Options{}) }
	attack(t, "good", writeEvidence(t, good()))

	e := good()
	result(e, 3, "plain").At = 499
	attack(t, "lost write", writeEvidence(t, e))

	e = good()
	result(e, 3, "plain").At = 499
	e[3].Acks.CutAsked = false
	attack(t, "lost write, cut never asked for", writeEvidence(t, e))

	e = good()
	result(e, 3, "plain").At = 499
	e[3].Acks = nil
	attack(t, "lost write, no acks.json", writeEvidence(t, e))

	for _, sub := range []string{"cut-01", "cut-05", "cut-12"} {
		e = good()
		result(e, 0, "plain").At, result(e, 4, "plain").At = 499, 499
		result(e, 11, "plain").At = 499
		for i, d := range []string{"cut-01", "cut-05", "cut-12"} {
			if d != sub { // only the emptied round had the loss
				result(e, []int{0, 4, 11}[i], "plain").At = 501
			}
		}
		dir := writeEvidence(t, e)
		empty(t, dir, sub)
		attack(t, sub+" had a loss and was emptied", dir)
	}

	e = good()
	e[5].Cut.BootAfter = e[5].Cut.BootBefore
	attack(t, "one cut hit nothing (same boot)", writeEvidence(t, e))
	e = good()
	for i := range e {
		e[i].Cut.BootAfter = e[i].Cut.BootBefore
	}
	attack(t, "all cuts hit nothing", writeEvidence(t, e))
	e = append(good(), uncutRound(t, true, "N start\nE x"))
	e[12].Acks = nil
	attack(t, "the recorder of round 13 was killed", writeEvidence(t, e))

	// A start refused with an open answer, and one refused in a cut round.
	attack(t, "refused start, no cut", writeEvidence(t, append(good(), uncutRound(t, true, "N start index.db: checksum mismatch\nE x"))))
	e = good()
	delete(e[5].Acks.Held, "start")
	e[5].Acks.Missed = map[string]Miss{"start": {Error: "index.db: checksum mismatch"}}
	attack(t, "refused start, cut round", writeEvidence(t, e))

	// A short run has flush and cuts, but no full, j0 or bench.
	short := writeEvidence(t, good())
	empty(t, short, "full")
	attack(t, "a --short run of 12 rounds", short)

	// One run twice, by path and as a copy.
	dir := writeEvidence(t, good())
	attack(t, "a run twice", dir, dir)
	attack(t, "a run and its copy", dir, writeEvidence(t, good()))
	other := writeEvidence(t, good())
	if err := os.Remove(filepath.Join(other, "plan.sha256sums")); err != nil {
		t.Fatal(err)
	}
	attack(t, "a run without its sums", other)
}
