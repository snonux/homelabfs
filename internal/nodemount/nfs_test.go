//go:build linux

package nodemount

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestRealNFSMount runs the library against the kernel's NFS client and
// hfs-nfs1-dev. It needs root and is off unless asked for:
//
//	sudo HFS_NODEMOUNT_NFS=1 [HFS_NFS1_BIN=/path/hfs-nfs1-dev] go test -run '^TestRealNFSMount$' -v ./internal/nodemount
//
// It follows the rules of tools/lab/nfs-guard.sh: a private mount namespace, a
// run directory under /var/tmp, a soft mount, and a watchdog that stops the
// test's own server when nothing progresses, so that a blocked call ends with
// an error. HFS_NODEMOUNT_HARD=1 mounts with the library's real, hard options;
// a stopped server does not end those, so it is only for a disposable VM.
func TestRealNFSMount(t *testing.T) {
	const inside = "HFS_NODEMOUNT_INSIDE"
	if os.Getenv("HFS_NODEMOUNT_NFS") != "1" {
		t.Skip("set HFS_NODEMOUNT_NFS=1 (root, NFS client)")
	}
	if os.Geteuid() != 0 {
		t.Fatal("needs root")
	}
	if os.Getenv(inside) == "" {
		bin := os.Getenv("HFS_NFS1_BIN")
		if bin == "" {
			bin = filepath.Join(t.TempDir(), "hfs-nfs1-dev")
			if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/hfs-nfs1-dev").CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		}
		c := exec.Command("unshare", "--mount", "--propagation", "private", os.Args[0], "-test.run=^TestRealNFSMount$", "-test.v", "-test.timeout=5m")
		c.Env = append(os.Environ(), inside+"=1", "HFS_NFS1_BIN="+bin)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	newNFSRun(t).run()
}

// hostExport is the test's stand-in for the host API.
type hostExport struct{ state atomic.Pointer[ExportState] }

func (h *hostExport) ExportState(context.Context, Identity) (ExportState, error) {
	return *h.state.Load(), nil
}

type nfsRun struct {
	t        *testing.T
	dir      string
	port     int
	server   *exec.Cmd
	lives    int
	export   hostExport
	m        *Manager
	progress chan string
}

func newNFSRun(t *testing.T) *nfsRun {
	dir, err := os.MkdirTemp("/var/tmp", "hfs-nodemount-")
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &nfsRun{t: t, dir: dir, port: l.Addr().(*net.TCPAddr).Port, progress: make(chan string)}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(os.Getenv("HFS_NFS1_BIN"), "init", "--dir", r.path("volume")).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.Mkdir(r.path("state"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.serve(StopUnknown)
	go r.watchdog()
	t.Cleanup(func() {
		_ = r.server.Process.Kill()
		if t.Failed() {
			t.Logf("run directory %s is preserved", dir)
			return
		}
		// Only when nothing is mounted below it.
		if entries, err := readMounts("/proc/self/mountinfo"); err == nil {
			for _, e := range entries {
				if strings.HasPrefix(e.Target, dir) {
					t.Errorf("%s is still mounted; run directory preserved", e.Target)
					return
				}
			}
			_ = os.RemoveAll(dir)
		}
	})
	return r
}

func (r *nfsRun) path(name string) string { return filepath.Join(r.dir, name) }

// serve starts the server on the same volume and port with a new authority.
func (r *nfsRun) serve(stop StopKind) {
	r.t.Helper()
	r.lives++
	c := exec.Command(os.Getenv("HFS_NFS1_BIN"), "serve", "--dir", r.path("volume"), "--listen", "127.0.0.1:"+strconv.Itoa(r.port), "--disposable-validation")
	c.Stderr = os.Stderr
	out, err := c.StdoutPipe()
	if err != nil {
		r.t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		r.t.Fatal(err)
	}
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		r.t.Fatalf("server is not ready: %v", err)
	}
	r.server = c
	r.export.state.Store(&ExportState{Answer: AnswerServing, Authority: "life" + strconv.Itoa(r.lives) + "/1", Stop: stop})
}

func (r *nfsRun) restartServer() {
	r.t.Helper()
	if err := r.server.Process.Kill(); err != nil {
		r.t.Fatal(err)
	}
	_ = r.server.Wait()
	r.serve(StopKilled)
}

// watchdog stops the server after 60 s without a finished step.
func (r *nfsRun) watchdog() {
	last := "start"
	for {
		select {
		case last = <-r.progress:
		case <-time.After(60 * time.Second):
			r.t.Errorf("WATCHDOG: nothing since %q; stopping the server", last)
			for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGCONT, 0, syscall.SIGQUIT, 0, syscall.SIGKILL} {
				if s == 0 {
					time.Sleep(10 * time.Second)
					continue
				}
				_ = r.server.Process.Signal(s)
			}
		}
	}
}

func (r *nfsRun) step(format string, args ...any) {
	r.t.Helper()
	r.t.Logf("PASS "+format, args...)
	r.progress <- format
}

// open opens the Manager; a second call is a driver restart.
func (r *nfsRun) open() {
	r.t.Helper()
	if r.m != nil {
		if err := r.m.Close(); err != nil {
			r.t.Fatal(err)
		}
	}
	sys := hostSystem()
	sys.placement = func() error { return nil } // the private namespace is the point here
	m, err := open(Config{StateDir: r.path("state"), Server: netip.MustParseAddr("127.0.0.1"), Export: &r.export,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, sys, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	if os.Getenv("HFS_NODEMOUNT_HARD") != "1" {
		m.opts = []string{"vers=3", "proto=tcp", "mountproto=tcp", "nolock", "soft", "timeo=30", "retrans=2", "actimeo=1", "lookupcache=positive"}
	}
	r.m = m
}

func (r *nfsRun) request(s, inode uint64) StageRequest {
	return StageRequest{ID: stageID(s), Target: r.path("stage"), Port: uint16(r.port), FileID: inode}
}

func (r *nfsRun) stage(s, inode uint64) {
	r.t.Helper()
	if _, err := r.m.Stage(r.t.Context(), r.request(s, inode)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *nfsRun) unmount(timeout time.Duration, s uint64) (Record, error) {
	ctx, cancel := context.WithTimeout(r.t.Context(), timeout)
	defer cancel()
	return r.m.Unmount(ctx, r.path("stage"), stageID(s))
}

// rootInode asks the kernel through a mount of the test's own, because the
// front end does not report its fileid yet.
func (r *nfsRun) rootInode() uint64 {
	r.t.Helper()
	probe := r.path("probe")
	if err := os.Mkdir(probe, 0o700); err != nil {
		r.t.Fatal(err)
	}
	p := strconv.Itoa(r.port)
	if out, err := exec.Command("mount", "-t", "nfs", "-o", "vers=3,proto=tcp,port="+p+",mountport="+p+",mountproto=tcp,nolock,soft,timeo=30,retrans=2", "127.0.0.1:/", probe).CombinedOutput(); err != nil {
		r.t.Fatalf("%v\n%s", err, out)
	}
	_, inode, err := statPath(probe)
	if err != nil {
		r.t.Fatal(err)
	}
	if out, err := exec.Command("umount", probe).CombinedOutput(); err != nil {
		r.t.Fatalf("%v\n%s", err, out)
	}
	return inode
}

func (r *nfsRun) run() {
	t := r.t
	inode := r.rootInode()
	r.open()
	_, err := r.m.Stage(t.Context(), r.request(1, inode+1))
	wantReason(t, err, CodeRefused, "identity-mismatch")
	if here, err := r.m.one(r.path("stage")); here != nil || err != nil {
		t.Fatalf("%v, %v", here, err)
	}
	r.step("a wrong root inode is refused and unmounted")

	r.stage(1, inode)
	file, data := r.path("stage/data"), bytes.Repeat([]byte("nodemount"), 1000)
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	r.step("staged, verified, written")

	_, err = r.unmount(time.Minute, 1)
	wantReason(t, err, CodeInternal, "umount-busy")
	if rec, _ := r.m.Lookup(r.path("stage")); rec.Waits[len(rec.Waits)-1].Attempts != 1 {
		t.Fatalf("%+v", rec)
	}
	r.step("busy without a server restart: one attempt")

	r.restartServer()
	r.open()
	time.AfterFunc(3*time.Second, func() { _ = f.Close() })
	rec, err := r.unmount(time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	w := rec.Waits[len(rec.Waits)-1]
	if !w.Window || w.Attempts < 3 || w.Done < 2*time.Second || w.Done > window {
		t.Fatalf("wait %+v", w)
	}
	r.step("busy after a server kill and a driver restart: %d attempts, %.1f s", w.Attempts, w.Done.Seconds())

	r.stage(2, inode)
	r.publish(file, data)
	r.otherNamespace()
	r.silentServer(inode)
}

func (r *nfsRun) publish(file string, data []byte) {
	t := r.t
	q := PublishRequest{ID: podID(2, 1), Staged: r.path("stage"), Target: r.path("pod"), ReadOnly: true}
	if _, err := r.m.Publish(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(q.Target, filepath.Base(file))); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	if err := os.WriteFile(filepath.Join(q.Target, "x"), nil, 0o600); err == nil {
		t.Fatal("wrote through a read-only publication")
	}
	if _, err := r.m.Unmount(t.Context(), q.Target, q.ID); err != nil {
		t.Fatal(err)
	}
	r.step("published read-only, data survived the kill, unpublished")
}

// otherNamespace copies the mount into another mount namespace.
func (r *nfsRun) otherNamespace() {
	t := r.t
	holder := exec.Command("unshare", "--mount", "--propagation", "private", "sh", "-c", "echo; exec sleep 300")
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	_, err = r.unmount(time.Minute, 2)
	wantReason(t, err, CodeUnavailable, "mounted-elsewhere")
	// The test's own process; the library would never do this.
	_ = holder.Process.Kill()
	_ = holder.Wait()
	for i := 0; ; i++ { // the namespace is torn down a moment after the process
		if _, err = r.unmount(time.Minute, 2); err == nil {
			break
		}
		if i == 50 {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	r.step("a copy in another mount namespace blocks success")
}

// silentServer blocks a real mount, which a second driver joins, and shows that
// a umount can return before the last pages are written.
func (r *nfsRun) silentServer(inode uint64) {
	t := r.t
	signal := func(s syscall.Signal) {
		t.Helper()
		if err := r.server.Process.Signal(s); err != nil {
			t.Fatal(err)
		}
	}
	signal(syscall.SIGSTOP)
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := r.m.Stage(ctx, r.request(3, inode))
		cancel()
		wantReason(t, err, CodeDeadline, "mount-running")
		r.open()
	}
	signal(syscall.SIGCONT)
	r.stage(3, inode)
	if rec, _ := r.m.Lookup(r.path("stage")); rec.Mounts != 1 {
		t.Fatalf("%+v", rec)
	}
	r.step("a blocked mount is joined across two driver restarts: one child")

	// Pages dirtied through a mapping outlive the last close.
	f, err := os.OpenFile(r.path("stage/data"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := syscall.Mmap(int(f.Fd()), 0, 4096, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		t.Fatal(err)
	}
	before := mapped[0]
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	signal(syscall.SIGSTOP)
	mapped[0] = before + 1
	if err := syscall.Munmap(mapped); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err = r.unmount(time.Second, 3)
		wantReason(t, err, CodeUnavailable, "superblock-alive")
		r.open()
	}
	signal(syscall.SIGCONT)
	// The kernel may leave the page to its periodic writeback (30 s old, looked
	// for every 5 s, by default), which is longer than one call waits. Until
	// then every call must say so; kubelet repeats it the same way.
	resumed := time.Now()
	rec, err := r.unmount(time.Minute, 3)
	for err != nil && time.Since(resumed) < 50*time.Second {
		wantReason(t, err, CodeUnavailable, "superblock-alive")
		rec, err = r.unmount(time.Minute, 3)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the late page was written within %.1f s", time.Since(resumed).Seconds())
	if w := rec.Waits[len(rec.Waits)-1]; w.Attempts != 1 || w.UpperBound || w.Gone <= w.Done {
		t.Fatalf("wait %+v", w)
	}
	r.stage(4, inode)
	if raw, err := os.ReadFile(r.path("stage/data")); err != nil || raw[0] != before+1 {
		t.Fatalf("the late page is lost: %v", err)
	}
	if _, err := r.unmount(time.Minute, 4); err != nil {
		t.Fatal(err)
	}
	r.step("a page written after the umount returned: success only then")
}
