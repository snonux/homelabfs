package daemoncli

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// Task 865 (NFS7 window plan §4-§5): a hard mount on rocky.lan retries a
// stopped server and every JUKEBOX answer without end. The watchdog
// therefore fails the server (SIGUSR1) instead of stopping it, and a hung
// daemon is replaced by nfs-serve --refuse-all; both answer every volume
// call NFS3ERR_IO so the hard mount gets an error reply.

// withNFSSignals replaces nfs-serve's signal source with a test channel.
func withNFSSignals(t *testing.T) chan os.Signal {
	t.Helper()
	sigs := make(chan os.Signal, 4)
	old := nfsServeSignals
	nfsServeSignals = func() (<-chan os.Signal, func()) { return sigs, func() {} }
	t.Cleanup(func() { nfsServeSignals = old })
	return sigs
}

// startNFSServeArgs is startNFSServe with extra nfs-serve flags.
func startNFSServeArgs(t *testing.T, file string, extra ...string) (map[string]any, func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, append([]string{"nfs-serve", "--config", file, "--disposable-validation"}, extra...), pw, io.Discard)
		_ = pw.CloseWithError(io.EOF)
		done <- err
	}()
	var ready map[string]any
	if err := json.NewDecoder(pr).Decode(&ready); err != nil {
		cancel()
		t.Fatal("no ready line:", err, <-done)
	}
	go func() { _, _ = io.Copy(io.Discard, pr) }()
	stopped := false
	var runErr error
	stop := func() error {
		if !stopped {
			stopped = true
			cancel()
			runErr = <-done
		}
		return runErr
	}
	t.Cleanup(func() { _ = stop() })
	return ready, stop
}

// retryingClient retries JUKEBOX and reconnects after a reset, as a Linux
// hard mount does; it fails the test if no other answer comes in time.
type retryingClient struct {
	t    *testing.T
	addr string
	c    *rpcClient
	// jukebox counts the JUKEBOX answers seen.
	jukebox int
}

func (r *retryingClient) status(proc uint32, args []byte, within time.Duration) uint32 {
	r.t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if r.c == nil {
			conn, err := net.DialTimeout("tcp", r.addr, time.Second)
			if err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			r.t.Cleanup(func() { _ = conn.Close() })
			_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
			r.c = &rpcClient{conn: conn, r: bufio.NewReader(conn), xid: 0x865000}
		}
		body, err := r.c.call(100003, 3, proc, args)
		if err != nil || len(body) < 4 {
			_ = r.c.conn.Close()
			r.c = nil
			continue
		}
		st := binary.BigEndian.Uint32(body)
		if st != nfs3StatusJukebox {
			return st
		}
		r.jukebox++
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("procedure %d: no answer but JUKEBOX or reset within %s (%d JUKEBOX): a hard mount would hang", proc, within, r.jukebox)
	return 0
}

// wellFormedIO asks well-formed reads and a CREATE on the root and
// requires NFS3ERR_IO: an admitted call parses its arguments, so these are
// what a kernel client would send.
func wellFormedIO(t *testing.T, r *retryingClient, root []byte) {
	t.Helper()
	u64 := func(b []byte, v uint64) []byte { return binary.BigEndian.AppendUint64(b, v) }
	h := opaque(nil, root)
	calls := map[uint32][]byte{
		1:  h,                                                               // GETATTR
		3:  opaque(slices.Clone(h), []byte("f")),                            // LOOKUP
		4:  be32(slices.Clone(h), 0x3f),                                     // ACCESS
		6:  be32(u64(slices.Clone(h), 0), 4096),                             // READ
		8:  be32(be32(opaque(slices.Clone(h), []byte("n")), 0), 0),          // CREATE UNCHECKED, no attributes
		16: be32(append(u64(slices.Clone(h), 0), make([]byte, 8)...), 4096), // READDIR
		18: h,                                                               // FSSTAT
		19: h,                                                               // FSINFO
		20: h,                                                               // PATHCONF
	}
	for proc, args := range calls {
		if proc == 8 {
			for range 5 { // the remaining sattr3 fields: none set
				args = be32(args, 0)
			}
		}
		if st := r.status(proc, args, 5*time.Second); st != nfs3StatusIO {
			t.Fatalf("procedure %d answered %d, want NFS3ERR_IO (%d)", proc, st, nfs3StatusIO)
		}
	}
}

