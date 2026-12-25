//go:build linux

package daemoncli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestReviewKeyOffTranscript (third review of mc5) writes what a supervisor without the key says,
// reports and leaves on the disk, without PIDs, ports and times. It uses nothing that is new in
// slice 3, so the same file also runs on another commit, and the two transcripts can be compared.
func TestReviewKeyOffTranscript(t *testing.T) {
	r := restartRig(t)
	r.c.NFSRestartAfterKill = false
	writeAllOrigin(t, r.config, r.c)
	left := `{"format_version":1,"verdict":"restarted","reason":"x","time":"2026-12-25T00:00:00Z","pid":1,"status":"x"}`
	put(t, filepath.Join(r.file.Dir, killedFile), []byte(left))
	dir := textfileDir(t)
	file := supervisorFile(t, r, dir)
	var out strings.Builder
	start := func() *supervised {
		return supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe, textfileEnv+"="+dir)
	}
	s := start()
	until := func(want string) (pid int) {
		t.Helper()
		for {
			select {
			case st := <-s.states:
				fmt.Fprintf(&out, "state %s pid %t reason %q\n", st.Supervisor, st.PID != 0, st.Reason)
				if st.Supervisor == want {
					fmt.Fprint(&out, families(reports(t, file, want)))
					return st.PID
				}
			case <-time.After(time.Minute):
				t.Fatal("never", want)
			}
		}
	}
	pid := until("serving")
	r.ready()
	kill(t, pid)
	until("refusing")
	r.wantNFS("killed", nfs3StatusIO)
	s.signal(syscall.SIGUSR1) // refuse-all takes no notice
	s.signal(syscall.SIGHUP)
	until("serving")
	r.ready()
	failed := func() {
		t.Helper()
		s.signal(syscall.SIGUSR1) // fails the volume for good
		for deadline := time.Now().Add(time.Minute); r.nfsStatus() != nfs3StatusIO; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("SIGUSR1 has no effect")
			}
		}
	}
	failed()
	s.signal(syscall.SIGHUP)
	pid = until("serving")
	r.ready()
	failed()
	kill(t, pid)
	until("refusing")
	s.signal(syscall.SIGHUP)
	until("serving")
	r.unstage(r.ready().Stage.Generation)
	s.signal(syscall.SIGTERM)
	if err := s.ends(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(&out, families(reports(t, file, "stopped")))
	out.WriteString(supervisorLines(t, s))
	files := listing(t, r.file.Dir)
	slices.Sort(files)
	fmt.Fprintf(&out, "files %q\nkilled.json as it was: %t\n", files, string(get(t, filepath.Join(r.file.Dir, killedFile))) == left)
	if name := os.Getenv("HFS_REVIEW_TRANSCRIPT"); name != "" {
		put(t, name, []byte(out.String()))
	}
	if strings.Contains(out.String(), "by itself") || !strings.Contains(out.String(), "killed.json as it was: true") {
		t.Error(out.String())
	}
}

// families is the textfile without its values that change by themselves.
func families(text string) string {
	text = regexp.MustCompile(`(?m)^(homelabfs_supervisor_last_update\S*) .*$`).ReplaceAllString(text, "$1 TIME")
	return regexp.MustCompile(`(node|volume)="[^"]*"`).ReplaceAllString(text, `$1="X"`)
}

// supervisorLines are the level and the text of each log line of the supervisor itself: the
// daemons write to the same file.
func supervisorLines(t *testing.T, s *supervised) string {
	t.Helper()
	var out strings.Builder
	for line := range strings.Lines(string(get(t, s.log))) {
		var x struct{ Level, Msg string }
		if json.Unmarshal([]byte(line), &x) == nil && x.Msg != "" && !strings.Contains(line, `"ts"`) {
			fmt.Fprintf(&out, "log %s %s\n", x.Level, x.Msg)
		}
	}
	return out.String()
}
