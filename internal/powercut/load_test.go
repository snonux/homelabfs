package powercut

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeEvidence puts made-up evidence into files as the driver leaves them.
func writeEvidence(t *testing.T, rounds []RoundEvidence) string {
	t.Helper()
	dir := t.TempDir()
	write := func(sub, name string, v any) {
		d := filepath.Join(dir, sub)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := WriteJSON(filepath.Join(d, name), v); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range rounds {
		sub := fmt.Sprintf("cut-%02d", e.Round.Number)
		write(sub, "round.json", e.Round)
		if e.Acks != nil {
			write(sub, "acks.json", e.Acks)
		}
		if e.Cut != nil {
			write(sub, "cut.json", e.Cut)
		}
		// The driver keeps the last left volume's result in a file of its own.
		i := slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == "left" })
		if i >= 0 {
			write(sub, "left.json", e.Results[i])
			e.Results = slices.Delete(slices.Clone(e.Results), i, i+1)
		}
		if e.Results != nil {
			write(sub, "verify.json", e.Results)
		}
	}
	planned(t, dir, strings.Repeat("a", 64))
	putText(t, dir, "state", "1 window started\n2 window passed\n3 finish passed\n")
	if err := os.WriteFile(filepath.Join(dir, "run"), []byte("o55-20270101-r1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(rounds) > 0 && rounds[0].Round.Number > 1 {
		return dir // the second half of a run
	}
	write("flush", "flush.json", FlushEvidence{Asked: 200, Synced: 230, Control: 3, SyncedDone: 200, ControlDone: 200})
	for i := range 4 {
		a := fullAttempt(i == 0)
		a.Name = fmt.Sprintf("o55-20270101-r1-full-%d", i+1)
		write("full", fmt.Sprintf("attempt-%d.json", i+1), a)
	}
	return dir
}

// TestJudgeAll reads whole evidence folders: one good window, two halves of
// one, and what is missing or broken.
func TestJudgeAll(t *testing.T) {
	all := func(dirs ...string) string {
		t.Helper()
		vs, err := JudgeAll(dirs, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return vs[len(vs)-1].Verdict
	}
	if got := all(writeEvidence(t, madeUp(12, Options{}))); got != Pass {
		t.Errorf("a good window: %s", got)
	}
	e := madeUp(12, Options{})
	first, second := writeEvidence(t, e[:6]), writeEvidence(t, e[6:])
	if got := all(first); got != Inconclusive {
		t.Errorf("half of it: %s", got)
	}
	if got := all(first, second); got != Pass {
		t.Errorf("both halves: %s", got)
	}
	e[11].Results, e[11].Cut = nil, nil
	if got := all(writeEvidence(t, e)); got != Inconclusive {
		t.Errorf("a cut without a verified result: %s", got)
	}
	e = madeUp(12, Options{})
	e[11].Results, e[11].Cut, e[11].Acks.CutAsked = nil, nil, false
	if got := all(writeEvidence(t, e)); got != Inconclusive {
		t.Errorf("a last round that never began, and nobody opened the volume before it: %s", got)
	}
	e[10].Results = append(e[10].Results, goodResult(Job{Name: "left", Kind: KindVolume, Reuse: true}))
	if got := all(writeEvidence(t, e)); got != Pass {
		t.Errorf("a last round that never began: %s", got)
	}
}

func TestJudgeAllBroken(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	if err := os.WriteFile(filepath.Join(dir, "flush", "flush.json"), []byte(`{"asked": 200}`), 0o600); err != nil {
		t.Fatal(err)
	}
	vs, err := JudgeAll([]string{dir}, Options{})
	if err != nil || vs[len(vs)-1].Verdict != Inconclusive || !strings.Contains(said(vs), "flush/flush.json cannot be read") {
		t.Errorf("no flush counts: %v\n%s", err, said(vs))
	}
	if err := os.WriteFile(filepath.Join(dir, "cut-03", "acks.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	vs, err = JudgeAll([]string{dir}, Options{})
	if err != nil || vs[len(vs)-1].Verdict != Inconclusive || !strings.Contains(said(vs), "cut-03/acks.json cannot be read") {
		t.Errorf("broken evidence: %v\n%s", err, said(vs))
	}
	if _, err := JudgeAll([]string{filepath.Join(dir, "none")}, Options{}); err == nil {
		t.Error("no evidence was judged")
	}
}
