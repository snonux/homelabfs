package filestore

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// killBase names a directory on the file system to test, for example an
	// own one below /var/db on f3's ZFS. The parents are then checked as Open
	// does, which needs root. Open itself also wants a copy on another file
	// system, and this test is about one store. Unset, the test uses a
	// temporary directory and skips the check of the parents.
	killBase   = "HFS_FILESTORE_KILL_BASE"
	killWriter = "HFS_FILESTORE_KILL_WRITER" // the child's store
	killRounds = 30
)

func openForKill(dir string) (*Store, error) {
	if os.Getenv(killBase) != "" {
		if err := checkParents(dir, 0); err != nil {
			return nil, err
		}
	}
	return open(dir, os.Getuid())
}

func auditName(n int) string { return fmt.Sprintf("audit/%020d.bin", n) }

func auditText(n int) string { return strings.Repeat(strconv.Itoa(n)+" ", 2000) }

// writeUntilKilled reports a number only after both its writes returned.
func writeUntilKilled(t *testing.T, dir string) {
	s, err := openForKill(dir)
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; ; n++ {
		mustPut(t, s, auditName(n), auditText(n))
		mustPut(t, s, guard, strconv.Itoa(n))
		fmt.Printf("done %d\n", n)
	}
}

// A real process is killed with SIGKILL at an arbitrary point. The kernel must
// release its lock, and everything it reported must be there, whole. This shows
// nothing about a power cut.
func TestKilledWriterLosesNothingItReported(t *testing.T) {
	if dir := os.Getenv(killWriter); dir != "" {
		writeUntilKilled(t, dir)
	}
	leftovers := 0
	for round := range killRounds {
		dir := layout(t)
		if base := os.Getenv(killBase); base != "" {
			own, err := os.MkdirTemp(base, "kill-")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(dir, filepath.Join(own, "store")); err != nil {
				t.Fatalf("%v (TMPDIR must be on the same file system as %s)", err, killBase)
			}
			dir = filepath.Join(own, "store")
		}
		done := killedWriter(t, dir, time.Duration(round)*137*time.Microsecond)
		if _, err := os.Lstat(filepath.Join(dir, tempName)); err == nil {
			leftovers++
		}
		checkKilled(t, dir, done)
	}
	t.Logf("%d of %d kills left a temporary file", leftovers, killRounds)
}

// killedWriter kills a writer some time after its third report and returns
// the last number it reported.
func killedWriter(t *testing.T, dir string, delay time.Duration) int {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestKilledWriterLosesNothingItReported$")
	cmd.Env = append(os.Environ(), killWriter+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	last := 0
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		n, err := strconv.Atoi(strings.TrimPrefix(lines.Text(), "done "))
		if err != nil || n != last+1 {
			t.Fatalf("writer said %q after %d", lines.Text(), last)
		}
		if last = n; last == 3 {
			if _, err := openForKill(dir); !errors.Is(err, ErrLocked) {
				t.Errorf("open beside the writer: %v", err)
			}
			time.Sleep(delay)
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != -1 {
		t.Fatalf("writer was not killed by a signal: %v", err)
	}
	return last
}

func checkKilled(t *testing.T, dir string, done int) {
	t.Helper()
	s, err := openForKill(dir)
	if err != nil {
		t.Fatalf("open after the kill: %v", err)
	}
	defer func() { _ = s.Close() }()
	names, err := s.List("audit/")
	if err != nil || len(names) < done || len(names) > done+1 {
		t.Fatalf("%d audit records after %d reports: %v", len(names), done, err)
	}
	for i := range names {
		want(t, s, auditName(i+1), auditText(i+1))
	}
	b, err := s.Get(guard)
	if n, bad := strconv.Atoi(string(b)); err != nil || bad != nil || n < done || n > len(names) {
		t.Fatalf("guard %q after %d reports: %v", b, done, err)
	}
	mustPut(t, s, auditName(len(names)+1), "next")
}
