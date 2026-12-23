//go:build linux

package nodemount

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// A wait is reported as superseded only once the record says so. If the write
// fails, an earlier wait must not be reported again in its place (task ic5,
// batch review 6 N7), and the next attempt reports the right one, once.
func TestFailedWriteReportsNoSupersededWait(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = busySteps(2)
		wantReason(t, r.try(), CodeDeadline, "umount-retrying")
		r.serve(AnswerServing, "inc3/1", StopKilled)
		wantReason(t, r.try(), CodeDeadline, "umount-retrying")
		r.wantSuperseded("inc2/1")

		r.serve(AnswerServing, "inc4/1", StopKilled)
		// Only the attempt's own write fails: the intent before it names no
		// wait for inc4.
		real, failed := fsync, 0
		fsync = func(f *os.File) error {
			if raw, err := os.ReadFile(f.Name()); err == nil && strings.Contains(string(raw), "inc4/1") {
				failed++
				return errors.New("no space")
			}
			return real(f)
		}
		t.Cleanup(func() { fsync = real })
		wantReason(t, r.try(), CodeInternal, "record-write")
		fsync = real
		if w := r.last(); failed != 1 || w.Authority != "inc3/1" || w.Outcome != OutcomePending {
			t.Fatalf("%d failed writes, last wait %+v", failed, w)
		}
		r.wantSuperseded("inc2/1")

		r.wantUnmounted()
		r.wantSuperseded("inc2/1", "inc3/1")
	})
}

// wantSuperseded checks the authorities of the waits reported as superseded.
func (r *rig) wantSuperseded(want ...string) {
	r.t.Helper()
	var got []string
	for _, w := range r.waits {
		if w.Outcome == OutcomeSuperseded {
			got = append(got, w.Authority)
		}
	}
	if !slices.Equal(got, want) {
		r.t.Fatalf("superseded waits reported: %v, want %v", got, want)
	}
}
