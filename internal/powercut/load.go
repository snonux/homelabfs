package powercut

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Load reads the cut rounds of one window's evidence: DIR/cut-NN with
// round.json, acks.json, cut.json, verify.json and, for the last round, left.json
// (the result of the volume that no later round opens). A file that is missing is a
// step that did not finish, which the judge has to know; a file that cannot
// be read is an error.
func Load(dir string) ([]RoundEvidence, error) {
	dirs, err := filepath.Glob(filepath.Join(dir, "cut-[0-9][0-9]"))
	if err != nil {
		return nil, err
	}
	var out []RoundEvidence
	for _, d := range dirs {
		e := RoundEvidence{Acks: &Acks{}, Cut: &Cut{}}
		if ok, err := loadFile(d, "round.json", &e.Round); err != nil || !ok {
			return nil, errors.Join(err, fmt.Errorf("powercut: %s has no readable plan", d))
		}
		if err := e.Round.Validate(); err != nil {
			return nil, err
		}
		if ok, err := loadFile(d, "acks.json", e.Acks); err != nil {
			return nil, err
		} else if !ok {
			e.Acks = nil
		}
		if ok, err := loadFile(d, "cut.json", e.Cut); err != nil {
			return nil, err
		} else if !ok {
			e.Cut = nil
		}
		if _, err := loadFile(d, "verify.json", &e.Results); err != nil {
			return nil, err
		}
		var left Result
		if ok, err := loadFile(d, "left.json", &left); err != nil {
			return nil, err
		} else if ok {
			e.Results = append(e.Results, left)
		}
		// Nothing was cut and nothing verified: the round never began.
		if e.Acks != nil && !e.Acks.CutAsked && e.Cut == nil && e.Results == nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func loadFile(dir, name string, v any) (bool, error) {
	err := ReadJSON(filepath.Join(dir, name), v)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// JudgeAll judges the evidence of one or more windows. The flush and full
// verdicts come from all of them too; a part that no window has is
// inconclusive. The last verdict is the one on everything.
func JudgeAll(dirs []string, o Options) ([]Verdict, error) {
	var rounds []RoundEvidence
	var attempts []FullAttempt
	flush := JudgeFlush(FlushEvidence{})
	for i, dir := range dirs {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("powercut: no evidence in %s", dir)
		}
		r, err := Load(dir)
		if err != nil {
			return nil, err
		}
		rounds = append(rounds, r...)
		full, err := filepath.Glob(filepath.Join(dir, "full", "attempt-*.json"))
		if err != nil {
			return nil, err
		}
		for _, f := range full {
			var a FullAttempt
			if err := ReadJSON(f, &a); err != nil {
				return nil, err
			}
			attempts = append(attempts, a)
		}
		var f FlushEvidence
		if ok, err := loadFile(filepath.Join(dir, "flush"), "flush.json", &f); err != nil {
			return nil, err
		} else if v := JudgeFlush(f); ok && (i == 0 || worse(v.Verdict, flush.Verdict) || flush.Verdict == Inconclusive) {
			flush = v
		}
	}
	out := JudgeCuts(rounds, o)
	all := out[len(out)-1]
	out = append(out[:len(out)-1], flush, JudgeFull(attempts))
	for _, v := range out[len(out)-2:] {
		if v.Verdict != Pass {
			all.Why = append(all.Why, v.Name+" is "+v.Verdict)
		}
		if worse(v.Verdict, all.Verdict) {
			all.Verdict = v.Verdict
		}
	}
	return append(out, all), nil
}

// worse orders PASS, INCONCLUSIVE, FAIL.
func worse(a, b string) bool {
	rank := map[string]int{Pass: 0, Inconclusive: 1, Fail: 2}
	return rank[a] > rank[b]
}
