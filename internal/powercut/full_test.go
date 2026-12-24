package powercut

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// together is the worse of the two verdicts on the full case.
func together(vs []Verdict) Verdict {
	v := vs[0]
	v.Why = append(v.Why, vs[1].Why...)
	if worse(vs[1].Verdict, v.Verdict) {
		v.Verdict = vs[1].Verdict
	}
	return v
}

// TestFullHasTwoVerdicts: that no write failed inside a frame says nothing against the
// volumes that opened, and the other way round.
func TestFullHasTwoVerdicts(t *testing.T) {
	between := []FullAttempt{fullAttempt(false), fullAttempt(false), fullAttempt(false), fullAttempt(false)}
	lost := []FullAttempt{fullAttempt(true), fullAttempt(false), fullAttempt(false), fullAttempt(false)}
	lost[2].Result = &Result{Outcome: OutcomeLost, At: 299, Journal: lost[2].Result.Journal}
	for _, tc := range []struct {
		a            []FullAttempt
		full, inside string
	}{{between, Pass, Counted}, {lost, Fail, Counted}, {nil, Inconclusive, Counted}} {
		vs := JudgeFull(tc.a)
		if vs[0].Name != CaseFull || vs[0].Verdict != tc.full || vs[1].Name != CaseInside || vs[1].Verdict != tc.inside {
			t.Errorf("%+v, want %s and %s", vs, tc.full, tc.inside)
		}
	}
}

func failedAt(size, frame int64) WriteFailure {
	return WriteFailure{File: "s", SizeAtFailure: &size, FrameAt: &frame}
}

func fullAttempt(inside bool) FullAttempt {
	a := FullAttempt{Name: "a", Acked: 300, Failed: "no space", Full: true, WriteFailure: failedAt(5096, 5096), After: &End{"s", 5096, 5096},
		Result: &Result{Outcome: OutcomeOK, Logged: 300, At: 300, Journal: &End{"s", 9000, 9000}}}
	if inside {
		a.WriteFailure, a.After = failedAt(5096, 1000), &End{"s", 1000, 1000}
	}
	return a
}

// TestJudgeFull: a volume whose dataset ran full must open once there is room, and no
// half frame may stay. Where the write failed is only counted.
func TestJudgeFull(t *testing.T) {
	four := func(change func([]FullAttempt)) []FullAttempt {
		a := []FullAttempt{fullAttempt(false), fullAttempt(true), fullAttempt(true), fullAttempt(false)}
		change(a)
		return a
	}
	for _, tc := range []struct {
		name string
		a    []FullAttempt
		want string
	}{
		{"good", four(func([]FullAttempt) {}), Pass},
		{"none inside a frame", four(func(a []FullAttempt) { a[1], a[2] = a[0], a[0] }), Pass},
		{"too few", []FullAttempt{fullAttempt(true)}, Inconclusive},
		{"half a frame refuses the start", four(func(a []FullAttempt) { a[1].Result.Outcome, a[1].Result.Tail = OutcomeTorn, &Tail{} }), Fail},
		{"an acknowledged write is gone", four(func(a []FullAttempt) { a[0].Result.At = 299 }), Fail},
		{"the dataset was not full", four(func(a []FullAttempt) { a[0].Full = false }), Inconclusive},
		{"no write failed", four(func(a []FullAttempt) { a[0].Failed = "" }), Inconclusive},
		{"not verified", four(func(a []FullAttempt) { a[0].Result = nil }), Inconclusive},
		{"nothing", nil, Inconclusive},
		{"nobody measured the size", four(func(a []FullAttempt) { a[1].SizeAtFailure = nil }), Pass},
		{"nobody measured the frame, as in r3 and r4", four(func(a []FullAttempt) { a[1].FrameAt = nil }), Pass},
		{"nobody measured the end after the failure", four(func(a []FullAttempt) { a[1].After = nil }), Inconclusive},
		{"nobody measured the end after the restart", four(func(a []FullAttempt) { a[1].Result.Journal = nil }), Inconclusive},
		{"the same attempt again", four(func(a []FullAttempt) { a[1].copyOf = 1 }), Inconclusive},
		{"a loss in a copy", four(func(a []FullAttempt) { a[1].copyOf, a[1].Result.At = 1, 299 }), Fail},
		{"no command", four(func(a []FullAttempt) { a[1].Acked, a[1].Result.At = 0, 0 }), Inconclusive},
		{"the undo left a part of the frame", four(func(a []FullAttempt) { a[1].After = &End{"s", 5096, 1000} }), Fail},
		{"a part of the frame after the restart", four(func(a []FullAttempt) { a[1].Result.Journal = &End{"s", 5096, 1000} }), Fail},
		{"a start on the full dataset was refused", four(func(a []FullAttempt) { a[1].Refused = "input/output error" }), Fail},
		{"it had no room for its payload", four(func(a []FullAttempt) { a[1].Refused, a[1].NoRoom = "no space", true }), Inconclusive},
		{"a start's truncate failed", four(func(a []FullAttempt) { a[1].StartError = "truncate: input/output error" }), Pass},
		{"cut, and the undo returned an error", four(func(a []FullAttempt) { a[1].UndoError, a[1].Stages = "truncate: quota", []string{"before-undo"} }), Pass},
	} {
		if v := together(JudgeFull(tc.a)); v.Verdict != tc.want || len(v.Why) == 0 {
			t.Errorf("%s: %+v, want %s", tc.name, v, tc.want)
		}
	}
}

