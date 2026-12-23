//go:build linux

package csicommand

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestSystemd runs the launcher against a real systemd and system bus, as root
// without capabilities, in private namespaces (testdata/systemd.sh):
//
//	HFS_CSI_SYSTEMD=1 go test -run '^TestSystemd$' -v ./internal/csicommand
//
// It needs root, systemd and dbus-daemon, so it is off unless asked for. The driver
// is a stand-in whose child holds a lock file, as a blocked mount command does.
func TestSystemd(t *testing.T) {
	switch os.Getenv("HFS_CSI_SYSTEMD") {
	case "":
		t.Skip("set HFS_CSI_SYSTEMD=1 (needs root and systemd)")
	case "inside":
		insideSystemd(t)
		return
	}
	self, err := os.Executable()
	must(t, err)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	console, err := exec.CommandContext(ctx, "testdata/systemd.sh", dir, self).CombinedOutput()
	result, readErr := os.ReadFile(filepath.Join(dir, "out", "result"))
	t.Logf("%s", result)
	if err != nil || readErr != nil || !strings.Contains(string(result), "--- PASS: TestSystemd") {
		t.Fatalf("%v, %v; console:\n%s", err, readErr, console)
	}
}

// lockHeld reports whether a process holds the lock of the file.
func lockHeld(t *testing.T, path string) bool {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	must(t, err)
	defer func() { _ = f.Close() }()
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 300 {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func insideSystemd(t *testing.T) {
	status, err := os.ReadFile("/proc/self/status")
	must(t, err)
	if !strings.Contains(string(status), "CapEff:\t0000000000000000") || os.Geteuid() != 0 {
		t.Fatalf("this is not root without capabilities:\n%s", status)
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	b, err := dialBus(t.Context(), busSocket)
	must(t, err)
	// driver starts a child that goes on for a while, then waits for its own end.
	driver := func(lock, seconds string) []string {
		return []string{"/bin/sh", "-c", "setsid flock " + lock + " sleep " + seconds + " & exec sleep 1000"}
	}
	run := func(argv []string) (stop func() error) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- launch(ctx, b, argv, log) }()
		return func() error { cancel(); return <-done }
	}
	units := func() []unit {
		u, err := b.list(t.Context(), unitPrefix+"*")
		must(t, err)
		return u
	}

	// 1. The unit is stopped while its child is blocked.
	first, second := "/run/first.lock", "/run/second.lock"
	stop := run(driver(first, "8"))
	eventually(t, "the first child runs", func() bool { return lockHeld(t, first) })
	name := units()[0].name
	pid := property(t, "MainPID", name)
	cgroup, err := os.ReadFile("/proc/" + pid + "/cgroup")
	must(t, err)
	if !strings.Contains(string(cgroup), "/system.slice/"+name) {
		t.Errorf("the driver is in cgroup %s", cgroup)
	}
	// Without a capability this process may not look at the driver's namespaces.
	for _, p := range []string{"PrivateMounts", "PrivateNetwork"} {
		if got := property(t, p, name); got != "no" {
			t.Errorf("%s=%s", p, got)
		}
	}
	began := time.Now()
	must(t, stop())
	if !lockHeld(t, first) || time.Since(began) > 5*time.Second {
		t.Fatal("the blocked child did not survive the stop of its unit, or the stop waited for it")
	}
	left := units()
	t.Logf("after the stop: %+v", left)
	if len(left) != 1 || !left[0].ended() {
		t.Fatalf("units %+v", left)
	}

	// 2. The next driver starts at once; the child still goes on.
	stop = run(driver(second, "1"))
	eventually(t, "a second driver", func() bool { return len(units()) == 2 })
	if !lockHeld(t, first) {
		t.Fatal("the next launcher ended the child")
	}
	eventually(t, "systemd forgets the first unit", func() bool { return len(units()) == 1 })
	if lockHeld(t, first) {
		t.Fatal("the first unit went while its child ran")
	}
	must(t, stop())
	eventually(t, "no unit is left", func() bool { return len(units()) == 0 })

	// 3. A launcher that is killed leaves its driver; the next one stops it.
	must(t, b.start(t.Context(), unitPrefix+"0.service", driver(second, "1")))
	stop = run(driver(second, "1"))
	eventually(t, "the earlier driver is stopped", func() bool {
		u := units()
		return len(u) == 1 && u[0].name != unitPrefix+"0.service" && u[0].state == "active"
	})

	// 4. A driver that dies is reported.
	pid = property(t, "MainPID", units()[0].name)
	must(t, exec.Command("kill", "-9", pid).Run())
	eventually(t, "the unit has ended", func() bool { return len(units()) == 0 || units()[0].ended() })
	time.Sleep(3 * poll)
	wantError(t, stop(), "ended by itself")

	// 5. A binary that cannot run is an error.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	wantError(t, launch(ctx, b, []string{"/run/none"}, log), "ended by itself")
	must(t, b.Close())
}

func property(t *testing.T, name, unit string) string {
	t.Helper()
	out, err := exec.Command("systemctl", "show", "--value", "-p", name, unit).Output()
	must(t, err)
	return strings.TrimSpace(string(out))
}
