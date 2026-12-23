package powercut

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Reviewer's reproductions, round 2 (review branch only, dropped at merge).
// They print what happens and assert nothing about it.

func said(vs []Verdict) string {
	text := ""
	for _, x := range vs {
		text += x.Name + " " + x.Verdict + ": " + strings.Join(x.Why, "; ") + "\n"
	}
	return text
}

// P1: the last round's "left" volume was cut like all others.
func TestReviewLastLeftVolume(t *testing.T) {
	e := madeUp(12, Options{})
	drop(e, 11, "left")
	t.Logf("nobody opened it:\n%s", said(JudgeCuts(e, Options{})))
}

// refused records round n whose held start says line.
func refused(t *testing.T, n int, line string) *Acks {
	r := PlanRound("o55-20270101-r1", "/x", n, 500, Options{})
	var b strings.Builder
	for _, j := range r.Jobs {
		for _, k := range j.Keys() {
			for n := 1; !j.Resume && n <= j.MinAcks; n++ {
				fmt.Fprintf(&b, "A %s %d\n", k, n)
			}
		}
		if j.Point != "" && !j.Resume {
			fmt.Fprintf(&b, "P %s %s\n", j.Name, j.Point)
		}
	}
	b.WriteString(line + "\n")
	in, w := io.Pipe()
	go func() { _, _ = io.WriteString(w, b.String()) }()
	times := DefaultTimes()
	times.Ready, times.Hold, times.Cut = 2*time.Second, time.Second, time.Second
	a, err := Record(t.Context(), r, t.TempDir(), in, io.Discard, times)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// P2: the start is refused, the next one opens the volume.
func TestReviewRefusedStart(t *testing.T) {
	for _, line := range []string{"N start index.db: checksum mismatch", "T start half a frame"} {
		a := refused(t, 2, line)
		e := madeUp(12, Options{})
		delete(e[1].Acks.Held, "start")
		e[1].Acks.Missed = a.Missed
		vs := JudgeCuts(e, Options{})
		t.Logf("%q: missed %v\nstart %+v\nall %+v", line, a.Missed, verdictOf(t, vs, CaseStart), verdictOf(t, vs, "all"))
	}
}

// The same refusal in a round that never came to its cut, because another job
// of it reported an error right after it.
func TestReviewRefusedStartWithoutCut(t *testing.T) {
	dir := t.TempDir()
	put := func(n int, name string, v any) {
		d := filepath.Join(dir, fmt.Sprintf("cut-%02d", n))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := WriteJSON(filepath.Join(d, name), v); err != nil {
			t.Fatal(err)
		}
	}
	for i, e := range madeUp(12, Options{}) {
		put(i+1, "round.json", e.Round)
		put(i+1, "acks.json", e.Acks)
		put(i+1, "cut.json", e.Cut)
		put(i+1, "verify.json", e.Results)
	}
	put(13, "round.json", PlanRound("o55-20270101-r1", "/x", 13, 500, Options{}))
	a := refused(t, 13, "N start index.db: checksum mismatch\nE reuse command 80: input/output error")
	put(13, "acks.json", a)
	rounds, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("round 13: asked %v, ended %q, errors %q, missed %v; rounds loaded: %d\n%s", a.CutAsked, a.Ended, a.Errors, a.Missed, len(rounds), said(JudgeCuts(rounds, Options{})))
}

// A plain run and a --trim run judged together: which build ran is not asked,
// and a rebuilt start is only a note.
func TestReviewTwoRuns(t *testing.T) {
	plain, trim := madeUp(12, Options{}), madeUp(12, Options{Trim: true})
	for i := range trim {
		trim[i].Round.Run = "power-cut-20270102-r2"
		if len(trim[i].Acks.Held) > 0 && i > 0 {
			delete(trim[i].Acks.Held, "start") // every start of this run rebuilt
			trim[i].Acks.Missed = map[string]Miss{"start": {}}
		}
	}
	t.Logf("the --trim run alone:\n%s", said(JudgeCuts(trim, Options{Trim: true})))
	t.Logf("both:\n%s", said(JudgeCuts(append(plain, trim...), Options{Trim: true})))
}
