//go:build linux

package csiintegration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
)

// The driver ends, cleanly and by a kill: the mounts and the open file of the pod
// stay, and repeated calls find the same generations.
func TestK01DriverRestart(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	before := a.generations()
	f, err := os.OpenFile(filepath.Join(a.target("pod-1"), "data"), os.O_CREATE|os.O_RDWR, 0o600)
	must(t, err)
	l.step("staged and published")
	want := ""
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		w.stopDriver(s)
		text := s.String() + "\n"
		want += text
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
		must(t, f.Sync())
		a.wantSame(before)
		w.startDriver()
		a.works("stage again", a.stage)
		a.works("publish again", func() error { return a.publish("pod-1") })
		a.wantSame(before)
		l.wantFile(filepath.Join(a.staging(), "data"), want)
		l.step("driver ended by %s: the pod wrote on, nothing was mounted again", s)
	}
	must(t, f.Close())
	a.down("pod-1")
	l.end()
}

// appender writes and syncs lines until it is stopped, as a pod under load.
type appender struct {
	stop chan struct{}
	done chan error
	n    int // after done
}

func appendTo(name string) *appender {
	a := &appender{stop: make(chan struct{}), done: make(chan error, 1)}
	go func() {
		for {
			select {
			case <-a.stop:
				a.done <- nil
				return
			default:
			}
			if err := save(name, fmt.Sprintln(a.n)); err != nil {
				a.done <- fmt.Errorf("line %d: %w", a.n, err)
				return
			}
			a.n++
		}
	}()
	return a
}

// text is what n lines look like.
func (a *appender) text() string {
	var b strings.Builder
	for i := range a.n {
		fmt.Fprintln(&b, i)
	}
	return b.String()
}

// An operator restarts the daemon under a writing pod: no call of the pod fails,
// and stage, publication and mount are the same afterwards.
func TestK01DaemonPlannedRestart(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	before, old := a.generations(), a.ready().Authority
	file := filepath.Join(a.target("pod-1"), "log")
	pod := appendTo(file)
	time.Sleep(500 * time.Millisecond)
	a.hangup()
	time.Sleep(500 * time.Millisecond)
	close(pod.stop)
	if err := <-pod.done; err != nil {
		t.Fatal("the pod saw the restart: ", err)
	}
	if pod.n < 2 {
		t.Fatalf("only %d writes", pod.n)
	}
	l.wantFile(file, pod.text())
	a.wantSame(before)
	if now := a.ready().Authority; now.Incarnation == old.Incarnation {
		t.Fatalf("the authority is still %+v", now)
	}
	for _, s := range a.states() {
		if s.Supervisor == "refusing" {
			t.Fatalf("the supervisor refused meanwhile: %+v", s)
		}
	}
	l.step("%d synced writes over a planned restart, none failed", pod.n)
	a.works("stage again", a.stage)
	a.works("publish again", func() error { return a.publish("pod-1") })
	a.wantSame(before)
	l.step("the same stage, publication and mount under the new authority")
	a.down("pod-1")
	l.end()
}

// wantAnsweredIO writes to f and wants the server's own NFS3ERR_IO. A soft mount
// makes an IO error of its silence too, but not before timeo, which is 3 s.
func (l *lab) wantAnsweredIO(f *os.File) {
	l.t.Helper()
	began := time.Now()
	_, err := f.WriteString("lost\n")
	if err == nil {
		err = f.Sync()
	}
	took := time.Since(began)
	l.wantIO("a write while the supervisor refuses", err)
	if took >= 3*time.Second {
		l.t.Fatalf("the IO error took %s: that is a soft mount without an answer", took)
	}
	l.t.Logf("IO after %s", took)
	_ = f.Close() // it may say so again
}

// The daemon is killed: the export answers IO and the driver UNAVAILABLE until an
// operator's SIGHUP. What fsync confirmed is still there, in the same mount.
func TestK01DaemonKilled(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	before := a.generations()
	file := filepath.Join(a.target("pod-1"), "log")
	must(t, save(file, "confirmed\n"))
	f, err := os.OpenFile(filepath.Join(a.target("pod-1"), "open"), os.O_CREATE|os.O_RDWR, 0o600)
	must(t, err)
	l.step("one write is confirmed")

	a.killDaemon()
	l.wantAnsweredIO(f)
	l.wantError(a.stage(), codes.Unavailable, "")
	l.wantError(a.publish("pod-2"), codes.Unavailable, "")
	if n := len(l.mountsAt(a.target("pod-1"))); n != 1 {
		t.Fatalf("%d mounts at the target", n)
	}
	l.step("while it refuses: IO for the pod, UNAVAILABLE for kubelet, the mounts stay")

	a.hangup()
	a.wantSame(before)
	l.wantFile(file, "confirmed\n")
	must(t, save(file, "after\n"))
	l.wantFile(file, "confirmed\nafter\n")
	a.works("publish again", func() error { return a.publish("pod-1") })
	a.wantSame(before)
	l.step("served again in the same mount; the confirmed write is there")

	// Nothing answers for the export's state while the supervisor refuses, so
	// kubelet cannot end the pod's mount either until the daemon is back.
	a.killDaemon()
	l.wantError(a.unpublish("pod-1"), codes.Unavailable, "")
	if n := len(l.mountsAt(a.target("pod-1"))) + len(l.mountsAt(a.staging())); n != 2 {
		t.Fatalf("%d of 2 mounts are left", n)
	}
	l.step("while it refuses, unpublish is UNAVAILABLE and unmounts nothing")
	a.hangup()
	a.down("pod-1")
	l.end()
}

// Daemon and driver are killed together, in either order of their return.
func TestK01BothKilled(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	before := a.generations()
	file := filepath.Join(a.target("pod-1"), "log")
	must(t, save(file, "confirmed\n"))
	for _, driverFirst := range []bool{true, false} {
		w.stopDriver(syscall.SIGKILL)
		a.killDaemon()
		if driverFirst {
			w.startDriver()
			l.wantError(a.stage(), codes.Unavailable, "")
			a.hangup()
		} else {
			a.hangup()
			w.startDriver()
		}
		a.works("stage again", a.stage)
		a.works("publish again", func() error { return a.publish("pod-1") })
		a.wantSame(before)
		l.wantFile(file, "confirmed\n")
		l.step("both killed, driver back first: %v; the same mount", driverFirst)
	}
	a.down("pod-1")
	l.end()
}

// A reboot of the guest needs a guest: namespaces have the machine's boot ID.
func TestK01GuestReboot(t *testing.T) {
	t.Skip("needs a VM as the guest, and a host that sees its process end: guest_vm, FreeBSD only and refused until the proof of cc5 is released. TestGuestReboot and TestUnseenBootBlocks in internal/csihost have the backend's part")
}
