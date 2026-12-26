package nfsfront

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Crash tests run the server in a child process (this test binary, running
// TestCrashChild) and kill it with SIGKILL: either between the service
// commit and the reply, or after the reply. The parent then reopens the
// volume in process and checks what survived.

const (
	crashDirEnv  = "HFS_NFS3_CRASH_DIR"
	crashModeEnv = "HFS_NFS3_CRASH_MODE"
)

// killAfterCommit kills its own process with SIGKILL when the service
// receives the first command after a completed Sync of the chosen
// durability. do waits for the Sync's completion before it dispatches the
// next command (a Release, or the reply's Getattr once the WRITE's handle
// is cached, task h55), so the commit is done and no reply has been sent
// yet.
type killAfterCommit struct {
	inner fsapi.Filesystem
	on    fsapi.DurabilityRequest
	armed atomic.Bool
}

func (k *killAfterCommit) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	if k.armed.Load() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {} // the signal is fatal; never reach the service again
	}
	if c.Operation == fsapi.Sync && c.Durability == k.on {
		k.armed.Store(true)
	}
	return k.inner.Dispatch(ctx, r, c)
}

// TestCrashChild is the child server. It does nothing in a normal run.
func TestCrashChild(t *testing.T) {
	dir := os.Getenv(crashDirEnv)
	if dir == "" {
		t.Skip("crash child: run only by the crash tests")
	}
	mode := os.Getenv(crashModeEnv)
	var v *nfsdev.Volume
	var fs fsapi.Filesystem
	var err error
	if strings.HasPrefix(mode, stepMode) {
		v, fs, err = openStepping(dir, mode)
	} else if v, err = nfsdev.Open(context.Background(), dir); err == nil {
		fs = v.Service
	}
	if err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "write":
		fs = &killAfterCommit{inner: fs, on: fsapi.FileDurability}
	case "create":
		fs = &killAfterCommit{inner: fs, on: fsapi.DirectoryDurability}
	}
	s, err := New(Config{Enabled: true, Service: fs, Volume: v.Info.Volume, Root: v.Info.Root, IOBytes: v.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]string{"listen": l.Addr().String()}); err != nil {
		t.Fatal(err)
	}
	_ = s.Serve(l) // runs until the parent kills this process
}

// crashChild starts the child server on dir and returns its address.
func crashChild(t *testing.T, dir, mode string) (*exec.Cmd, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$", "-test.count=1", "-test.timeout=5m")
	cmd.Env = append(os.Environ(), crashDirEnv+"="+dir, crashModeEnv+"="+mode)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	line, err := bufio.NewReader(out).ReadBytes('\n')
	if err != nil {
		t.Fatal("crash child did not start:", err)
	}
	var ready struct{ Listen string }
	if err := json.Unmarshal(line, &ready); err != nil || ready.Listen == "" {
		t.Fatal("crash child ready line", string(line), err)
	}
	return cmd, ready.Listen
}

// mustDieKilled waits for the child and checks it died of SIGKILL.
func mustDieKilled(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("crash child did not die")
	}
	ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatal("crash child did not die of SIGKILL:", cmd.ProcessState)
	}
}

// dialAddr connects a test client to addr.
func dialAddr(t *testing.T, addr string) *client {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &client{t: t, conn: conn, cred: fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}}
}

// encodeCall returns one record body for an NFS call with c's next xid.
func (c *client) encodeCall(proc uint32, args []byte) []byte {
	c.xid++
	e := &encoder{}
	e.uint32(c.xid)
	e.uint32(msgCall)
	e.uint32(rpcVersion)
	e.uint32(progNFS)
	e.uint32(versNFS)
	e.uint32(proc)
	e.uint32(authSys)
	b := &encoder{}
	b.uint32(0)
	b.opaque([]byte("test"))
	b.uint32(c.cred.UID)
	b.uint32(c.cred.GID)
	b.uint32(0)
	e.opaque(b.b)
	e.uint32(authNone)
	e.opaque(nil)
	e.b = append(e.b, args...)
	return e.b
}

// sendNoReply sends one NFS call and expects the connection to end without
// any reply, because the server dies first. c.xid stays the sent xid.
func (c *client) sendNoReply(proc uint32, args []byte) {
	c.t.Helper()
	_ = c.conn.SetDeadline(time.Now().Add(60 * time.Second))
	if err := writeRecord(c.conn, c.encodeCall(proc, args)); err != nil {
		c.t.Fatal(err)
	}
	if msg, err := readRecord(c.conn); err == nil {
		c.t.Fatal("server replied although it was killed before the reply", len(msg))
	} else if isTimeout(err) {
		c.t.Fatal("server neither replied nor died")
	}
}

// reopen serves dir in process after the child died.
func reopen(t *testing.T, dir string) *rig {
	t.Helper()
	r := &rig{t: t, dir: dir, limits: nfsdev.DefaultLimits()}
	r.start()
	t.Cleanup(r.stop)
	return r
}

