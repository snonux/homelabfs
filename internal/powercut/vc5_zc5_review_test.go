package powercut

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Attack 6 of REVIEW-vc5-zc5.md: what the kill rehearsal says about a tail that
// the kill did not tear. The volume is killed for real, then this test, and not
// the kill, appends half a frame to the journal of the volume left behind.

// halfFrame appends the first bytes of a frame to the open segment of dir's
// journal.
func halfFrame(t *testing.T, dir string) {
	t.Helper()
	var names []string
	err := filepath.WalkDir(filepath.Join(dir, "source"), func(p string, _ os.DirEntry, err error) error {
		if strings.HasSuffix(p, "-open.hfj") {
			names = append(names, p)
		}
		return err
	})
	if err != nil || len(names) == 0 {
		t.Fatalf("no open segment: %v", err)
	}
	slices.Sort(names)
	last := names[len(names)-1]
	raw, err := os.ReadFile(last)
	if err != nil {
		t.Fatal(err)
	}
	// The magic and version with which every frame of the file begins.
	if err := os.WriteFile(last, append(raw, raw[:8]...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestReviewTailThatTheKillDidNotTear: killChain logs such a volume and passes.
// It stays a guard for the promise that counts: everything acknowledged is there,
// and one acknowledged operation more than the state has is refused.
func TestReviewTailThatTheKillDidNotTear(t *testing.T) {
	root := t.TempDir()
	e := rehearse(t, trimRound(root, 1, 0), nil, func(p *os.Process) { _ = p.Kill() })
	left := e.Round.Jobs[slices.IndexFunc(e.Round.Jobs, func(j Job) bool { return j.Left })]
	halfFrame(t, left.Dir)
	r, err := VerifyLeft(t.Context(), e.Round, e.Acks)
	if err != nil {
		t.Fatal(err)
	}
	torn, wrong := killResult(r)
	t.Logf("outcome %s, state %d, acknowledged %d, tail %+v: torn %v, wrong %q", r.Outcome, r.At, r.Logged, r.Tail, torn, wrong)
	if !torn || wrong != "" {
		t.Errorf("torn %v, wrong %q, want a torn tail that is only logged: %+v", torn, wrong, r)
	}
	r.Logged = r.At + 1
	if _, wrong := killResult(r); wrong == "" {
		t.Error("an acknowledged operation is missing behind a torn tail, and the rehearsal passes")
	}
}

// TestReviewStartOfATornVolume: the next round's start job meets the torn tail
// of the volume left behind first. JudgeCuts counts that (Miss.Torn); the loop
// of killChain over the missed points must do the same.
func TestReviewStartOfATornVolume(t *testing.T) {
	root := t.TempDir()
	e := rehearse(t, trimRound(root, 1, 0), nil, func(p *os.Process) { _ = p.Kill() })
	left := e.Round.Jobs[slices.IndexFunc(e.Round.Jobs, func(j Job) bool { return j.Left })]
	halfFrame(t, left.Dir)
	e = rehearse(t, trimRound(root, 2, e.Acks.Count["left"]), nil, func(p *os.Process) { _ = p.Kill() })
	for _, j := range e.Round.Jobs {
		if !j.Resume {
			continue
		}
		m := e.Acks.Missed[j.Name]
		i := slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == j.Name })
		torn, wrong := killResult(e.Results[i])
		t.Logf("%s: missed %+v; result torn %v, wrong %q", j.Name, m, torn, wrong)
		if wrong != "" || !m.Torn {
			t.Fatalf("not the case this test is about: %+v", e.Results[i])
		}
		// The condition of killChain, as it stands.
		if j.Point != "" && !e.held(j) && (!j.Resume || m.Error != "" || !harmless(j, m.Why)) {
			t.Errorf("killChain fails on %s, although killResult accepts the same torn tail", j.Name)
		}
	}
}
