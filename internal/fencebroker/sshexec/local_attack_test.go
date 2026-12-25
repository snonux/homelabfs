package sshexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Attacks of the review of mb5-local (REVIEW-mb5-local.md).

// brokerCall is what the child below does: one call over the local runner.
const brokerCall = "HFS_REVIEW_CALL"

// TestABrokerChild is no test of its own: it is the broker that the tests below
// kill in the middle of a call.
func TestABrokerChild(t *testing.T) {
	line := os.Getenv(brokerCall)
	if line == "" {
		return
	}
	l := localHelper{path: os.Getenv("HFS_REVIEW_HELPER"), digest: os.Getenv("HFS_REVIEW_DIGEST"), env: []string{"FAKE=" + os.Getenv("HFS_REVIEW_FAKE")}}
	_, _ = l.Run(t.Context(), line)
}

// broker starts a broker process that makes this one call.
func (h *host) broker(line string) *exec.Cmd {
	h.t.Helper()
	l := h.here()
	cmd := exec.Command(os.Args[0], "-test.run=^TestABrokerChild$") //nolint:gosec // this test
	cmd.Env = append(os.Environ(), brokerCall+"="+line, "HFS_REVIEW_HELPER="+l.path, "HFS_REVIEW_DIGEST="+l.digest, "HFS_REVIEW_FAKE="+h.dir)
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	return cmd
}

func die(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 1000 {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

// lock takes the helper's lock, as a guard or another helper does.
func (h *host) lock() *os.File {
	h.t.Helper()
	f, err := os.Open(filepath.Join(h.dir, "root/lock"))
	if err != nil {
		h.t.Fatal(err)
	}
	until(h.t, "the lock is free", func() bool { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil })
	return f
}

const reviewToken = "0123456789abcdef0123456789abcdef"

func stopLine(g Guest, attempt string) string {
	return strings.Join(append(append([]string{"stop", reviewToken, g.Name}, g.identity()...), strings.Repeat("ab", 32), attempt), " ")
}

// A broker killed between the helper's record of the attempt and vm stop: the
// helper ends its work alone, once, frees the lock, and its closed output does
// no harm. The next broker proves the exit.
func TestABrokerKilledDuringAStopLeavesOneWholeStop(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	h.put("slow-sync", "")
	b := h.broker(stopLine(g, "1"))
	record := filepath.Join(h.dir, "root/launch", strings.ReplaceAll(g.Launch, "-", ""), "stop."+strings.Repeat("ab", 32)+".1")
	until(t, "the attempt is recorded", func() bool { _, err := os.Stat(record); return err == nil })
	h.wantNoStop()
	die(t, b)
	h.remove("slow-sync")
	until(t, "the late stop", func() bool { return h.get("calls") != "" })
	if err := h.lock().Close(); err != nil {
		t.Fatal(err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Errorf("%+v %v", o, err)
	}
	if got := h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Errorf("calls %q", got)
	}
}

// The same in the middle of an arm: the launch is armed or can be, never lost.
func TestABrokerKilledDuringAnArmLeavesAWholeArm(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.enrol().Guests[0]
	h.put("slow-sync", "")
	b := h.broker(strings.Join(append([]string{"arm", reviewToken, g.Name}, g.identity()...), " "))
	until(t, "the launch directory", func() bool {
		_, err := os.Stat(filepath.Join(h.dir, "root/launch", strings.ReplaceAll(g.Launch, "-", "")))
		return err == nil
	})
	die(t, b)
	h.remove("slow-sync")
	until(t, "the next arm", func() bool { return h.client.arm(t.Context(), rpc, g) == nil })
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Errorf("%+v %v", o, err)
	}
}

// A broker that dies while its helper still waits for the lock: the helper's
// first line meets a closed pipe before the verb, so nothing is stopped.
func TestABrokerKilledBeforeTheLockStopsNothing(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	f := h.lock()
	b := h.broker(stopLine(g, "1"))
	until(t, "the helper waits", h.waiting)
	die(t, b)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	until(t, "the helper ends", func() bool { return !h.waiting() })
	if err := h.lock().Close(); err != nil {
		t.Fatal(err)
	}
	h.wantNoStop()
}

// waiting reports whether a helper of this host that was called for a stop runs.
func (h *host) waiting() bool {
	lines, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, name := range lines {
		b, err := os.ReadFile(name)
		if s := string(b); err == nil && strings.Contains(s, h.script+"\x00--locked\x00stop") {
			return true
		}
	}
	return false
}

// A stop whose caller has given up gets the lock only after the guest was started
// anew: it stops nothing. (With the same launch still there it stops that one, as
// it was asked to.)
func TestALateStopNeverHitsTheNextLaunch(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	f := h.lock()
	h.client.run = h.here()
	if err := h.client.stop(t.Context(), replyMargin+500*time.Millisecond, g, request, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stop without time: %v", err)
	}
	until(t, "a helper waits", h.waiting)          // it may start its shell after the caller's time
	h.put("lstart", "Tue Dec 22  11:11:12 2026\n") // the same pid, another process
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	until(t, "the helper ends", func() bool { return !h.waiting() })
	h.wantNoStop()
	if o, err := h.client.observe(t.Context(), rpc, g); err == nil && o.positive() {
		t.Errorf("a proof: %+v", o)
	}
}

// Two attempts at once, the first one late: the lock puts them in order and the
// guest gets one stop.
func TestALateStopAndTheNextAttemptDoNotOverlap(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	h.put("slow-sync", "")
	h.put("hold-sync", "")
	h.client.run = h.here()
	if err := h.client.stop(t.Context(), replyMargin+500*time.Millisecond, g, request, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stop without time: %v", err)
	}
	// The first one stands still, with the lock, until its attempt is on record: else the second
	// could come before it.
	attempt := filepath.Join(h.dir, "root/launch", strings.ReplaceAll(g.Launch, "-", ""), "stop.*.1")
	until(t, "the first attempt is recorded", func() bool { made, _ := filepath.Glob(attempt); return len(made) == 1 })
	h.remove("hold-sync")
	if err := h.client.stop(t.Context(), rpc, g, request, 2); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("the second attempt: %v", err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Errorf("%+v %v", o, err)
	}
	if got := h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Errorf("calls %q", got)
	}
}

