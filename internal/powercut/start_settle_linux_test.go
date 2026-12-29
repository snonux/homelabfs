package powercut

import (
	"net"
	"os/exec"
	"testing"
	"time"
)

// TestSettleWhileTheDaemonEnds: a daemon that a round has told to stop can be reaped while its
// end is not said yet. The round was "os: process already finished" then, and did not count
// (suite of 2026-12-29). The way it ended still decides.
func TestSettleWhileTheDaemonEnds(t *testing.T) {
	for _, x := range []struct {
		program string
		good    bool
	}{{"true", true}, {"false", false}} {
		t.Run(x.program, func(t *testing.T) {
			ours, theirs := net.Pipe()
			defer func() { _ = theirs.Close() }()
			d := &served{cmd: exec.Command(x.program), client: &nfsClient{conn: ours}, exited: make(chan struct{})}
			ended := d.cmd.Run()
			go func() {
				time.Sleep(50 * time.Millisecond)
				d.err = ended
				close(d.exited)
			}()
			ready := make(chan struct{})
			close(ready)
			if err := (&startRun{d: d, ready: ready}).settle(); (err == nil) != x.good || err != ended {
				t.Errorf("settle: %v, and the daemon ended with %v", err, ended)
			}
		})
	}
}
