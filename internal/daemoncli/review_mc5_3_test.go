//go:build linux

package daemoncli

// Attacks of the third review of mc5 (slice 3): homelabfs_supervisor_restart_spent across
// supervisors, and SIGUSR1 while the supervisor decides. TestReviewSpentAfterOneBadLook,
// TestReviewSpentAfterUnusableRecords and TestReviewSighupWithoutStage were red until C1 and C2 were cured.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	restartedText = `{"format_version":1,"verdict":"restarted","reason":"killed from outside","stage":1,"time":"2026-12-25T00:00:00Z","pid":1,"status":"signal killed"}`
	spentText     = `{"format_version":1,"verdict":"refused","reason":"x","spent":true,"time":"2026-12-25T00:00:00Z","pid":1,"status":"signal killed"}`
)

// keyOnRig is a csiRig with nfs_restart_after_kill and no stage.
func keyOnRig(t *testing.T) *csiRig {
	t.Helper()
	r := newCSIRig(t)
	r.init()
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	return r
}

// TestReviewSpentAfterOneBadLook: the look of remember fails once (a disk that took 11 s, for
// example), and a moment later that of recall works. The supervisor then starts the daemon and
// says that the restart is spent in the log, so the alarm must say it too.
func TestReviewSpentAfterOneBadLook(t *testing.T) {
	r := keyOnRig(t)
	put(t, filepath.Join(r.file.Dir, killedFile), []byte(restartedText))
	s, log := inProcess(t, r)
	s.start = true
	s.records.busy.Store(true) // an earlier look at this disk hangs
	s.remember()
	s.records.busy.Store(false) // and has ended
	if err := s.begin(t.Context()); err != nil || !s.start {
		t.Fatalf("fixture: no start: %v", err)
	}
	if !strings.Contains(log.String(), "is spent until SIGHUP") {
		t.Fatal("fixture: recall did not find the restart:", log)
	}
	if !s.used {
		t.Error("the daemon is started, its restart is spent, no SIGHUP came, and the alarm says 0")
	}
}

// TestReviewSpentAfterUnusableRecords: a new supervisor cannot use the nfs_csi file at first, so
// it knows of no killed.json. SIGHUP repairs that, but the daemon ends before it serves.
func TestReviewSpentAfterUnusableRecords(t *testing.T) {
	r := keyOnRig(t)
	put(t, filepath.Join(r.file.Dir, killedFile), []byte(restartedText))
	s, _ := inProcess(t, r)
	s.rec.close()
	s.rec = nil
	s.remember()
	if err := s.prepare(t.Context()); err != nil {
		t.Fatal("fixture:", err)
	}
	t.Cleanup(func() { s.rec.close() })
	if !s.used {
		t.Error("killed.json says restarted and no daemon has served since, and the alarm says 0")
	}
	e := fromOutside("")
	e.ready, e.at = false, time.Now()
	s.started, s.start, s.last = true, false, e
	s.decide(t.Context())
	s.keepNo(t.Context())
	if k := r.killedJSON(); k.Verdict != verdictRefused || !k.Spent {
		t.Errorf("the used restart is forgotten for good: %+v", k)
	}
}

// TestReviewForeignKilledFiles: whatever is in killed.json, a supervisor that starts the daemon
// says exactly what the file says, and SIGHUP whose daemon serves gives 0 and no file.
func TestReviewForeignKilledFiles(t *testing.T) {
	plain := func(text string) func(*testing.T, string) {
		return func(t *testing.T, name string) { put(t, name, []byte(text)) }
	}
	for what, c := range map[string]struct {
		make         func(*testing.T, string)
		starts, used bool
	}{
		"missing":              {func(*testing.T, string) {}, true, false},
		"restarted":            {plain(restartedText), true, true},
		"refused and spent":    {plain(spentText), false, true},
		"empty":                {plain(""), false, false},
		"torn":                 {plain(restartedText[:40]), false, false},
		"torn behind spent":    {plain(spentText[:len(spentText)-3]), false, false},
		"twice":                {plain(restartedText + restartedText), false, false},
		"of a newer version":   {plain(strings.Replace(spentText, `"spent":true`, `"spent":true,"new":1`, 1)), false, false},
		"another format":       {plain(strings.Replace(restartedText, `version":1`, `version":2`, 1)), false, false},
		"spent is no boolean":  {plain(strings.Replace(spentText, `"spent":true`, `"spent":"yes"`, 1)), false, false},
		"SPENT in capitals":    {plain(strings.Replace(spentText, `"spent"`, `"SPENT"`, 1)), false, false},
		"readable by everyone": {func(t *testing.T, n string) { plain(restartedText)(t, n); chmod(t, n, 0o644) }, false, false},
		"a link": {func(t *testing.T, n string) {
			put(t, n+".other", []byte(restartedText))
			if err := os.Symlink(n+".other", n); err != nil {
				t.Fatal(err)
			}
		}, false, false},
	} {
		t.Run(what, func(t *testing.T) {
			r := keyOnRig(t)
			name := filepath.Join(r.file.Dir, killedFile)
			c.make(t, name)
			s, _ := inProcess(t, r)
			s.start = true
			s.remember()
			err := s.begin(t.Context())
			if (err == nil) != c.starts || s.used != c.used {
				t.Errorf("start: %v, used %t; want a start %t, used %t", err, s.used, c.starts, c.used)
			}
			s.arm()
			if _, err := os.Lstat(name); s.used || !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("after SIGHUP: used %t, the file %v", s.used, err)
			}
		})
	}
}

func chmod(t *testing.T, name string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
}