func initCrashVolume(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vol")
	if err := nfsdev.Init(context.Background(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readAll(t *testing.T, c *client, fh []byte, io int) []byte {
	t.Helper()
	var back []byte
	for off := 0; ; {
		st, data, eof := c.read(fh, uint64(off), uint32(io))
		if st != nfs3OK {
			t.Fatal("READ", st)
		}
		back = append(back, data...)
		off += len(data)
		if eof {
			return back
		}
	}
}

func writeArgs(fh []byte, off uint64, data []byte) []byte {
	e := fhArgs(fh)
	e.uint64(off)
	e.uint32(uint32(len(data)))
	e.uint32(0) // UNSTABLE: still answered FILE_SYNC
	e.opaque(data)
	return e.b
}

// TestCrashBetweenWriteCommitAndReply: kill -9 after the WRITE's commit and
// before its reply. The bytes survive, and the client's retransmission of
// the same call to the restarted server succeeds.
func TestCrashBetweenWriteCommitAndReply(t *testing.T) {
	dir := initCrashVolume(t)
	cmd, addr := crashChild(t, dir, "write")
	c := dialAddr(t, addr)
	root := c.mnt("/")
	st, fh := c.create(root, "f", createGuarded, 0o644)
	if st != nfs3OK {
		t.Fatal(st)
	}
	payload := bytes.Repeat([]byte("crash-between-commit-and-reply "), 1000)
	c.sendNoReply(procWrite, writeArgs(fh, 0, payload))
	mustDieKilled(t, cmd)

	r := reopen(t, dir)
	c2 := r.dial()
	c2.mnt("/")
	if got := readAll(t, c2, fh, r.vol.Info.IOBytes); !bytes.Equal(got, payload) {
		t.Fatal("committed but unanswered WRITE lost across kill -9", len(got))
	}
	c2.xid = c.xid - 1 // retransmission: same xid, same call
	st, n, committed, _ := c2.write(fh, 0, payload, 0)
	if st != nfs3OK || int(n) != len(payload) || committed != stableFileSync {
		t.Fatal("retransmitted WRITE", st, n, committed)
	}
	if got := readAll(t, c2, fh, r.vol.Info.IOBytes); !bytes.Equal(got, payload) {
		t.Fatal("data after the retransmission")
	}
}

// TestCrashBetweenExclusiveCreateCommitAndReply: kill -9 after an EXCLUSIVE
// CREATE's commit and before its reply. The file and its verifier survive,
// so the retransmission gets the same file instead of EXIST.
func TestCrashBetweenExclusiveCreateCommitAndReply(t *testing.T) {
	dir := initCrashVolume(t)
	cmd, addr := crashChild(t, dir, "create")
	c := dialAddr(t, addr)
	root := c.mnt("/")
	v := [8]byte{9, 8, 7, 6, 5, 4, 3, 2}
	e := fhArgs(root)
	e.opaque([]byte("x"))
	e.uint32(createExclusive)
	e.fixed(v[:])
	c.sendNoReply(procCreate, e.b)
	mustDieKilled(t, cmd)

	r := reopen(t, dir)
	c2 := r.dial()
	c2.mnt("/")
	st, fh := c2.lookup(root, "x")
	if st != nfs3OK {
		t.Fatal("committed but unanswered CREATE lost across kill -9", st)
	}
	c2.xid = c.xid - 1
	if st, again, _ := c2.createExclusive(root, "x", v); st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("retransmitted EXCLUSIVE CREATE after kill -9", st)
	}
	other := v
	other[0] ^= 1
	if st, _, _ := c2.createExclusive(root, "x", other); st != nfs3ErrExist {
		t.Fatal("another verifier after kill -9", st)
	}
}

// TestCrashAfterFileSyncReply: data answered FILE_SYNC survives kill -9
// of the server (gate G3, in process).
func TestCrashAfterFileSyncReply(t *testing.T) {
	dir := initCrashVolume(t)
	cmd, addr := crashChild(t, dir, "none")
	c := dialAddr(t, addr)
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	payload := bytes.Repeat([]byte{0xa5, 0x5a, 0x00, 0xff}, 30000)
	for off := 0; off < len(payload); off += 65536 {
		end := min(off+65536, len(payload))
		if st, _, committed, _ := c.write(fh, uint64(off), payload[off:end], 0); st != nfs3OK || committed != stableFileSync {
			t.Fatal("WRITE", st, committed)
		}
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	mustDieKilled(t, cmd)
	r := reopen(t, dir)
	c2 := r.dial()
	c2.mnt("/")
	if got := readAll(t, c2, fh, r.vol.Info.IOBytes); !bytes.Equal(got, payload) {
		t.Fatal("FILE_SYNC data lost across kill -9", len(got))
	}
}
