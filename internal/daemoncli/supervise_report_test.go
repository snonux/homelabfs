//go:build linux

package daemoncli

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/metrics"
)

// reports waits until the textfile names the state, and returns the file.
func reports(t *testing.T, file, state string) string {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(file)
		if regexp.MustCompile(`homelabfs_supervisor_state\{.*state="` + state + `".*\} 1\n`).Match(raw) {
			return string(raw)
		}
		if time.Now().After(deadline) {
			t.Fatalf("never reported %s:\n%s", state, raw)
		}
	}
}

func supervisorFile(t *testing.T, r *csiRig, dir string) string {
	t.Helper()
	volume, err := fsapi.ParseUUID(r.c.VolumeID)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, metrics.SupervisorFileName(volume))
}

// TestSuperviseTextfile (task 7c5): with --textfile the state is in a file for
// node_exporter, written again while nothing changes. An accepted stop is the last news;
// after a kill the file only grows old, which the rules see.
func TestSuperviseTextfile(t *testing.T) {
	r := fakeRig(t, false)
	dir := textfileDir(t)
	file := supervisorFile(t, r, dir)
	s := supervise(t, r, "fake", textfileEnv+"="+dir)
	daemon := s.want("serving", "")
	first := reports(t, file, "serving")
	for deadline := time.Now().Add(30 * time.Second); string(get(t, file)) == first; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never written again")
		}
	}
	kill(t, daemon.PID)
	reports(t, file, "refusing")
	s.signal(syscall.SIGHUP)
	reports(t, file, "serving")
	s.signal(syscall.SIGTERM)
	if err := s.ends(); err != nil {
		t.Fatal(err)
	}
	if text := string(get(t, file)); !strings.Contains(text, `state="stopped"`) || text != reports(t, file, "stopped") {
		t.Fatal(text)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 {
		t.Fatalf("%v %v", left, err)
	}

	s = supervise(t, r, "fake", textfileEnv+"="+dir)
	reports(t, file, "serving")
	s.signal(syscall.SIGKILL)
	_ = s.ends()
	reports(t, file, "serving")
}

// TestReporterLogsOnce (review 1, N4): on a full disk each try fails with another temporary
// name in its error. That is one trouble, and one line until a write works again.
func TestReporterLogsOnce(t *testing.T) {
	var log strings.Builder
	r := &reporter{dir: "/x", logger: slog.New(slog.NewTextHandler(&log, nil))}
	full := func(name string) error {
		return errors.Join(&fs.PathError{Op: "write", Path: "/x/.homelabfs-" + name + ".tmp", Err: syscall.ENOSPC})
	}
	for _, step := range []struct {
		err   error
		lines int
	}{{full("AAAA"), 1}, {full("BBBB"), 1}, {&fs.PathError{Op: "open", Path: "/x", Err: syscall.EIO}, 2}, {nil, 2}, {full("CCCC"), 3}} {
		r.note(step.err)
		if got := strings.Count(log.String(), "\n"); got != step.lines {
			t.Fatalf("%v: %d lines, want %d:\n%s", step.err, got, step.lines, log.String())
		}
	}
}

// TestSuperviseTextfileTrouble: a directory that is missing, hangs or is one of the
// daemon's own is logged. It keeps no answer back and stops nothing.
func TestSuperviseTextfileTrouble(t *testing.T) {
	for name, dir := range map[string]func(*testing.T, *csiRig) (dir, text string, release func()){
		"missing": func(t *testing.T, _ *csiRig) (string, string, func()) {
			return filepath.Join(textfileDir(t), "absent"), "the state was not written", func() {}
		},
		"linked": func(t *testing.T, _ *csiRig) (string, string, func()) {
			dir := textfileDir(t)
			link := filepath.Join(filepath.Dir(dir), "link")
			if err := os.Symlink(dir, link); err != nil {
				t.Fatal(err)
			}
			return link, "the state was not written", func() {}
		},
		"above": func(_ *testing.T, r *csiRig) (string, string, func()) {
			return filepath.Dir(r.file.Dir), "overlaps", func() {}
		},
		"records": func(_ *testing.T, r *csiRig) (string, string, func()) { return r.file.Dir, "overlaps", func() {} },
		"hung": func(t *testing.T, _ *csiRig) (string, string, func()) {
			path, _, release := hang(t)
			return path, "", release
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := fakeRig(t, false)
			bad, text, release := dir(t, r)
			s := supervise(t, r, "fake", textfileEnv+"="+bad)
			daemon := s.want("serving", "")
			s.logged(text, 1)
			kill(t, daemon.PID)
			s.want("refusing", "killed")
			r.wantNFS("no textfile", nfs3StatusIO)
			s.signal(syscall.SIGTERM)
			s.logged("export supervisor stopped", 1)
			release() // a process whose thread hangs on a disk cannot exit
			if err := s.ends(); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, args := range [][]string{{"nfs-supervise", "--textfile", "relative"}, {"nfs-serve", "--textfile", "/x"}, {"status", "--textfile", "/x"}} {
		v := []string{args[0], "--config", "/nonexistent"}
		if args[0] != "status" {
			v = append(v, "--disposable-validation")
		}
		if _, err := runCLI(t, append(v, args[1:]...)...); err == nil || !strings.Contains(err.Error(), "--textfile") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
