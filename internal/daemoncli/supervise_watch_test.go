//go:build linux

package daemoncli

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"golang.org/x/sys/unix"
)

// alive fails the test if the process was ended: detection must not kill.
func alive(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatal("the daemon is gone:", err)
	}
}

// TestSuperviseHungDaemon (task 7c5): a daemon that stops answering after it was ready is
// reported, with its PID and again and again. It is not ended and nothing answers in its
// place. Once it answers again the state is serving.
func TestSuperviseHungDaemon(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon", probeEnv+"=100ms")
	daemon := s.want("serving", "")
	staged := r.stage()
	time.Sleep(time.Second)
	select {
	case st := <-s.states:
		t.Fatalf("a daemon that answers: %+v", st)
	default:
	}
	for range 2 {
		if err := syscall.Kill(daemon.PID, syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		if st := s.want("hung", "does not answer"); st.PID != daemon.PID {
			t.Fatalf("%+v, want the PID %d", st, daemon.PID)
		}
		s.logged("THE DAEMON HANGS", 3)
		s.signal(syscall.SIGTERM) // still refused under a stage
		s.logged("stop refused", 1)
		alive(t, daemon.PID)
		if err := syscall.Kill(daemon.PID, syscall.SIGCONT); err != nil {
			t.Fatal(err)
		}
		if st := s.want("serving", ""); st.PID != daemon.PID {
			t.Fatalf("%+v, want the PID %d", st, daemon.PID)
		}
		r.wantNFS("awake", 0)
	}
	if st := r.ready(); st.Stage == nil || st.Stage.Generation != staged.Stage {
		t.Fatalf("status %+v", st)
	}
}

// TestSuperviseKilledWithHungThread (review 2 of ta5, N3): killed from outside, but one
// thread hangs in the kernel. Nothing answers and the process is not reaped. It still has
// its locks, so the supervisor says so and starts nothing until it has really ended.
func TestSuperviseKilledWithHungThread(t *testing.T) {
	path, h, release := hang(t)
	r := etcdRig(t)
	s := supervise(t, r, "daemon", probeEnv+"=100ms", hangEnv+"="+path)
	daemon := s.want("serving", "")
	r.stage()
	<-h.asked
	kill(t, daemon.PID)
	if st := s.want("hung", ""); st.PID != daemon.PID {
		t.Fatalf("%+v, want the PID %d", st, daemon.PID)
	}
	s.logged("THE DAEMON HANGS", 2)
	select {
	case st := <-s.states:
		t.Fatalf("a second server beside the daemon? %+v", st)
	case <-time.After(500 * time.Millisecond):
	}
	dir, err := os.Open(r.file.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatal("the daemon's lock:", err)
	}
	release()
	s.want("refusing", "killed")
	r.wantNFS("gone at last", nfs3StatusIO)
}

// TestAskExport: only a daemon that takes the connection answers, whether it replies or
// turns this host away.
func TestAskExport(t *testing.T) {
	old := superviseAnswer
	superviseAnswer = 200 * time.Millisecond
	t.Cleanup(func() { superviseAnswer = old })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := netip.MustParseAddrPort(l.Addr().String())
	if err := askExport(t.Context(), addr); err == nil {
		t.Fatal("a listener that accepts nothing")
	}
	how := make(chan func(net.Conn), 1)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go (<-how)(conn)
		}
	}()
	superviseAnswer = time.Minute // these answers come, however late: a loaded machine needs more than 200 ms for some
	how <- func(net.Conn) {}      // the connection of the first question, which nobody accepted
	reset := func(c net.Conn) { _ = c.(*net.TCPConn).SetLinger(0); _ = c.Close() }
	for range 2000 { // a reset can come before connect has returned (review 1, N6)
		how <- reset
		if err := askExport(t.Context(), addr); err != nil {
			t.Fatal("reset: ", err)
		}
	}
	for name, f := range map[string]func(net.Conn){
		"turned away": func(c net.Conn) { _ = c.Close() },
		"a reply":     func(c net.Conn) { _, _ = c.Write([]byte{0x80}) },
	} {
		how <- f
		if err := askExport(t.Context(), addr); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	superviseAnswer = 200 * time.Millisecond // nobody says anything any more
	how <- func(net.Conn) {}
	if err := askExport(t.Context(), addr); err == nil {
		t.Error("accepted, but no answer")
	}
	_ = l.Close()
	if err := askExport(t.Context(), addr); err == nil {
		t.Error("no listener")
	}
}

// TestHungWorker: a worker that hangs on its disk leaves the front end answering.
func TestHungWorker(t *testing.T) {
	limit := superviseOperation.Milliseconds()
	for _, x := range []struct {
		n    *admin.NFS
		hung string
	}{
		{&admin.NFS{CSI: &admin.NFSCSI{}}, ""},
		{&admin.NFS{CSI: &admin.NFSCSI{OperationMS: limit}}, ""},
		{&admin.NFS{CSI: &admin.NFSCSI{OperationMS: limit + 1}}, "one operation"},
	} {
		err := hungWorker(x.n)
		if (err == nil) != (x.hung == "") || err != nil && !strings.Contains(err.Error(), x.hung) {
			t.Errorf("%+v: %v, want %q", x.n, err, x.hung)
		}
	}
}

// TestNFSObservationCSI: the observation's own part exists under nfs_csi only.
func TestNFSObservationCSI(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	for _, csi := range []bool{true, false} {
		if !csi {
			put(t, r.config, r.with(func(c *Config) { c.NFSCSI = "" }))
		}
		_, stop := startNFSServe(t, r.config)
		var out bytes.Buffer
		if err := runNFSStatus(t.Context(), r.config, &out); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), `"csi":{"operation_ms":`); got != csi {
			t.Errorf("nfs_csi %v: %s", csi, out.String())
		}
		if strings.Contains(out.String(), `"answer"`) {
			t.Errorf("without nfs_restart_after_kill: %s", out.String())
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
}
