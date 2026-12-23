package powercut

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// Reviewer's reproductions (review branch only, dropped at merge). They print
// what happens and assert nothing about it.

// The last round's "left" volume was cut like all others, and nobody looks.
func TestReviewLastLeftVolume(t *testing.T) {
	e := madeUp(12, false)
	vs := JudgeCuts(e, false)
	v := verdictOf(t, vs, "all")
	text := ""
	for _, x := range vs {
		text += x.Name + " " + strings.Join(x.Why, "\n") + "\n"
	}
	t.Logf("left of round 12 has %d acknowledgements and no result. all: %s; 'left' named anywhere: %v",
		e[11].Acks.Count["left"], v.Verdict, strings.Contains(text, "left"))
}

// The held start is refused in the guest; does the evidence keep that?
func TestReviewRefusedStart(t *testing.T) {
	r := PlanRound("power-cut-20270101-r1", "/x", 2, 100, false)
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
	b.WriteString("N start index.db: checksum mismatch\n")
	in, w := io.Pipe()
	go func() { _, _ = io.WriteString(w, b.String()) }()
	times := DefaultTimes()
	times.Hold, times.Cut = 2*time.Second, time.Second
	a, err := Record(t.Context(), r, t.TempDir(), in, io.Discard, times)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("acks.json after a refused start: asked %v, ended %q, errors %q, held %v", a.CutAsked, a.Ended, a.Errors, a.Held)

	// The same round, if the next start (Verify, after the cut) opens it.
	e := madeUp(12, false)
	delete(e[1].Acks.Held, "start")
	vs := JudgeCuts(e, false)
	t.Logf("start: %+v\nall: %+v", verdictOf(t, vs, CaseStart), verdictOf(t, vs, "all"))
}
