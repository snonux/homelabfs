//go:build linux

package csiintegration

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
)

func umount(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("umount", path).CombinedOutput(); err != nil {
		t.Fatalf("umount %s: %v: %s", path, err, out)
	}
}

// Somebody unmounts the staging path under a pod. The pod keeps its mount, and no
// further pod gets the empty directory below.
func TestK04MissingMount(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	file := filepath.Join(a.target("pod-1"), "data")
	must(t, save(file, "one\n"))
	umount(t, a.staging())
	must(t, save(file, "two\n"))
	l.wantFile(file, "one\ntwo\n")
	l.step("staging path unmounted by hand: the pod's bind mount keeps the NFS mount")

	err := a.publish("pod-2")
	t.Log("publish without the staged mount: ", err)
	l.wantError(err, codes.FailedPrecondition, "")
	if left := l.mountsAt(a.target("pod-2")); len(left) != 0 {
		t.Fatalf("pod-2 got %+v", left)
	}
	l.step("a second pod is refused and gets no mount")

	a.works("unpublish", func() error { return a.unpublish("pod-2") })
	a.down("pod-1")
	a.up("pod-2")
	l.wantFile(filepath.Join(a.target("pod-2"), "data"), "one\ntwo\n")
	l.step("after a normal unpublish and unstage the volume is staged again")
	a.down("pod-2")
	l.end()
}

// Another filesystem lies over the staging path: it is neither published nor
// unmounted.
func TestK04ForeignMount(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.works("stage", a.stage)
	must(t, exec.Command("mount", "-t", "tmpfs", "-o", "size=64k", "foreign", a.staging()).Run())
	err := a.publish("pod-1")
	t.Log("publish of a covered stage: ", err)
	if err == nil || len(l.mountsAt(a.target("pod-1"))) != 0 {
		t.Fatalf("published: %+v", l.mountsAt(a.target("pod-1")))
	}
	err = a.unstage()
	t.Log("unstage of a covered stage: ", err)
	if err == nil {
		t.Fatal("unstaged below a foreign mount")
	}
	if left := l.mountsAt(a.staging()); len(left) != 2 || left[1].source != "foreign" {
		t.Fatalf("at the staging path: %+v", left)
	}
	l.step("a foreign mount at the staging path: publish and unstage are refused, it stays")
	umount(t, a.staging())
	a.up("pod-1")
	a.down("pod-1")
	l.end()
}

// stopRefused asks the supervisor to stop and waits until it says that it does not.
// Its state is no answer: "serving" was true before the signal arrived.
func (e *export) stopRefused() {
	e.w.l.t.Helper()
	e.sup.signal(syscall.SIGTERM)
	e.w.l.until("the supervisor of "+e.name+" refuses the stop", func() error {
		log, err := os.ReadFile(e.w.l.path(e.sup.name + ".log"))
		if err == nil && !strings.Contains(string(log), "stop refused: a stage is recorded") {
			err = errors.New("not in its log")
		}
		if err != nil && e.sup.ended() {
			e.w.l.t.Fatal("the supervisor ended under a stage: ", e.sup.err)
		}
		return err
	})
}

// A stop of the supervisor is refused under a stage. A daemon that does not answer
// leaves the mount there and the pod waiting, without an error.
func TestK04DaemonStopped(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	before := a.generations()
	pid := a.pid()
	a.stopRefused()
	a.wantSame(before)
	file := filepath.Join(a.target("pod-1"), "data")
	must(t, save(file, "one\n"))
	if a.sup.ended() || a.pid() != pid {
		t.Fatalf("the supervisor ended (%v) or has a new daemon: %d, was %d", a.sup.ended(), a.pid(), pid)
	}
	l.step("SIGTERM under a stage: the supervisor goes on and the export serves")

	must(t, syscall.Kill(pid, syscall.SIGSTOP))
	wrote := make(chan error, 1)
	go func() { wrote <- save(file, "two\n") }()
	select {
	case err := <-wrote:
		t.Fatal("a write ended without a server: ", err)
	case <-time.After(3 * time.Second):
	}
	if n := len(l.mountsAt(a.target("pod-1"))); n != 1 {
		t.Fatalf("%d mounts at the target", n)
	}
	must(t, syscall.Kill(pid, syscall.SIGCONT))
	must(t, <-wrote)
	l.wantFile(file, "one\ntwo\n")
	a.wantSame(before)
	l.step("the daemon paused for 3 s: the write waited and then succeeded")
	if _, err := os.Stat(a.staging()); err != nil {
		t.Fatal(err)
	}
	a.down("pod-1")
	l.end()
}
