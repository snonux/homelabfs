package sshexec

import (
	"errors"
	"fmt"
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

// Attacks of the review of mb5-local-fd (REVIEW-mb5-local.md, second part). They
// need only /bin/sh, so they run on FreeBSD too, unlike those over the simulated host.

const lookedFor = "HFS_REVIEW_DESCRIPTORS"

// TestADescriptorChild is no test of its own: it is the program that the helper
// ends in below, and says which of the named descriptors it was given.
func TestADescriptorChild(t *testing.T) {
	names := os.Getenv(lookedFor)
	if names == "" {
		return
	}
	for name := range strings.SplitSeq(names, ",") {
		fd, err := strconv.Atoi(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			_, _ = fmt.Printf("inherited %d\n", fd)
		}
	}
	_, _ = fmt.Println("looked")
}

// inherited opens a file without close-on-exec, low and far above, as a shell's
// 9<file and {fd}<file do, with a lock on it. closeAll is the end of the parent.
func inherited(t *testing.T) (file string, fds []int, closeAll func()) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "outer")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Open(file, syscall.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fds = []int{fd}
	for _, above := range []int{100, 900} {
		n, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD, above)
		if err != nil {
			t.Fatal(err)
		}
		fds = append(fds, n)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return file, fds, func() {
		for _, fd := range fds {
			if err := syscall.Close(fd); err != nil {
				t.Errorf("the caller lost its own descriptor %d: %v", fd, err)
			}
		}
	}
}

func lockIsFree(t *testing.T, file string) bool {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

// The helper and all below it get no descriptor above 2, near or far, and the
// caller keeps its own. To run on FreeBSD:
//
//	GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -o sshexec.test ./internal/fencebroker/sshexec
//	./sshexec.test -test.v -test.run 'TestNoDescriptorReachesTheLocalHelper|TestKnownGapTheGuardGivesTheGuestItsDescriptors'
func TestNoDescriptorReachesTheLocalHelper(t *testing.T) { //nolint:paralleltest // other tests' children would inherit them too
	_, fds, closeAll := inherited(t)
	defer closeAll()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Trim(strings.ReplaceAll(fmt.Sprint(fds), " ", ","), "[]")
	env := lookedFor + "=" + names
	body := "exec '" + self + "' -test.run='^TestADescriptorChild$'\n"
	l := fakeHelper(t, body)
	l.env = []string{env}
	// Without the local runner they do arrive, so the look below can see them.
	plain := exec.Command("/bin/sh", l.path) //nolint:gosec // this test
	plain.Env = l.env
	if out, err := plain.CombinedOutput(); err != nil || strings.Count(string(out), "inherited ") != len(fds) {
		t.Fatalf("control: %v %q", err, out)
	}
	for range 2 { // the second call finds them marked already
		out, err := l.Run(t.Context(), "inspect")
		if err != nil || !strings.HasPrefix(string(out), "looked\n") {
			t.Fatalf("%v %q", err, out)
		}
	}
	for _, fd := range fds {
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("descriptor %d of the caller: flags %d, %v", fd, flags, err)
		}
	}
}

// Finding F1: "hfs-fence launch" itself passes them on. vm-bhyve's loop and bhyve
// keep them, and a lock on them, as long as the guest runs. When this fails the gap
// is closed: turn it round.
func TestKnownGapTheGuardGivesTheGuestItsDescriptors(t *testing.T) { //nolint:paralleltest // as above
	dir := t.TempDir()
	vm, end, gone := filepath.Join(dir, "vm"), filepath.Join(dir, "end"), filepath.Join(dir, "gone")
	// As vm-bhyve does: the command returns, the guest's loop goes on without a terminal.
	writeProgram(t, vm, "#!/bin/sh\n(while [ ! -e '"+end+"' ]; do sleep 0.05; done; : >'"+gone+"') </dev/null >/dev/null 2>&1 &\n", 0o700)
	file, _, closeAll := inherited(t)
	ran, err := launchHost{vm: vm, out: os.Stderr}.Start("hfs-test0")
	closeAll() // the guard ends
	free := lockIsFree(t, file)
	if err := errors.Join(err, os.WriteFile(end, nil, 0o600)); !ran || err != nil {
		t.Fatalf("%v %v", ran, err)
	}
	if free {
		t.Error("the guest has no lock of the guard's parent: the gap is closed")
	}
	for range 200 {
		if _, err := os.Stat(gone); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the guest's loop did not end")
}
