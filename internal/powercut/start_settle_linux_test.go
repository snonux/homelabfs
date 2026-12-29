package powercut

import (
	"errors"
	"net"
	"os/exec"
	"testing"
	"time"
)

// TestSettleWhileTheDaemonEnds: a round that missed its point settles a daemon that has its
// SIGTERM already. It was reaped while its end was not said yet, and the round was "os: process
// already finished" and did not count (suite of 2026-12-29). A second SIGTERM would kill one
// that is about to leave. The way it ended decides.
func TestSettleWhileTheDaemonEnds(t *testing.T) {
	for _, x := range []struct {
		name, script string
		reaped, good bool
	}{
		{"reaped after a clean end", "exit 0", true, true},
		{"reaped after an error", "exit 1", true, false},
		{"about to leave", "sleep 0.3", false, true},
		{"about to leave with an error", "sleep 0.3; exit 1", false, false},
	} {
		t.Run(x.name, func(t *testing.T) {
			ours, theirs := net.Pipe()
			defer func() { _ = theirs.Close() }()
			d := &served{cmd: exec.Command("sh", "-c", x.script), client: &nfsClient{conn: ours}, exited: make(chan struct{})}
			if err := d.cmd.Start(); err != nil {
				t.Fatal(err)
			}
			reaped := make(chan struct{})
			go func() {
				d.err = d.cmd.Wait()
				close(reaped)
				time.Sleep(50 * time.Millisecond)
				close(d.exited)
			}()
			if x.reaped {
				<-reaped
			}
			ready := make(chan struct{})
			close(ready)
			err := (&startRun{d: d, ready: ready, told: true}).settle()
			if <-d.exited; (err == nil) != x.good || !errors.Is(err, d.err) {
				t.Errorf("settle: %v, and the daemon ended with %v", err, d.err)
			}
		})
	}
}
