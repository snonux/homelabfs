package powercut

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What a folder can hold besides good evidence (findings T3 to T6 of the review of the
// tool).

func putText(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// expect judges the folders and asks for the last verdict and a text.
func expect(t *testing.T, name, want, why string, dirs ...string) {
	t.Helper()
	vs, err := JudgeAll(dirs, Options{})
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	if v := vs[len(vs)-1].Verdict; v != want || !strings.Contains(said(vs), why) {
		t.Errorf("%s: %s, want %s because of %q:\n%s", name, v, want, why, said(vs))
	}
}

// TestCopiedEvidence: the same measurement counts once, whatever its folder or file is
// called, and the copy is named.
func TestCopiedEvidence(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	raw, err := os.ReadFile(filepath.Join(dir, "full", "attempt-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	putText(t, dir, "full/attempt-5.json", string(raw))
	expect(t, "a fifth attempt that is the first", Inconclusive, "attempt-5.json holds o55-20270101-r1-full-1", dir)

	e := madeUp(12, Options{})
	e[4].Cut.BootBefore = e[3].Cut.BootBefore
	expect(t, "one cut in two rounds", Inconclusive, "round 5 has the cut of round 4", writeEvidence(t, e))

	// The same attempts under another run's name, given together.
	first, second := writeEvidence(t, madeUp(12, Options{})), writeEvidence(t, nil)
	putText(t, second, "run", "o55-20270101-r2\n")
	expect(t, "the attempts of another run", Inconclusive, "is attempt 1 again", first, second)

	// A copied cut hides no loss.
	e = madeUp(12, Options{})
	e[4].Cut.BootBefore = e[3].Cut.BootBefore
	result(e, 4, "plain").Outcome = OutcomeLost
	expect(t, "a loss in a copied round", Fail, "round 5 plain", writeEvidence(t, e))
}

// TestHowTheWindowEnded: a failed window can pass, for all that it cut is judged, but it
// is named in the first and in the last verdict.
func TestHowTheWindowEnded(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	if err := os.Remove(filepath.Join(dir, "state")); err != nil {
		t.Fatal(err)
	}
	expect(t, "no state", Pass, "its state is missing", dir)
	for _, tc := range []struct{ state, why string }{
		{"1 window started\n2 window failed\n3 finish passed\n", "window failed"},
		{"1 window started\n3 finish passed\n", "not how it ended"},
		{"1 window started\n2 cut-01 passed\n", "no end: it runs yet, or its driver was killed"},
		{"", "missing or empty"},
		{"\n", "missing or empty"},
		{"1 plan passed\n2 facts passed\n", "names no window"},
		{"1 window sta", "which is no end"},
		{"1 window start\n", "which is no end"},
		{"1 window started\n2 window passed\n3 finish failed\n4 finish passed\n", ""},
	} {
		putText(t, dir, "state", tc.state)
		vs, err := JudgeAll([]string{dir}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []Verdict{vs[0], vs[len(vs)-1]} {
			text := strings.Join(v.Why, "\n")
			if v.Verdict != Pass || !strings.Contains(text, tc.why) || (tc.why == "") == strings.Contains(text, "its state ") {
				t.Errorf("%q: %+v", tc.state, v)
			}
		}
	}
}

// TestALossInAFileThatIsCutOff: what an unreadable result says of a loss is a FAIL.
func TestALossInAFileThatIsCutOff(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"cut-07/verify.json", `[{"job": "plain", "outcome": "lost", "err`, Fail},
		{"cut-07/verify.json", `[{"job": "plain", "outcome": "ok", "err`, Inconclusive},
		{"full/attempt-2.json", `{"result": {"outcome": "refused"`, Fail},
	} {
		dir := writeEvidence(t, madeUp(12, Options{}))
		putText(t, dir, tc.name, tc.text)
		expect(t, tc.text, tc.want, tc.name+" cannot be read", dir)
	}
	e := madeUp(12, Options{})
	result(e, 6, "plain").Outcome = OutcomeLost
	dir := writeEvidence(t, e)
	putText(t, dir, "cut-07/round.json", "")
	expect(t, "no plan beside a loss", Fail, "cut-07/verify.json cannot be judged", dir)
}

// TestOtherToolsAreNamed: the scripts and the recorder of two runs differ, each alone.
func TestOtherToolsAreNamed(t *testing.T) {
	e := madeUp(12, Options{})
	first, second := writeEvidence(t, e[:6]), writeEvidence(t, e[6:])
	raw, err := os.ReadFile(filepath.Join(second, "plan.sha256sums"))
	if err != nil {
		t.Fatal(err)
	}
	for digit, why := range map[string]string{"1": "different scripts: power-cut-window.sh", "2": "different recorders"} {
		putText(t, second, "plan.sha256sums", strings.Replace(string(raw), strings.Repeat(digit, 64), strings.Repeat("9", 64), 1))
		expect(t, why, Pass, why, first, second)
	}
}

// TestAVMIsNotTheLab: the evidence of power-cut-vm.sh is judged alone and says what it
// is; beside a lab run it is refused.
func TestAVMIsNotTheLab(t *testing.T) {
	lab, vm := writeEvidence(t, madeUp(12, Options{})), writeEvidence(t, madeUp(12, Options{}))
	sums := fmt.Sprintf("%064d  tools/lab/power-cut-vm.sh\n%064d  ~/x/hfs-powercut.freebsd\n", 1, 2)
	putText(t, vm, "plan.sha256sums", sums)
	putText(t, vm, "run", "o55-20270101-r1\n")
	expect(t, "alone", Pass, "NOT the lab", vm)
	if err := os.RemoveAll(filepath.Join(vm, "cut-01")); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 12; i++ {
		if err := os.RemoveAll(filepath.Join(vm, fmt.Sprintf("cut-%02d", i))); err != nil {
			t.Fatal(err)
		}
	}
	for _, dirs := range [][]string{{lab, vm}, {vm, lab}} {
		if vs, err := JudgeAll(dirs, Options{}); err == nil || !strings.Contains(err.Error(), "never counted together") {
			t.Errorf("%v\n%s", err, said(vs))
		}
	}
}