// The helper is opened by its path three times: for the digest, by /bin/sh and,
// after the wait for the lock, by lockf's /bin/sh. A file put there in between
// runs. Only root can put it there, and its answer is refused, as over ssh, where
// nothing is compared before the call. So nobody may replace the helper while a
// broker runs (docs/lab/Fence-store.md, "Plans while an operation is open").
func TestAHelperReplacedDuringTheCallIsNoAnswer(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.enrol()
	f := h.lock()
	ended := make(chan error, 1)
	h.client.run = h.here()
	go func() {
		_, err := h.client.inspect(t.Context(), "hfs-test0")
		ended <- err
	}()
	until(t, "the helper waits", func() bool {
		lines, _ := filepath.Glob("/proc/[0-9]*/cmdline")
		for _, name := range lines {
			if b, err := os.ReadFile(name); err == nil && strings.Contains(string(b), h.script+"\x00--locked\x00inspect") {
				return true
			}
		}
		return false
	})
	text := h.get("root/bin/hfs-fence-host") + "echo >" + h.dir + "/ran\n"
	h.put("root/bin/new", text)
	if err := os.Rename(filepath.Join(h.dir, "root/bin/new"), h.script); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; !errors.Is(err, ErrNoAnswer) {
		t.Errorf("the other helper was believed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "ran")); err != nil {
		t.Error("the replaced file did not run: the comment above is wrong")
	}
}

// Finding N1: sshd closes every descriptor before the forced command; the local
// call has to do the same itself. Else one that the broker's own parent left open
// goes through the helper to the supervisor, which runs as long as the guest, and
// a lock on it (lockf, flock, a window driver) outlives the broker.
func TestTheSupervisorKeepsNoInheritedLock(t *testing.T) { //nolint:paralleltest // other tests' children would inherit it too
	h := newHost(t)
	g := h.enrol().Guests[0]
	name := filepath.Join(h.dir, "outer")
	h.put("outer", "")
	fd, err := syscall.Open(name, syscall.O_RDONLY, 0) // no O_CLOEXEC, as a shell's 9<file
	if err != nil {
		t.Fatal(err)
	}
	high, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD, 200) // far above the others, as a shell's {fd}<file can be
	if err := errors.Join(err, syscall.Flock(fd, syscall.LOCK_EX)); err != nil {
		t.Fatal(err)
	}
	h.client.run = h.here()
	err = h.client.arm(t.Context(), rpc, g)
	// The caller itself keeps its descriptors: only its children lose them.
	if err := errors.Join(err, syscall.Close(fd), syscall.Close(high)); err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(h.get("root/launch/" + strings.ReplaceAll(g.Launch, "-", "") + "/armed")))
	if err == nil {
		err = syscall.Kill(pid, 0)
	}
	if err != nil {
		t.Fatalf("no supervisor runs, so this shows nothing: %v", err)
	}
	other, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("the supervisor holds the lock of the broker's parent: %v", err)
	}
}
