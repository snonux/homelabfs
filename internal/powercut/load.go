package powercut

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Load reads the cut rounds of one window's evidence: DIR/cut-NN with
// round.json, acks.json, cut.json, verify.json and, for the last round, left.json
// (the result of the volume that no later round opens). A file that is missing is a
// step that did not finish, which the judge has to know; a file that cannot
// be read is an error. A round whose folder is empty never got a plan, because
// the guest did not start: unplanned names it.
func Load(dir string, old bool) (rounds []RoundEvidence, unplanned []string, err error) {
	dirs, err := filepath.Glob(filepath.Join(dir, "cut-[0-9][0-9]"))
	if err != nil {
		return nil, nil, err
	}
	for _, d := range dirs {
		files, err := os.ReadDir(d)
		if err != nil {
			return nil, nil, err
		}
		if len(files) == 0 {
			unplanned = append(unplanned, filepath.Base(d))
			continue
		}
		e, err := loadRound(d, old)
		if err != nil {
			return nil, nil, err
		}
		rounds = append(rounds, e)
	}
	return rounds, unplanned, nil
}

func loadRound(d string, old bool) (e RoundEvidence, err error) {
	loadFile := func(dir, name string, v any) (bool, error) { return loadFile(dir, name, v, old) }
	e = RoundEvidence{Acks: &Acks{}, Cut: &Cut{}, old: old}
	if ok, err := loadFile(d, "round.json", &e.Round); err != nil || !ok {
		return e, errors.Join(err, fmt.Errorf("powercut: %s has no readable plan", d))
	}
	if err := e.Round.Validate(); err != nil {
		return e, err
	}
	if ok, err := loadFile(d, "acks.json", e.Acks); err != nil {
		return e, err
	} else if !ok {
		e.Acks = nil
	}
	if ok, err := loadFile(d, "cut.json", e.Cut); err != nil {
		return e, err
	} else if !ok {
		e.Cut = nil
	}
	if _, err := loadFile(d, "verify.json", &e.Results); err != nil {
		return e, err
	}
	var left Result
	if ok, err := loadFile(d, "left.json", &left); err != nil {
		return e, err
	} else if ok {
		e.Results = append(e.Results, left)
	}
	return e, nil
}

// loadFile reads one file of evidence, if it is there. Every field has to be in it,
// except in the runs from before that was so.
func loadFile(dir, name string, v any, old bool) (bool, error) {
	err := ReadJSON(filepath.Join(dir, name), v)
	if err == nil && !old {
		err = whole(filepath.Join(dir, name), v)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// run is what one folder holds, whatever became of its window.
type run struct {
	name, build string // build: the sum of the binary that ran in the guest, or ""
	rounds      []RoundEvidence
	unplanned   []string
	missing     []string // files that must be there and are not
	flush       *FlushEvidence
	attempts    []FullAttempt
}

func loadRun(dir string) (r run, err error) {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return r, fmt.Errorf("powercut: no evidence in %s", dir)
	}
	if r.name, r.build, err = identity(dir); err != nil {
		return r, err
	}
	old := slices.Contains(oldRuns, r.name)
	if r.rounds, r.unplanned, err = Load(dir, old); err != nil {
		return r, err
	}
	for _, e := range r.rounds {
		if e.Round.Run != r.name {
			r.missing = append(r.missing, fmt.Sprintf("round %d is of run %q", e.Round.Number, e.Round.Run))
		}
	}
	var f FlushEvidence
	if ok, err := loadFile(filepath.Join(dir, "flush"), "flush.json", &f, old); err != nil {
		return r, err
	} else if ok {
		r.flush = &f
	} else if _, err := os.Stat(filepath.Join(dir, "flush")); err == nil {
		r.missing = append(r.missing, "flush began and has no flush.json")
	}
	return r, r.loadFull(filepath.Join(dir, "full"), old)
}

// loadFull reads the attempts 1, 2, ... of a run. A number that is left out, or a fill
// without its attempt, is a file that is missing.
func (r *run) loadFull(dir string, old bool) error {
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	last := 0
	for _, f := range files {
		name := strings.TrimSuffix(f.Name(), ".json")
		_, number, _ := strings.Cut(name, "-")
		if n, err := strconv.Atoi(number); err == nil && name != f.Name() {
			last = max(last, n)
		}
	}
	for k := 1; k <= last; k++ {
		var a FullAttempt
		name := fmt.Sprintf("attempt-%d.json", k)
		if ok, err := loadFile(dir, name, &a, old); err != nil {
			return err
		} else if !ok {
			r.missing = append(r.missing, "full has no "+name)
			continue
		}
		r.attempts = append(r.attempts, a)
	}
	return nil
}

// identity reads the run's name and the sum of its guest binary, as the driver's
// `plan` left them.
func identity(dir string) (name, build string, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "run"))
	switch {
	case err == nil:
		name = strings.TrimSpace(string(raw))
	case !errors.Is(err, fs.ErrNotExist):
		return "", "", err
	}
	raw, err = os.ReadFile(filepath.Join(dir, "plan.sha256sums"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", "", err
	}
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) == 2 && len(f[0]) == 64 && strings.HasSuffix(f[1], "/hfs-powercut.freebsd") {
			build = f[0]
		}
	}
	return name, build, nil
}

