package powercut

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// run is what one folder holds, whatever became of its window.
type run struct {
	dir, name, build string // build: the sum of the binary that ran in the guest, or ""
	// old: one of oldRuns. vm: a run of power-cut-vm.sh, which is no lab run.
	old, vm bool
	// sums are those of every other file that `plan` listed, by its base name.
	sums      map[string]string
	rounds    []RoundEvidence
	starts    []RoundEvidence // those of the start cases (start_plan.go), in start-C/cut-NN
	unplanned []string
	// missing are files that must be there and are not, or cannot be read; losses
	// what a file says all the same that cannot be read whole.
	missing, losses []string
	// ended says that the window did not end well, or that nobody knows ("" if it did).
	ended    string
	flush    *FlushEvidence
	attempts []FullAttempt
}

func (r *run) lacks(format string, args ...any) {
	r.missing = append(r.missing, fmt.Sprintf(format, args...))
}

// lossText is a result in the text of a file that is no whole result file.
var lossText = regexp.MustCompile(`"outcome":\s*"(` + OutcomeLost + `|` + OutcomeWrong + `|` + OutcomeRefused + `)"`)

// file reads one file of evidence into v, if it is there. A driver that dies while it
// writes leaves a part of a file: that is a hole with its name, and everything else is
// judged. Every field has to be in it, except in the runs from before that was so. v
// counts for nothing if file returns false.
func (r *run) file(name string, v any) bool {
	path := filepath.Join(r.dir, name)
	err := ReadJSON(path, v)
	if err == nil && !r.old {
		err = whole(path, v)
	}
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return err == nil
	}
	r.lacks("%s cannot be read: %v", name, err)
	r.lossIn(name)
	return false
}

// lossIn keeps the loss that an unreadable result file names.
func (r *run) lossIn(name string) {
	raw, _ := os.ReadFile(filepath.Join(r.dir, name))
	if m := lossText.FindSubmatch(raw); m != nil {
		r.losses = append(r.losses, fmt.Sprintf("%s cannot be judged, but it has a volume that is %q", name, m[1]))
	}
}

// text reads a file of the driver that is no JSON.
func (r *run) text(name string) string {
	raw, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.lacks("%s cannot be read: %v", name, err)
	}
	return string(raw)
}

func loadRun(dir string) (r run, err error) {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return r, fmt.Errorf("powercut: no evidence in %s", dir)
	}
	r = run{dir: dir, sums: map[string]string{}}
	r.name = strings.TrimSpace(r.text("run"))
	r.old = slices.Contains(oldRuns, r.name)
	r.readSums()
	r.ended = windowEnd(r.text("state"))
	dirs, err := filepath.Glob(filepath.Join(dir, "cut-[0-9][0-9]"))
	if err != nil {
		return r, err
	}
	for _, d := range dirs {
		if e, ok := r.loadRound(filepath.Base(d)); ok {
			r.rounds = append(r.rounds, e)
		}
	}
	r.loadStarts()
	var f FlushEvidence
	if r.file("flush/flush.json", &f) {
		r.flush = &f
	} else if _, err := os.Stat(filepath.Join(dir, "flush")); err == nil {
		r.lacks("flush began and has no flush.json")
	}
	r.loadFull()
	return r, nil
}

// readSums reads the driver's list of what it runs. The list of power-cut-vm.sh names
// that script itself, so no run of it can pass for one of the lab.
func (r *run) readSums() {
	for line := range strings.Lines(r.text("plan.sha256sums")) {
		f := strings.Fields(line)
		if len(f) != 2 || len(f[0]) != 64 {
			continue
		}
		switch name := filepath.Base(f[1]); name {
		case "hfs-powercut.freebsd":
			r.build = f[0]
		default:
			r.sums[name] = f[0]
			r.vm = r.vm || name == "power-cut-vm.sh"
		}
	}
}

// windowEnd reads the driver's state. The driver judges after each case, so a window that
// runs yet has no end either; the verdict that counts is made afterwards.
func windowEnd(state string) string {
	window, finish := "", false
	for line := range strings.Lines(state) {
		switch f := strings.Fields(line); {
		case len(f) < 3:
		case f[1] == "window":
			window, finish = f[2], false
		case f[1] == "finish":
			finish = true
		}
	}
	switch {
	case window == "failed":
		return "its state says 'window failed': a step ended the window early"
	case strings.TrimSpace(state) == "":
		return "its state is missing or empty: nobody knows how the window ended"
	case window == "":
		return "its state names no window: nobody knows how it ended"
	case window == "started" && finish:
		return "its state says that the window began, and not how it ended"
	case window == "started":
		return "its state says that the window began, and no end: it runs yet, or its driver was killed"
	case window != "passed":
		return "its state says 'window " + window + "', which is no end"
	}
	return ""
}

