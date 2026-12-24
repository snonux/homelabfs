package sshexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker/launchguard"
)

// local is the launch guard's view of the simulated host: the real helper,
// run beside its held lock.
func (h *host) local() launchHost {
	h.t.Helper()
	h.put("root/bin/wrapped", "FAKE="+h.dir+" exec /bin/sh "+h.script+" \"$@\"\n")
	h.put("bin/vm-here", "#!/bin/sh\nFAKE="+h.dir+" exec "+h.dir+"/bin/vm \"$@\"\n")
	if err := os.Chmod(filepath.Join(h.dir, "bin/vm-here"), 0o755); err != nil {
		h.t.Fatal(err)
	}
	return launchHost{client: &Client{run: lockedHelper{filepath.Join(h.dir, "root/bin/wrapped")}, helper: h.client.helper},
		vm: filepath.Join(h.dir, "bin/vm-here"), out: os.Stderr}
}

// With the lock held, the helper refuses everyone else and still answers the
// guard, with the same identities that an enrolment pins.
func TestLookBesideTheHeldLock(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	pinned, err := h.enrol().Guests[0].shown()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(h.dir, "root/lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := h.client.inspect(t.Context(), "hfs-test0"); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("another caller: %v", err)
	}
	l := h.local()
	if got, err := l.Look("hfs-test0"); err != nil || !reflect.DeepEqual(got, launchguard.Facts{Target: pinned, PID: "4242", Others: []string{"4242"}, Context: true}) {
		t.Errorf("running: %+v %v", got, err)
	}
	h.put("vms/hfs-test0", stoppedRow)
	h.put("exit", "1")
	h.remove("vmm/hfs-test0")
	if got, err := l.Look("hfs-test0"); err != nil || !reflect.DeepEqual(got, launchguard.Facts{Target: pinned, Stopped: true}) {
		t.Errorf("stopped: %+v %v", got, err)
	}
	h.wantNoStop()
}

// Neither up nor down, or no answer at all: never Stopped, never a PID.
func TestLookOfAnUnclearGuest(t *testing.T) {
	for name, change := range map[string]func(*host){
		"bootloader":    func(h *host) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Bootloader (4242)") },
		"locked":        func(h *host) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Locked (f3)") },
		"process gone":  func(h *host) { h.put("lstart", "") },
		"vm list fails": func(h *host) { h.put("vm-fails", "") },
		"autostart":     func(h *host) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - Yes [1] Stopped") },
		"rocky runs":    func(h *host) { h.put("vms/rocky", "default uefi 4 12G - No Running (99)") },
		"zq3 runs":      func(h *host) { h.put("vmm/hfs-zq3-r1", "") },
		"other helper":  func(h *host) { h.client.helper = HelperSHA256() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			change(h)
			if f, err := h.local().Look("hfs-test0"); f.Stopped || f.PID != "" {
				t.Errorf("%+v %v", f, err)
			}
		})
	}
}

func TestStartRunsVMStartOnce(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	l := h.local()
	if ran, err := l.Start("hfs-test0"); !ran || err != nil || h.get("calls") != "vm start hfs-test0\n" {
		t.Errorf("%v %v, calls %q", ran, err, h.get("calls"))
	}
	h.put("bin/vm", "#!/bin/sh\nexit 1\n")
	if ran, err := l.Start("hfs-test0"); !ran || err == nil {
		t.Errorf("failed command: %v %v", ran, err)
	}
	l.vm = filepath.Join(h.dir, "bin/absent")
	if ran, err := l.Start("hfs-test0"); ran || err == nil {
		t.Errorf("missing command: %v %v", ran, err)
	}
}

func TestLaunchCommandLine(t *testing.T) {
	var got launchguard.Guard
	var id launchguard.Identity
	calls, fail := 0, error(nil)
	c := cli{out: &strings.Builder{}, launch: func(_ context.Context, g launchguard.Guard, name string, i launchguard.Identity) (launchguard.Started, error) {
		calls, got, id = calls+1, g, i
		return launchguard.Started{PID: "4242"}, fail
	}}
	place := []string{"launch", "-store", "/s", "-copy", "/c"}
	for _, bad := range [][]string{place, {"launch", "-name", "hfs-test0"}, append(place, "-name", "hfs-test0", "-launch", launchUUID),
		append(place, "-name", "hfs-test0", "-launch", "x", "-incarnation", "y"), append(place, "-name", "hfs-test0", "extra")} {
		if err := c.run(t.Context(), bad); err == nil || calls != 0 {
			t.Fatalf("%q accepted", bad)
		}
	}
	if err := c.run(t.Context(), append(place, "-name", "hfs-test0")); err != nil || id != (launchguard.Identity{}) || got.Store != "/s" || got.Copy != "/c" {
		t.Errorf("%+v %+v %v", got, id, err)
	}
	h := got.Host.(launchHost)
	if h.vm != "/usr/local/sbin/vm" || h.client.helper != HelperSHA256() || h.client.run != (lockedHelper{"/s/bin/hfs-fence-host"}) {
		t.Errorf("host %+v", h)
	}
	if err := c.run(t.Context(), append(place, "-name", "hfs-test0", "-launch", launchUUID, "-incarnation", incarnation)); err != nil || id.Launch[0] != 0x51 || id.Incarnation[0] != 0x41 {
		t.Errorf("%+v %v", id, err)
	}
	if fail = os.ErrPermission; !errors.Is(c.run(t.Context(), append(place, "-name", "hfs-test0")), fail) {
		t.Error("a refusal is not reported")
	}
}

// The real command takes no other store: not a copy of it, not a link to it.
func TestTheRealLaunchTakesOnlyTheInstalledStore(t *testing.T) {
	c := cli{out: &strings.Builder{}, launch: launchAsRoot}
	link := filepath.Join(t.TempDir(), "store")
	if err := os.Symlink(launchguard.InstalledStore, link); err != nil {
		t.Fatal(err)
	}
	for _, places := range [][2]string{{t.TempDir(), t.TempDir()}, {link, launchguard.InstalledCopy}, {launchguard.InstalledStore, t.TempDir()}} {
		if err := c.run(t.Context(), []string{"launch", "-store", places[0], "-copy", places[1], "-name", "hfs-test0"}); !errors.Is(err, launchguard.ErrPlace) {
			t.Errorf("%q: %v", places, err)
		}
	}
}

// The signals of a lost session do not end the guard, and a child does not
// inherit that.
func TestSignalsDoNotEndTheGuard(t *testing.T) {
	catching(func() {
		for _, s := range []syscall.Signal{syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGUSR1} {
			if err := syscall.Kill(os.Getpid(), s); err != nil {
				t.Fatal(err)
			}
			err := exec.Command("/bin/sh", "-c", `kill -"$0" $$; exit 0`, unix.SignalName(s)[3:]).Run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != s {
				t.Errorf("a child with %v: %v", s, err)
			}
		}
	})
}