// JudgeAll judges the evidence of one or more windows. The flush and full
// verdicts come from all of them too; a part that no window has is
// inconclusive. The first verdict says what was read and whether it belongs
// together, the last is the one on everything.
func JudgeAll(dirs []string, o Options) ([]Verdict, error) {
	var runs []run
	var rounds []RoundEvidence
	var attempts []FullAttempt
	flush := JudgeFlush(FlushEvidence{})
	for _, dir := range dirs {
		r, err := loadRun(dir)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
		rounds = append(rounds, r.rounds...)
		attempts = append(attempts, r.attempts...)
		if r.flush == nil {
			continue
		}
		if v := JudgeFlush(*r.flush); worse(v.Verdict, flush.Verdict) || flush.Verdict == Inconclusive {
			flush = v
		}
	}
	if err := onlyOnce(rounds); err != nil {
		return nil, err
	}
	read := judgeRuns(runs)
	cuts := JudgeCuts(rounds, o)
	all := cuts[len(cuts)-1]
	out := append([]Verdict{read}, cuts[:len(cuts)-1]...)
	rest := append([]Verdict{flush}, JudgeFull(attempts)...)
	out = append(out, rest...)
	for _, v := range append([]Verdict{read}, rest...) {
		if v.Verdict != Pass {
			all.Why = append(all.Why, v.Name+" is "+v.Verdict)
		}
		if worse(v.Verdict, all.Verdict) {
			all.Verdict = v.Verdict
		}
	}
	return append(out, all), nil
}

// onlyOnce refuses a round that is there twice: it would count twice.
func onlyOnce(rounds []RoundEvidence) error {
	seen := map[string]bool{}
	for _, e := range rounds {
		k := fmt.Sprintf("round %d of %s", e.Round.Number, e.Round.Run)
		if seen[k] {
			return fmt.Errorf("powercut: %s was given twice", k)
		}
		seen[k] = true
	}
	return nil
}

// judgeRuns names every run that was read, with its rounds and its build. Rounds
// of different builds are no evidence for one of them, so two builds, or a run
// that does not say its build, are INCONCLUSIVE.
func judgeRuns(runs []run) Verdict {
	v := Verdict{Name: "runs", Verdict: Pass}
	builds := map[string]bool{}
	for _, r := range runs {
		build := "no sum of the FreeBSD binary in plan.sha256sums"
		if r.build != "" {
			build = "FreeBSD binary " + r.build[:12]
		} else {
			v.Verdict = Inconclusive
		}
		builds[r.build] = true
		if r.name == "" {
			v.Verdict = Inconclusive
			r.name = "a folder without its run's name"
		}
		for _, m := range r.missing {
			v.Verdict = Inconclusive
			v.Why = append(v.Why, r.name+": "+m)
		}
		v.Why = append(v.Why, fmt.Sprintf("%s: %s, %s", r.name, numbers(r.rounds), build))
		for _, d := range r.unplanned {
			v.Why = append(v.Why, fmt.Sprintf("%s: %s is empty: the round never began", r.name, d))
		}
	}
	if len(builds) > 1 {
		v.Verdict = Inconclusive
		v.Why = append(v.Why, "these runs are of different builds: judge the runs of one build together")
	}
	v.Why = append(v.Why, "nothing else was read: every run that began has to be given, also one that ended early")
	return v
}

// numbers is the list of rounds as text.
func numbers(rounds []RoundEvidence) string {
	if len(rounds) == 0 {
		return "no round"
	}
	first, last := rounds[0].Round.Number, rounds[len(rounds)-1].Round.Number
	if len(rounds) > 1 && last-first == len(rounds)-1 { // Load gives them in order
		return fmt.Sprintf("rounds %d to %d", first, last)
	}
	var n []string
	for _, e := range rounds {
		n = append(n, fmt.Sprint(e.Round.Number))
	}
	return "round " + strings.Join(n, ", ")
}

// worse orders PASS, INCONCLUSIVE, FAIL.
func worse(a, b string) bool {
	rank := map[string]int{Pass: 0, Inconclusive: 1, Fail: 2}
	return rank[a] > rank[b]
}