// loadRound reads DIR/cut-NN: round.json, acks.json, cut.json, verify.json and, for the
// last round, left.json (the result of the volume that no later round opens). A round
// whose folder is empty never got a plan, because the guest did not start.
func (r *run) loadRound(d string) (e RoundEvidence, ok bool) {
	files, err := os.ReadDir(filepath.Join(r.dir, d))
	if err != nil {
		r.lacks("%s cannot be read: %v", d, err)
		return e, false
	}
	if len(files) == 0 {
		r.unplanned = append(r.unplanned, d)
		return e, false
	}
	e = RoundEvidence{old: r.old}
	planned := r.file(d+"/round.json", &e.Round)
	if planned {
		err = e.Round.Validate()
	}
	if !planned || err != nil {
		r.lacks("%s has no readable plan, so nothing of it is judged", d)
		r.lossIn(d + "/verify.json")
		r.lossIn(d + "/left.json")
		return e, false
	}
	if filepath.Base(d) != fmt.Sprintf("cut-%02d", e.Round.Number) {
		r.lacks("%s holds round %d: copied or renamed", d, e.Round.Number)
	}
	if e.Round.Run != r.name {
		r.lacks("round %d is of run %q", e.Round.Number, e.Round.Run)
	}
	var a Acks
	var c Cut
	var results []Result
	var left Result
	if r.file(d+"/acks.json", &a) {
		e.Acks = &a
	}
	if r.file(d+"/cut.json", &c) {
		e.Cut = &c
	}
	if r.file(d+"/verify.json", &results) {
		e.Results = results
	}
	if r.file(d+"/left.json", &left) {
		e.Results = append(e.Results, left)
	}
	return e, true
}

// loadStarts reads the rounds of the start cases. Each has to lie in the folder of its case.
func (r *run) loadStarts() {
	dirs, _ := filepath.Glob(filepath.Join(r.dir, "start-[0-9]", "cut-[0-9][0-9]"))
	for _, d := range dirs {
		d, _ = filepath.Rel(r.dir, d)
		e, ok := r.loadRound(d)
		if !ok {
			continue
		}
		if j, is := e.start(); !is || startCase(j.Start.Case) != filepath.Dir(d) {
			r.lacks("%s holds a round of something else: copied or renamed", d)
			continue
		}
		r.starts = append(r.starts, e)
	}
}

