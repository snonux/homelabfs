package powercut

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// complete is a folder of evidence with every case and with every optional part.
func complete(t *testing.T) string {
	t.Helper()
	e := madeUp(12, Options{Trim: true, Undo: true})
	r := result(e, 0, "reuse")
	r.Reused, r.Fallback, r.Block = false, rewrote, lostWrite()
	delete(e[1].Acks.Held, "start")
	e[1].Acks.Missed = map[string]Miss{"start": {Why: rewrote, Block: lostWrite()}}
	r = result(e, 0, "plain")
	r.Outcome, r.Tail = OutcomeTorn, &Tail{File: "s", At: 738, Size: 985}
	return writeEvidence(t, e)
}

// cut is one place in a JSON tree and a tree without it.
type cutTree struct {
	path    string
	without any
}

// cuts returns every way to leave out one field, key or element below v. Lists of
// plain values only describe.
func cuts(v any, path string) (out []cutTree) {
	below := func(at string, x any, set func(any) any) {
		for _, c := range cuts(x, at) {
			out = append(out, cutTree{c.path, set(c.without)})
		}
	}
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			with := func(put bool, y any) any {
				m := map[string]any{}
				for k2, x2 := range v {
					m[k2] = x2
				}
				if delete(m, k); put {
					m[k] = y
				}
				return m
			}
			out = append(out, cutTree{path + "." + k, with(false, nil)})
			below(path+"."+k, x, func(y any) any { return with(true, y) })
		}
	case []any:
		for i, x := range v {
			if _, plain := x.(map[string]any); !plain {
				continue
			}
			at := path + "[" + strconv.Itoa(i) + "]"
			out = append(out, cutTree{at, slices.Delete(slices.Clone(v), i, i+1)})
			below(at, x, func(y any) any { c := slices.Clone(v); c[i] = y; return c })
		}
	}
	return out
}

// TestNothingMissingPasses takes each field, key and element of each file away in
// turn, then each file: no PASS, except for the driver's state. A field of a list is taken once for all elements,
// for the check is the same for each; an element itself is taken every time.
func TestNothingMissingPasses(t *testing.T) {
	dir := complete(t)
	verdict := func() string {
		vs, err := JudgeAll([]string{dir}, Options{})
		if err != nil {
			return "error"
		}
		return vs[len(vs)-1].Verdict
	}
	if got := verdict(); got != Pass {
		vs, err := JudgeAll([]string{dir}, Options{})
		t.Fatalf("the complete evidence: %v\n%s", err, said(vs))
	}
	index := regexp.MustCompile(`\[\d+\]`)
	seen := map[string]bool{}
	tried := 0
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(dir, p)
		if err := os.Remove(p); err != nil {
			return err
		}
		if name == "state" { // named, and it bars no PASS: TestHowTheWindowEnded
			expect(t, "no state", Pass, "its state is missing", dir)
		} else if verdict() == Pass {
			t.Errorf("PASS without %s", name)
		}
		// Rounds 3 to 11 have the same files; round 12 has left.json too.
		var tree any
		if strings.HasSuffix(name, ".json") && !regexp.MustCompile(`cut-(0[3-9]|1[01])`).MatchString(name) && json.Unmarshal(raw, &tree) == nil {
			for _, c := range cuts(tree, "") {
				key := e.Name() + index.ReplaceAllString(c.path, "[]")
				if !strings.HasSuffix(c.path, "]") && seen[key] {
					continue
				}
				seen[key] = true
				tried++
				less, _ := json.Marshal(c.without)
				if err := os.WriteFile(p, less, 0o600); err != nil {
					return err
				}
				if verdict() == Pass {
					t.Errorf("PASS without %s of %s", c.path, name)
				}
			}
			if err := os.WriteFile(p, raw[:len(raw)/2], 0o600); err != nil {
				return err
			}
			if verdict() == Pass {
				t.Errorf("PASS with half of %s", name)
			}
		}
		return os.WriteFile(p, raw, 0o600)
	})
	if err != nil || tried < 150 {
		t.Fatalf("%d fields tried: %v", tried, err)
	}
	if got := verdict(); got != Pass {
		t.Errorf("the evidence was not put back: %s", got)
	}
}

// TestOldRuns reads r3 and r4 as they are on main: their cut rounds pass and their full
// volumes opened, but nobody measured how their journals ended, nor looked at the blocks
// behind their 20 rebuilds. No other run may lack their fields.
func TestOldRuns(t *testing.T) {
	results := filepath.Join("..", "..", "docs", "lab", "results")
	dirs := []string{filepath.Join(results, "20261223-power-cut-r3"), filepath.Join(results, "20261223-power-cut-r4")}
	vs, err := JudgeAll(dirs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		want := Pass
		switch v.Name {
		case CaseFull, "all":
			want = Inconclusive
		case "torn tails", CaseInside:
			want = Counted
		}
		if v.Verdict != want {
			t.Errorf("%s is %s, want %s: %v", v.Name, v.Verdict, want, v.Why)
		}
	}
	if !strings.Contains(said(vs), "20 rebuilds are not explained") {
		t.Errorf("the rebuilds of r3 and r4 are not counted:\n%s", said(vs))
	}
	to := filepath.Join(t.TempDir(), "r3")
	if err := os.CopyFS(to, os.DirFS(dirs[0])); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(to, "run"), []byte("power-cut-20270101-r9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if vs, err := JudgeAll([]string{to}, Options{}); err != nil || !strings.Contains(said(vs), "nothing of it is judged") || !strings.Contains(said(vs), "INCONCLUSIVE all: ") {
		t.Errorf("a new run without its fields was judged: %v\n%s", err, said(vs))
	}
}

// TestAStepWithoutItsFile: a step that began and left no result is named, also if what
// is left would be enough for a PASS.
func TestAStepWithoutItsFile(t *testing.T) {
	put := func(t *testing.T, dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "full", name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	move := func(t *testing.T, dir, from, to string) {
		t.Helper()
		if err := os.Rename(filepath.Join(dir, "full", from), filepath.Join(dir, "full", to)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		why   string
		spoil func(t *testing.T, dir string)
	}{
		{"full has no attempt-5.json", func(t *testing.T, dir string) { put(t, dir, "fill-5.json") }},
		{"full has no attempt-2.json", func(t *testing.T, dir string) {
			if err := WriteJSON(filepath.Join(dir, "full", "attempt-5.json"), fullAttempt(true)); err != nil {
				t.Fatal(err)
			}
			move(t, dir, "attempt-2.json", "lost")
		}},
		{"round 1 is of run", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "run"), []byte("o55-20270101-r2\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"without its run's name", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "run")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		dir := writeEvidence(t, madeUp(12, Options{}))
		tc.spoil(t, dir)
		vs, err := JudgeAll([]string{dir}, Options{})
		if err != nil || vs[0].Verdict != Inconclusive || vs[len(vs)-1].Verdict != Inconclusive || !strings.Contains(said(vs), tc.why) {
			t.Errorf("%s: %v\n%s", tc.why, err, said(vs))
		}
	}
}
