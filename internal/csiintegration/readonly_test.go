//go:build linux

package csiintegration

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"google.golang.org/grpc/codes"
)

// switchView is what an operator does to serve the volume's other view: nothing is staged,
// so the supervisor stops, and a new one starts with the changed configuration.
func (e *export) switchView(readOnly bool) {
	e.w.l.t.Helper()
	e.sup.signal(syscall.SIGTERM)
	must(e.w.l.t, e.sup.wait())
	e.csi["read_only"] = readOnly
	e.write("csi.json", e.csi)
	e.supervise()
	e.wantState("serving", 0)
	if st := e.ready(); st.ReadOnly != readOnly {
		e.w.l.t.Fatalf("status %+v", st)
	}
	e.mode = writer
	if readOnly {
		e.mode = reader
	}
	e.w.l.step("%s is served with read-only %t", e.name, readOnly)
}

// remount changes how the guest itself mounted the stage, as only root there can.
func remount(t *testing.T, path, how string) {
	t.Helper()
	if out, err := exec.Command("mount", "-i", "-o", "remount,nosuid,nodev,"+how, path).CombinedOutput(); err != nil {
		t.Fatalf("remount %s: %v: %s", how, err, out)
	}
	raw, err := os.ReadFile("/proc/self/mountinfo")
	must(t, err)
	for line := range strings.Lines(string(raw)) {
		left, right, _ := strings.Cut(line, " - ")
		if l, r := strings.Fields(left), strings.Fields(right); l[4] == path &&
			slices.Contains(strings.Split(l[5], ","), how) && slices.Contains(strings.Split(r[2], ","), how) {
			return
		}
	}
	t.Fatalf("%s is not %s", path, how)
}

// refusesWrites: neither a new name nor a change of the file "data" is possible in dir.
func refusesWrites(t *testing.T, what, dir string) {
	t.Helper()
	for name, f := range map[string]func() error{
		"mkdir":  func() error { return os.Mkdir(filepath.Join(dir, "new"), 0o700) },
		"append": func() error { return save(filepath.Join(dir, "data"), "more\n") },
		"remove": func() error { return os.Remove(filepath.Join(dir, "data")) },
		"chmod":  func() error { return os.Chmod(filepath.Join(dir, "data"), 0o777) },
	} {
		err := f()
		t.Logf("%s: %s: %v", what, name, err)
		// The server's ACCESS offers no write, so the guest may not even send the call.
		if !errors.Is(err, syscall.EROFS) && !errors.Is(err, syscall.EACCES) {
			t.Fatalf("%s: %s gives %v", what, name, err)
		}
	}
}

// A volume is filled through its read-write view and then read through the read-only one,
// which the server enforces also against a guest that remounts it read-write. Neither
// kind of PV is staged at the view of the other kind.
func TestK05ReadOnlyView(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.mode = reader
	l.wantError(a.stage(), codes.FailedPrecondition, "view-enforcement-missing")
	a.mode = writer
	a.up("pod-1")
	must(t, save(filepath.Join(a.target("pod-1"), "data"), "kept\n"))
	a.down("pod-1")

	a.switchView(true)
	a.mode = writer
	l.wantError(a.stage(), codes.FailedPrecondition, "access-mode-refused")
	a.mode = reader
	a.up("pod-2")
	a.works("publish", func() error { return a.publish("pod-3") })
	for _, pod := range []string{"pod-2", "pod-3"} {
		l.wantFile(filepath.Join(a.target(pod), "data"), "kept\n")
		refusesWrites(t, "a pod's mount", a.target(pod))
	}
	l.step("two pods read the volume, and neither can write")

	remount(t, a.staging(), "rw")
	refusesWrites(t, "the guest's own read-write mount", a.staging())
	remount(t, a.staging(), "ro")
	l.wantFile(filepath.Join(a.staging(), "data"), "kept\n")
	l.step("the server refuses writes also when the guest mounted read-write")
	a.down("pod-2", "pod-3")

	a.switchView(false)
	a.up("pod-4")
	file := filepath.Join(a.target("pod-4"), "data")
	must(t, save(file, "and more\n"))
	l.wantFile(file, "kept\nand more\n")
	a.down("pod-4")
	l.end()
}