// loadFull reads the attempts 1, 2, ... of a run. A number that is left out, or a fill
// without its attempt, is a file that is missing. The name of an attempt says of which
// run it is and which one (FullJob).
func (r *run) loadFull() {
	files, err := os.ReadDir(filepath.Join(r.dir, "full"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.lacks("full cannot be read: %v", err)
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
		if !r.file("full/"+name, &a) {
			r.lacks("full has no %s", name)
			continue
		}
		if strings.Contains(a.Name, fullName) && a.Name != r.name+fullName+strconv.Itoa(k) {
			r.lacks("full/%s holds %s: copied or renamed", name, a.Name)
		}
		a.old = r.old
		r.attempts = append(r.attempts, a)
	}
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
	if err := belongTogether(runs, rounds); err != nil {
		return nil, err
	}
	markCopies(attempts)
	read, named := judgeRuns(runs)
	cuts := JudgeCuts(rounds, o)
	all := cuts[len(cuts)-1]
	cuts = append(cuts[:len(cuts)-1:len(cuts)-1], append(startsOf(runs), all)...)
	out := append([]Verdict{read}, cuts[:len(cuts)-1]...)
	rest := append([]Verdict{flush}, JudgeFull(attempts)...)
	out = append(out, rest...)
	all.Why = append(all.Why, named...)
	for _, v := range slices.Concat([]Verdict{read}, startsOf(runs), rest) {
		if v.Verdict != Pass && v.Verdict != Counted {
			all.Why = append(all.Why, v.Name+" is "+v.Verdict)
		}
		if worse(v.Verdict, all.Verdict) {
			all.Verdict = v.Verdict
		}
	}
	return append(out, all), nil
}

// startsOf judges the start cases of each run by itself: their volumes are the run's own.
func startsOf(runs []run) (out []Verdict) {
	for _, r := range runs {
		out = append(out, JudgeStarts(r.starts, nil)...)
	}
	return out
}

// JudgeStartRun judges the start cases of the one run in dir, and nothing else of it: that no
// other case was run says nothing against them. A case of asked that has no round is
// INCONCLUSIVE. The last verdict is the one on all.
func JudgeStartRun(dir string, asked []int) ([]Verdict, error) {
	r, err := loadRun(dir)
	if err != nil {
		return nil, err
	}
	read, named := judgeRuns([]run{r})
	out := append([]Verdict{read}, JudgeStarts(r.starts, asked)...)
	all := Verdict{Name: "start cases", Verdict: Pass, Why: named}
	proper := 0 // the counter-test says something of the judge, and nothing of a start
	for _, v := range out[1:] {
		all.Name += " " + strings.TrimPrefix(v.Name, "start-")
		if v.Name != startCase(startCounter) {
			proper++
		}
	}
	switch {
	case len(out) == 1:
		all.Verdict, all.Why = Inconclusive, append(all.Why, "no round of a start case")
	case proper == 0:
		all.Verdict, all.Why = Inconclusive, append(all.Why, "the counter-test alone is no start case")
	}
	for _, v := range out {
		if v.Verdict != Pass {
			all.Why = append(all.Why, v.Name+" is "+v.Verdict)
		}
		if worse(v.Verdict, all.Verdict) {
			all.Verdict = v.Verdict
		}
	}
	return append(out, all), nil
}

// belongTogether refuses a round that is there twice, for it would count twice, and a
// run of the VM beside one of the lab: another host, another disk, no flush measured.
func belongTogether(runs []run, rounds []RoundEvidence) error {
	seen := map[string]bool{}
	for _, e := range rounds {
		k := fmt.Sprintf("round %d of %s", e.Round.Number, e.Round.Run)
		if seen[k] {
			return fmt.Errorf("powercut: %s was given twice", k)
		}
		seen[k] = true
	}
	for _, r := range runs {
		if r.vm != runs[0].vm {
			return fmt.Errorf("powercut: a run of the VM and a run of the lab are never counted together: %s and %s", runs[0].dir, r.dir)
		}
	}
	return nil
}

// markCopies names each attempt that is there before under the same name and filler.
func markCopies(attempts []FullAttempt) {
	first := map[string]int{}
	for i := range attempts {
		a := &attempts[i]
		if a.old {
			continue // they do not say which attempt they are
		}
		k := fmt.Sprintf("%s %d", a.Name, a.Filler)
		if n, ok := first[k]; ok {
			a.copyOf = n + 1
		} else {
			first[k] = i
		}
	}
}

// judgeRuns names every run that was read, with its rounds and its build. Rounds
// of different builds are no evidence for one of them, so two builds, or a run
// that does not say its build, are INCONCLUSIVE.
//
// named are the lines without which nobody may read a PASS. A window that failed is one
// of them and no more: whatever it cut has to be opened and judged all the same, and
// what is missing is a hole. If it barred the PASS, one lost connection in a measurement
// would cost all runs of a build, and the folder that is better left out would be the
// one that judge cannot know of.
func judgeRuns(runs []run) (v Verdict, named []string) {
	v = Verdict{Name: "runs", Verdict: Pass}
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
		if r.vm {
			named = append(named, r.name+": a VM on a workstation, NOT the lab: it says nothing about f3")
		}
		if r.ended != "" {
			named = append(named, r.name+": "+r.ended)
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
	named = append(named, otherTools(runs)...)
	v.Why = append(v.Why, named...)
	v.Why = append(v.Why, "nothing else was read: every run that began has to be given, also one that ended early")
	for _, r := range runs {
		for _, l := range r.losses {
			v.Verdict = Fail
			v.Why = append(v.Why, r.name+": "+l)
		}
	}
	return v, named
}

// otherTools names the files that are not the same in all runs: the recorder, which
// plans and records on the workstation, and the scripts, which set quota and record size.
// The binary that wrote and verified in the guest is the same, so this lowers nothing.
func otherTools(runs []run) (named []string) {
	differ := map[string]bool{}
	for _, r := range runs {
		for _, other := range runs {
			for name, sum := range r.sums {
				if other.sums[name] != sum {
					differ[name] = true
				}
			}
		}
	}
	if differ["hfs-powercut"] {
		named = append(named, "these runs had different recorders (hfs-powercut of the workstation)")
		delete(differ, "hfs-powercut")
	}
	if len(differ) > 0 {
		var names []string
		for n := range differ {
			names = append(names, n)
		}
		slices.Sort(names)
		named = append(named, "these runs had different scripts: "+strings.Join(names, ", "))
	}
	return named
}

// numbers is the list of rounds as text.
func numbers(rounds []RoundEvidence) string {
	if len(rounds) == 0 {
		return "no round"
	}
	first, last := rounds[0].Round.Number, rounds[len(rounds)-1].Round.Number
	if len(rounds) > 1 && last-first == len(rounds)-1 { // loadRun gives them in order
		return fmt.Sprintf("rounds %d to %d", first, last)
	}
	var n []string
	for _, e := range rounds {
		n = append(n, fmt.Sprint(e.Round.Number))
	}
	return "round " + strings.Join(n, ", ")
}

// worse orders PASS, INCONCLUSIVE, FAIL. COUNTED lowers nothing, like PASS.
func worse(a, b string) bool {
	rank := map[string]int{Pass: 0, Counted: 0, Inconclusive: 1, Fail: 2}
	return rank[a] > rank[b]
}
