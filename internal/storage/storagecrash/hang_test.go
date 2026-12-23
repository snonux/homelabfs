package storagecrash

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// The bound on a child that hangs (task 4c5; N5 of m65's review round 4).

// childSilence is how long a child may report nothing before the harness
// calls it hung. A child reports every command, so this bounds a stuck one
// and not a long workload; it is longer than any start's replay and than
// lockstepWait, whose panic names the cause better.
const childSilence = 5 * time.Minute

// hungGrace is the time a hung child gets to print its goroutines.
const hungGrace = 10 * time.Second

// watchdog reads a child's reports for readReports and stops the child when
// it says nothing for limit: SIGQUIT, so its output ends in the stack of
// every goroutine, then SIGKILL.
type watchdog struct {
	r     io.Reader
	limit time.Duration
	timer *time.Timer
	hung  atomic.Bool
}

func watch(r io.Reader, p *os.Process, limit time.Duration) *watchdog {
	w := &watchdog{r: r, limit: limit}
	w.timer = time.AfterFunc(limit, func() {
		w.hung.Store(true)
		_ = p.Signal(syscall.SIGQUIT)
		time.Sleep(hungGrace)
		_ = p.Kill() // an error when it is gone, which is the usual case
	})
	return w
}

func (w *watchdog) Read(b []byte) (int, error) {
	n, err := w.r.Read(b)
	if n > 0 {
		w.timer.Reset(w.limit)
	}
	return n, err
}

// verdict is the error of a child the watchdog stopped, else nil. It is
// called after the child was waited for.
func (w *watchdog) verdict(c crashCase, inFlight int, output string) error {
	w.timer.Stop()
	if !w.hung.Load() {
		return nil
	}
	return fmt.Errorf("%s: the child hung: no report for %v, op %d in flight; its goroutines:\n%s", c.name(), w.limit, inFlight, output)
}

// hardLimitCases are the table's SlowCommit cases, each with its kill's
// goroutine held up for d after the arm.
func hardLimitCases(d time.Duration) []crashCase {
	var cases []crashCase
	for _, c := range tableCases() {
		if c.Hook == failpoint.StorageHardLimitWait {
			c.ArmDelay = d
			cases = append(cases, c)
		}
	}
	return cases
}

// TestHardLimitArmIsNotLate: the hold on the commits and the kill's hook
// are on together when arm returns. When the hook was left to the kill's
// goroutine, a loaded host ran that one last: the worker passed the hook
// with nothing enabled and waited for ever for the held commit (N5).
func TestHardLimitArmIsNotLate(t *testing.T) {
	cases := hardLimitCases(3 * time.Second) // the workload ends or waits long before
	if len(cases) != 2 {
		t.Fatalf("%d hard-limit cases, want 2", len(cases))
	}
	for _, c := range cases {
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			rep, err := runChildWithin(t, format(t, t.TempDir()), c, 30*time.Second)
			if err != nil || !rep.killed {
				t.Fatalf("killed %v: %v", rep.killed, err)
			}
		})
	}
}

// TestHungChildIsNamed: a child that hangs becomes a failure that names the
// case and shows where it hangs. The worker waits at the hook for a kill
// that is an hour away.
func TestHungChildIsNamed(t *testing.T) {
	c := hardLimitCases(time.Hour)[0]
	began := time.Now()
	rep, err := runChildWithin(t, format(t, t.TempDir()), c, 3*time.Second)
	if err == nil {
		t.Fatalf("a hung child passed: %+v", rep)
	}
	for _, want := range []string{c.name(), "the child hung", "op ", "SIGQUIT", "waitLayer"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure does not say %q:\n%.2000s", want, err)
		}
	}
	if took := time.Since(began); took > time.Minute {
		t.Errorf("the hang took %v to end", took)
	}
}