// everyProcIO asks every NFSv3 volume procedure on handle and requires
// NFS3ERR_IO, retrying JUKEBOX like a kernel client.
func everyProcIO(t *testing.T, r *retryingClient, handle []byte) {
	t.Helper()
	for proc := uint32(1); proc <= 21; proc++ {
		if st := r.status(proc, opaque(nil, handle), 5*time.Second); st != nfs3StatusIO {
			t.Fatalf("procedure %d answered %d, want NFS3ERR_IO (%d)", proc, st, nfs3StatusIO)
		}
	}
}

// The ready line declares the hard-mount controls, so nfs7-serve.sh fail
// can refuse a lifetime that would die of SIGUSR1.
func TestNFSServeReadyDeclaresFailControls(t *testing.T) {
	withTestLoopback(t)
	withNFSSignals(t)
	_, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	ready, stop := startNFSServeArgs(t, file)
	if ready["fail_for_good"] != true || ready["refuse_all"] != false || ready["drill_hold"] != true {
		t.Fatalf("ready line %v", ready)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// The real signal source catches SIGUSR1 and SIGUSR2: Go's default action
// would end the process, and with it the server a hard mount needs.
func TestNFSServeSignalsCaught(t *testing.T) {
	sigs, stop := nfsServeSignals()
	defer stop()
	for _, s := range []syscall.Signal{syscall.SIGUSR1, syscall.SIGUSR2} {
		if err := syscall.Kill(os.Getpid(), s); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-sigs:
			if got != s {
				t.Fatalf("got %v, want %v", got, s)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%v not delivered", s)
		}
	}
}

// Fail drill (W6.2): SIGUSR1 blocks the volume for good; every volume
// procedure then answers NFS3ERR_IO with no JUKEBOX, the listener stays
// up, and the lifetime still stops cleanly.
func TestNFSServeFailForGood(t *testing.T) {
	withTestLoopback(t)
	sigs := withNFSSignals(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	_, stop := startNFSServeArgs(t, file)
	r := &retryingClient{t: t, addr: c.NFSListen}
	r.c = dialRPC(t, c.NFSListen)
	root := r.c.mountRoot(t)
	if st := r.status(18, opaque(nil, root), 5*time.Second); st != 0 {
		t.Fatal("FSSTAT before fail:", st)
	}
	sigs <- syscall.SIGUSR1
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) { // until the signal was handled
		s, err := admin.Call(t.Context(), socketPath(c), admin.Request{Version: 1, Operation: "status"})
		if err == nil && s.Status != nil && len(s.Status.Volumes) == 1 && s.Status.Volumes[0].State == "BLOCKED" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never blocked: %+v %v", s, err)
		}
	}
	wellFormedIO(t, r, root)
	if r.jukebox != 0 {
		t.Fatalf("%d JUKEBOX answers after fail", r.jukebox)
	}
	status, err := admin.Call(t.Context(), socketPath(c), admin.Request{Version: 1, Operation: "status"})
	if err != nil || status.Status == nil || len(status.Status.Volumes) != 1 || status.Status.Volumes[0].State != "BLOCKED" {
		t.Fatalf("status after fail: %+v %v", status, err)
	}
	if _, err := r.c.call(100003, 3, 0, nil); err != nil {
		t.Fatal("NULL after fail:", err)
	}
	go func() { _, _ = r.c.r.ReadByte(); _ = r.c.conn.Close() }()
	if err := stop(); err != nil {
		t.Fatal("stop after fail:", err)
	}
}

// JUKEBOX drill (W6.3): SIGUSR2 revokes the authority without stopping, so
// a retrying client sees only JUKEBOX and completes nothing; SIGUSR1 then
// makes the final refusal win over the not-serving answer and the client
// gets NFS3ERR_IO.
func TestNFSServeHoldThenFail(t *testing.T) {
	withTestLoopback(t)
	sigs := withNFSSignals(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	_, stop := startNFSServeArgs(t, file)
	r := &retryingClient{t: t, addr: c.NFSListen}
	r.c = dialRPC(t, c.NFSListen)
	root := r.c.mountRoot(t)
	if st := r.status(18, opaque(nil, root), 5*time.Second); st != 0 {
		t.Fatal("FSSTAT before hold:", st)
	}
	sigs <- syscall.SIGUSR2
	for deadline := time.Now().Add(5 * time.Second); readNFS(t, c).Serving; {
		if time.Now().After(deadline) {
			t.Fatal("hold did not revoke the authority")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Held: the client completes nothing within a second.
	func() {
		probe := &retryingClient{t: t, addr: c.NFSListen}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if probe.c == nil {
				probe.c = dialRPC(t, c.NFSListen)
			}
			body, err := probe.c.call(100003, 3, 18, opaque(nil, root))
			if err != nil {
				probe.c = nil
				continue
			}
			if st := binary.BigEndian.Uint32(body); st != nfs3StatusJukebox {
				t.Fatalf("held: FSSTAT answered %d, want JUKEBOX", st)
			}
		}
		_ = probe.c.conn.Close()
	}()
	if n := readNFS(t, c); n.Jukebox == 0 || n.Serving {
		t.Fatalf("held observation %+v", n)
	}
	sigs <- syscall.SIGUSR1
	r.c = nil
	everyProcIO(t, r, root)
	go func() { _, _ = r.c.r.ReadByte(); _ = r.c.conn.Close() }()
	if err := stop(); err != nil {
		t.Fatal("stop after hold and fail:", err)
	}
}

// Refuse-all drill (W6.4): nfs-serve --refuse-all opens no volume and no
// admin socket, answers NULL and MNT, and every volume procedure
// NFS3ERR_IO, so a hard mount gets an error from a server that replaced a
// hung daemon.
func TestNFSServeRefuseAll(t *testing.T) {
	withTestLoopback(t)
	sigs := withNFSSignals(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	workspaces := func() []os.DirEntry {
		entries, _ := os.ReadDir(filepath.Join(c.VolumeDir, "workspaces"))
		return entries
	}
	before := len(workspaces())
	ready, stop := startNFSServeArgs(t, file, "--refuse-all")
	if ready["refuse_all"] != true || ready["fail_for_good"] != true || ready["listen"] != c.NFSListen || ready["volume_id"] != c.VolumeID {
		t.Fatalf("ready line %v", ready)
	}
	if n := len(workspaces()); n != before {
		t.Fatalf("refuse-all opened the volume: workspaces %d -> %d", before, n)
	}
	if _, err := os.Lstat(socketPath(c)); !os.IsNotExist(err) {
		t.Fatalf("refuse-all made an admin socket: %v", err)
	}
	r := &retryingClient{t: t, addr: c.NFSListen}
	r.c = dialRPC(t, c.NFSListen)
	if _, err := r.c.call(100003, 3, 0, nil); err != nil {
		t.Fatal("NULL:", err)
	}
	root := r.c.mountRoot(t)
	everyProcIO(t, r, root)
	if r.jukebox != 0 {
		t.Fatalf("%d JUKEBOX answers under refuse-all", r.jukebox)
	}
	// A watchdog's fail on a refuse-all server changes nothing and does not
	// end it.
	sigs <- syscall.SIGUSR1
	sigs <- syscall.SIGUSR2
	everyProcIO(t, r, root)
	go func() { _, _ = r.c.r.ReadByte(); _ = r.c.conn.Close() }()
	if err := stop(); err != nil {
		t.Fatal("stop:", err)
	}
	if n := len(workspaces()); n != before {
		t.Fatalf("refuse-all left the volume touched: workspaces %d -> %d", before, n)
	}
}

// --refuse-all belongs to nfs-serve only, needs --disposable-validation and
// the NFS keys like any nfs-serve lifetime.
func TestNFSRefuseAllFlagScope(t *testing.T) {
	_, file := nfsFixture(t, validNFS)
	_, plainFile := nfsFixture(t, func(*Config) {})
	for _, args := range [][]string{
		{"serve", "--config", file, "--disposable-validation", "--self-client", "--refuse-all"},
		{"mount", "--config", file, "--disposable-validation", "--self-client", "--refuse-all"},
		{"status", "--config", file, "--refuse-all"},
		{"nfs-status", "--config", file, "--refuse-all"},
		{"inspect", "--config", file, "--refuse-all"},
		{"nfs-serve", "--config", file, "--refuse-all"},
	} {
		if err := Run(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "refuse-all") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	err := Run(t.Context(), []string{"nfs-serve", "--config", plainFile, "--disposable-validation", "--refuse-all"}, io.Discard, io.Discard)
	if err == nil || !errors.Is(err, errNFSKeysAbsent) {
		t.Fatalf("refuse-all without keys: %v", err)
	}
}