// TestFillTmpfs rehearses the case on a tmpfs of 24 MiB, which also takes a
// part of a write before it is full. Whether the start then opens depends on
// task gc5; the test holds that the evidence tells the two apart.
func TestFillTmpfs(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root, mounts a tmpfs)")
	}
	dir := t.TempDir()
	mount := func(args ...string) {
		if out, err := exec.Command("mount", args...).CombinedOutput(); err != nil {
			t.Fatalf("mount %v: %v: %s", args, err, out)
		}
	}
	mount("-t", "tmpfs", "-o", "size=24m", "tmpfs", dir)
	t.Cleanup(func() { _ = exec.Command("umount", dir).Run() })
	j := FullJob(filepath.Join(dir, "v"), "rehearsal", firstPadded)
	j.Filler = 1<<20 + 3*placeStep
	a, err := Fill(t.Context(), j)
	if err != nil {
		t.Fatal(err)
	}
	if a.Failed == "" || !a.Full || a.Acked < 50 {
		t.Fatalf("%+v", a)
	}
	mount("-o", "remount,size=96m", dir)
	r := VerifyFull(t.Context(), j, a)
	a.Result = &r
	t.Logf("%+v, result %+v", a, r)
	v := together(JudgeFull([]FullAttempt{a, a, a, a}))
	switch {
	case r.Outcome == OutcomeOK && v.Verdict == Fail, r.Outcome == OutcomeTorn && v.Verdict != Fail:
		t.Errorf("%+v", v)
	case r.Outcome != OutcomeOK && r.Outcome != OutcomeTorn:
		t.Errorf("the volume is %s: %s", r.Outcome, r.Error)
	}
	if inside, known := a.place(); !inside || !known {
		t.Errorf("no write failed inside a frame: %s", a.WriteFailure)
	}
	if r.Outcome == OutcomeTorn && !strings.Contains(strings.Join(v.Why, " "), "gc5") {
		t.Errorf("the verdict does not name gc5: %+v", v)
	}
}

// TestSyncTimes measures J0 on a small journal: the numbers are there and in
// order. Their size says nothing here.
func TestSyncTimes(t *testing.T) {
	got, err := SyncTimes(t.Context(), filepath.Join(t.TempDir(), "j"), 8, 8<<20, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("%+v", got)
	}
	for _, s := range got {
		if s.Segments != 8 || s.Repeats != 3 || s.MinUS <= 0 || s.MinUS > s.MedianUS || s.MedianUS > s.MaxUS {
			t.Errorf("%+v", s)
		}
	}
}
