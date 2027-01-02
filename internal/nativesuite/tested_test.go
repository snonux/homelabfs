package nativesuite

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The driver has the same parts, and the test that it makes of each name is the one that the judge looks for, and is there.
func TestTheDriverAndTheJudgeHaveTheSameTests(t *testing.T) {
	driver, err := os.ReadFile("../../tools/lab/native-suite-window.sh")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range Tests {
		names = append(names, p.Name)
		test := "TestLab"
		for word := range strings.SplitSeq(p.Name, "-") {
			test += strings.ToUpper(word[:1]) + word[1:]
		}
		test += "ThreeVMs"
		if v := judgeLog(t, p, "--- PASS: "+test+" (1.00s)\nPASS\n"); v.Word != Held {
			t.Errorf("%s does not hold by %s: %v", p.Name, test, v.Why)
		}
		if out, err := filepath.Glob("../daemoncli/rows*_test.go"); err != nil || !inOne(t, out, "func "+test+"(t *testing.T)") {
			t.Errorf("there is no %s", test)
		}
	}
	if line := regexp.MustCompile(`(?m)^ROWS=\((.*)\)$`).FindSubmatch(driver); line == nil || string(line[1]) != strings.Join(names, " ") {
		t.Errorf("the driver has %q, and the judge %q", line, names)
	}
}

func inOne(t *testing.T, files []string, text string) bool {
	t.Helper()
	for _, name := range files {
		raw, err := os.ReadFile(name) //nolint:gosec // of this repository
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(text)) {
			return true
		}
	}
	return false
}

func judgeLog(t *testing.T, p Part, log string) Verdict {
	t.Helper()
	dir := t.TempDir()
	at := filepath.Join(dir, "parts", p.Name)
	if err := os.MkdirAll(at, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"test.log": log, "part.json": `{"outcome": "complete"}`} {
		if text == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(at, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := LoadPart(dir, p.Name)
	if err != nil {
		t.Fatal(err)
	}
	return Judge(p, r, PartRecord{})
}

// Only a log that says once, and last, that this very test passed is taken.
func TestATestedPartTakesNoOtherLog(t *testing.T) {
	p := Tests[2]
	const pass = "--- PASS: TestLabRowFullDiskThreeVMs (1.00s)\n"
	for log, word := range map[string]string{
		pass + "PASS\n": Held,
		"--- FAIL: TestLabRowFullDiskThreeVMs (1.00s)\nFAIL\n": Failed,
		"--- SKIP: TestLabRowFullDiskThreeVMs (0.00s)\nPASS\n": Inconclusive,
		"--- PASS: TestLabRowSlowPairThreeVMs (1.00s)\nPASS\n": Inconclusive,
		"=== RUN   TestLabRowFullDiskThreeVMs\n":               Inconclusive,
		pass + pass + "PASS\n":                                 Inconclusive,
		pass + "panic: behind it\n":                            Inconclusive,
		"    x.go:1: " + pass + "PASS\n":                       Inconclusive,
		"testing: warning: no tests to run\nPASS\n":            Inconclusive,
		"": Inconclusive,
	} {
		if v := judgeLog(t, p, log); v.Word != word {
			t.Errorf("%q: %s %v, want %s", log, v.Word, v.Why, word)
		}
	}
}