// spentSoon waits a while for the value, and says whether it came.
func spentSoon(t *testing.T, file, value string, limit time.Duration) bool {
	t.Helper()
	want := regexp.MustCompile(`homelabfs_supervisor_restart_spent\{.*\} ` + value + `\n`)
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if raw, err := os.ReadFile(file); err == nil && want.Match(raw) {
			return true
		}
	}
	return false
}

// TestReviewSighupWithoutStage: the node has unstaged after the restart, so no guest has a mount.
// The operator does what the alarm says. The supervisor's state is "serving", and the alarm must end.
func TestReviewSighupWithoutStage(t *testing.T) {
	r := restartRig(t)
	dir := textfileDir(t)
	file := supervisorFile(t, r, dir)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe, textfileEnv+"="+dir)
	kill(t, s.want("serving", "").PID)
	s.want("serving", "")
	reportsSpent(t, file, "serving", 1)
	r.unstage(r.ready().Stage.Generation)
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	r.ready()
	if !spentSoon(t, file, "0", 12*time.Second) { // it is asked at once, and again after 5 s
		t.Error("SIGHUP was sent, the state is serving, and the alarm goes on")
	}
	r.stage()
	if !spentSoon(t, file, "0", time.Minute) {
		t.Error("the alarm goes on under the next stage too")
	}
}

// TestReviewSpentAtAnyMoment: the daemon is killed, and its supervisor a little later, at many
// moments. A new supervisor's series must say what killed.json says, and SIGHUP must end it.
func TestReviewSpentAtAnyMoment(t *testing.T) {
	r := restartRig(t)
	dir := textfileDir(t)
	file := supervisorFile(t, r, dir)
	start := func() *supervised {
		return supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe, textfileEnv+"="+dir)
	}
	seen := map[string]int{}
	for _, delay := range []time.Duration{0, 5, 10, 20, 30, 45, 60, 90, 130, 200} {
		s := start()
		pid := s.want("serving", "").PID
		r.ready()
		kill(t, pid)
		time.Sleep(delay * time.Millisecond)
		killGone(t, s.cmd.Process.Pid)
		_ = s.ends()
		orphansGone(t, r)
		k, err := readKilled(r.file.Dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(delay, "ms: damaged:", err)
		}
		spent := 0
		if err == nil && (k.Spent || k.Verdict == verdictRestarted) {
			spent = 1
		}
		seen[k.Verdict]++
		s = start()
		s.want("serving", "")
		reportsSpent(t, file, "serving", spent)
		s.signal(syscall.SIGHUP)
		s.want("serving", "")
		reportsSpent(t, file, "serving", 0)
		killGone(t, s.cmd.Process.Pid)
		_ = s.ends()
		orphansGone(t, r)
	}
	t.Log("killed.json at the new supervisor's start:", seen)
}

// orphansGone kills every daemon of this configuration, and waits until the records are free.
func orphansGone(t *testing.T, r *csiRig) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		all, err := filepath.Glob("/proc/[0-9]*/environ")
		if err != nil {
			t.Fatal(err)
		}
		left := 0
		for _, name := range all {
			raw, err := os.ReadFile(name)
			if err != nil || !strings.Contains("\x00"+string(raw), "\x00"+configEnv+"="+r.config+"\x00") {
				continue
			}
			left++
			if pid, err := strconv.Atoi(filepath.Base(filepath.Dir(name))); err == nil {
				endOurs(r.config, pid)
			}
		}
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(left, "daemons do not end")
		}
	}
}

// TestReviewFenceWhileDeciding: SIGUSR1 comes while the supervisor decides. Whatever it decides,
// the guest gets IO and it stays so. The log of the test says what killed.json names.
func TestReviewFenceWhileDeciding(t *testing.T) {
	for what, c := range map[string]struct {
		mode string // of the pool: wait is a yes
		look error  // of the look at the program directly before the start
		says string
	}{
		"yes":                    {"wait", nil, "SIGUSR1 ended the automatic restart"},
		"no":                     {"continue", nil, "failmode=continue"},
		"yes, but no start then": {"wait", errors.New("synthetic"), "synthetic"},
	} {
		t.Run(what, func(t *testing.T) {
			r := restartRig(t)
			s, log, _ := gap(t, r)
			if err := os.Remove(filepath.Join(r.file.Dir, killedFile)); err != nil { // gap has decided once
				t.Fatal(err)
			}
			sigs, queued := make(chan os.Signal), make(chan struct{})
			s.sigs, s.start, s.deadline, s.used = sigs, false, time.Time{}, false
			s.last, s.reason = fromOutside(""), "killed"
			s.last.at = time.Now()
			go func() { close(queued); sigs <- syscall.SIGUSR1 }()
			<-queued
			pool(t, c.mode, nil)
			s.decide(t.Context()) // the signal waits all the time
			if s.start {
				if err := s.begin(t.Context()); err != nil {
					t.Fatal("fixture:", err)
				}
				old := statProgram
				t.Cleanup(func() { statProgram = old })
				if c.look != nil {
					statProgram = func(string) (os.FileInfo, error) { return nil, c.look }
				}
				if err := unix.Flock(int(s.rec.dir.Fd()), unix.LOCK_UN); err != nil {
					t.Fatal(err)
				}
				s.serve(t.Context())
				s.decide(t.Context())
			}
			s.keepNo(t.Context())
			k := r.killedJSON()
			if s.start || k.Verdict != verdictRefused || !strings.Contains(k.Reason, c.says) {
				t.Errorf("start %t, %+v\n%s", s.start, k, log)
			}
			t.Logf("killed.json names SIGUSR1: %t (%s)", strings.Contains(k.Reason, "SIGUSR1"), k.Reason)
			select { // refuse-all takes it if serve did not, and does nothing
			case <-sigs:
			default:
			}
		})
	}
}
