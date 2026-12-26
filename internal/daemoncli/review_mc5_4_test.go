//go:build linux

package daemoncli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Attacks of the fourth review of mc5 on the cure of C1 and C2 (b8b70dfe), with real daemons.

// notArmed watches for a while that killed.json stays, and that the series is 1. A machine that is
// too slow for a question in that time makes the test weaker, never red.
func notArmed(t *testing.T, r *csiRig, file string, during time.Duration) {
	t.Helper()
	for end := time.Now().Add(during); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := readKilled(r.file.Dir); err != nil {
			t.Fatal("killed.json is gone or damaged:", err)
		}
	}
	reportsSpent(t, file, "serving", 1)
}

// TestReviewUnstageArmsOneOnly: SIGHUP after an unstage allows exactly one more restart. The next
// stage gets it at its first kill, and IO at its second, also under a new supervisor.
func TestReviewUnstageArmsOneOnly(t *testing.T) {
	r := restartRig(t)
	dir := textfileDir(t)
	file := supervisorFile(t, r, dir)
	start := func() *supervised {
		return supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe, textfileEnv+"="+dir)
	}
	s := start()
	kill(t, s.want("serving", "").PID)
	s.want("serving", "")
	r.unstage(r.ready().Stage.Generation)
	s.signal(syscall.SIGHUP)
	pid := s.want("serving", "").PID
	s.logged(armed, 1)
	reportsSpent(t, file, "serving", 0)
	if _, err := os.Lstat(filepath.Join(r.file.Dir, killedFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("still there:", err)
	}
	r.ready()
	r.stage()
	g := r.guest()
	g.want("the next stage", 0)
	kill(t, pid)
	pid = s.want("serving", "").PID
	g.want("restarted", 0)
	reportsSpent(t, file, "serving", 1)
	kill(t, pid)
	s.refuses(spentLog)
	if s.count(armed) != 1 {
		t.Error("allowed again without an operator")
	}
	killGone(t, s.cmd.Process.Pid)
	_ = s.ends()
	s = start()
	s.want("refusing", "the last supervisor refused")
	reportsSpent(t, file, "refusing", 1)
}

// TestReviewLostClaimDoesNotArm: the stage is recorded, but its claim was lost, so the daemon
// that SIGHUP started answers IO. It must allow nothing, and the kill after it gives IO.
func TestReviewLostClaimDoesNotArm(t *testing.T) {
	r := restartRig(t)
	dir := textfileDir(t)
	file := supervisorFile(t, r, dir)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"=1s", textfileEnv+"="+dir)
	pid := s.want("serving", "").PID
	r.ready()
	r.loseClaim()
	kill(t, pid)
	s.want("refusing", "")
	s.refusedOnDisk("")
	put(t, filepath.Join(r.file.Dir, killedFile), []byte(spentText)) // as after a used restart
	killGone(t, s.cmd.Process.Pid)
	_ = s.ends()
	s = supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"=1s", textfileEnv+"="+dir)
	s.want("refusing", "the last supervisor refused")
	s.signal(syscall.SIGHUP)
	pid = s.want("serving", "").PID // the state says so; the guest gets IO
	r.wantNFS("the claim was lost", nfs3StatusIO)
	notArmed(t, r, file, 5*time.Second)
	kill(t, pid)
	s.want("refusing", "")
	if k := r.killedJSON(); k.Verdict != verdictRefused {
		t.Errorf("%+v", k)
	}
	if s.count(armed) != 0 {
		t.Error("a stage that is not served allows another restart")
	}
}

// TestReviewUnreadableRecordsThenGone: nothing is allowed while the records are damaged, and it is
// once they can be read and hold no stage. The daemon that serves meanwhile is never touched.
func TestReviewUnreadableRecordsThenGone(t *testing.T) {
	r := keyOnRig(t)
	name := filepath.Join(r.file.Dir, "records", "records")
	good, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(r.file.Dir, killedFile), []byte(spentText))
	s, _ := inProcess(t, r)
	s.judges, s.used = true, true
	d := &child{s: s, ready: true, arms: true}
	for range 3 {
		put(t, name, []byte("damaged"))
		if d.answered(t.Context(), says("refusing")); !d.arms || !s.used {
			t.Fatal("allowed with records that say nothing")
		}
	}
	put(t, name, good)
	if d.answered(t.Context(), says("refusing")); d.arms || s.used {
		t.Error("not allowed although no stage is recorded")
	}
}
