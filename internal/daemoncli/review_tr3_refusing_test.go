//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestReviewTr3HUPWhileRefusingWithoutProgram: a supervisor that refuses gets SIGHUP while no daemon
// can be started, since the program is gone or its disk hangs. The spec says that refuse-all goes on
// without a pause if a check fails. It must not close its listener for a start that cannot work.
func TestReviewTr3HUPWhileRefusingWithoutProgram(t *testing.T) {
	oldStat, oldCheck := statProgram, superviseCheck
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	useProgram(t, filepath.Join(t.TempDir(), "homelabfs"))
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		lookEnds(t, s)
		statProgram, superviseCheck = oldStat, oldCheck
	})
	for _, c := range []struct {
		why  string
		stat func(string) (os.FileInfo, error)
	}{
		{"no such file", os.Stat},
		{"did not finish", func(string) (os.FileInfo, error) { <-release; return nil, os.ErrNotExist }},
	} {
		statProgram = c.stat
		if c.why == "did not finish" {
			superviseCheck = 5 * time.Second
		}
		log.Reset()
		f := &refusal{s: s, cancel: func() {}}
		if stopped, done := f.signal(t.Context(), syscall.SIGHUP); stopped || done || !strings.Contains(log.String(), c.why) {
			t.Errorf("%s: refuse-all gives up its listener (%t): %s", c.why, done, log)
		}
	}
}
