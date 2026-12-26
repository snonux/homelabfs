package nfsfront

import (
	"bytes"
	"context"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// stepMode is the child's mode "step:N" or, with the workspace kept and Trim on
// as the daemon may have them, "step:N:trim" (TestCrashChild): SIGKILL at step N of
// the EXCLUSIVE CREATE. A step is each command the server sends to the service
// from the Create on, and each change of a file of the journal or of the
// payload root. A frame that is written by half is another matter: no start takes it
// for a whole one (docs/NFS-guest-path.md, "Half a frame at the end of the journal").
const stepMode = "step:"

const stepTrim = ":trim"

type stepKill struct {
	on    atomic.Bool
	left  atomic.Int64
	inner fsapi.Filesystem
}

func (k *stepKill) step() {
	if k.on.Load() && k.left.Add(-1) == 0 {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
}

func (k *stepKill) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	if c.Operation == fsapi.Create {
		k.on.Store(true)
	}
	k.step()
	return k.inner.Dispatch(ctx, r, c)
}

// openStepping opens dir with k over its journal and its payload files.
func openStepping(dir, mode string) (*nfsdev.Volume, *stepKill, error) {
	number, trim := strings.CutSuffix(strings.TrimPrefix(mode, stepMode), stepTrim)
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil {
		return nil, nil, err
	}
	k := &stepKill{}
	k.left.Store(n)
	wrap := func(f storage.Filesystem) storage.Filesystem { return stepFS{f, k} }
	v, err := nfsdev.OpenGate(context.Background(), dir, nfsbudget.Default(), nfsdev.GateOptions{Source: wrap, Data: wrap, Trim: trim})
	if err == nil {
		k.inner = v.Service
	}
	return v, k, err
}

type stepFS struct {
	storage.Filesystem
	k *stepKill
}

func (s stepFS) HostPath() string {
	if h, ok := s.Filesystem.(interface{ HostPath() string }); ok {
		return h.HostPath()
	}
	return ""
}

func (s stepFS) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		s.k.step()
	}
	f, err := s.Filesystem.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return stepFile{f, s.k}, nil
}

func (s stepFS) Rename(ctx context.Context, from, to string) error {
	s.k.step()
	return s.Filesystem.Rename(ctx, from, to)
}

func (s stepFS) Unlink(ctx context.Context, name string) error {
	s.k.step()
	return s.Filesystem.Unlink(ctx, name)
}

func (s stepFS) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	s.k.step()
	return s.Filesystem.Mkdir(ctx, name, mode)
}

func (s stepFS) SyncDir(ctx context.Context, name string) error {
	s.k.step()
	return s.Filesystem.SyncDir(ctx, name)
}

type stepFile struct {
	vfs.File
	k *stepKill
}

func (f stepFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	f.k.step()
	return f.File.WriteAt(ctx, b, off)
}

func (f stepFile) Truncate(ctx context.Context, size int64) error {
	f.k.step()
	return f.File.Truncate(ctx, size)
}

func (f stepFile) Sync(ctx context.Context) error {
	f.k.step()
	return f.File.Sync(ctx)
}

func (f stepFile) DataSync(ctx context.Context) error {
	f.k.step()
	return f.File.DataSync(ctx)
}

// TestExclusiveCreateKilledAtEveryStep: kill -9 at every step between an
// EXCLUSIVE CREATE and its answer (task 8m5, condition K2). After each there is
// no file, or the file with its verifier; so the same call, sent again, gets
// its own file, and another verifier gets EXIST. The end is the first child
// that answers: it has no step left.
func TestExclusiveCreateKilledAtEveryStep(t *testing.T) {
	for _, suffix := range []string{"", stepTrim} {
		t.Run("workspace"+suffix, func(t *testing.T) { t.Parallel(); killAtEveryStep(t, suffix) })
	}
}

func killAtEveryStep(t *testing.T, suffix string) {
	absent, there := 0, 0
	for n := 1; ; n++ {
		dir := initCrashVolume(t)
		cmd, addr := crashChild(t, dir, stepMode+strconv.Itoa(n)+suffix)
		c := dialAddr(t, addr)
		root := c.mnt("/")
		if c.answersExclusive(root) {
			endChild(t, cmd)
			break
		}
		mustDieKilled(t, cmd)
		if oneAfterKill(t, dir, root, n, suffix != "") {
			there++
		} else {
			absent++
		}
	}
	t.Logf("killed at %d steps: %d times no file, %d times the file", absent+there, absent, there)
	if absent == 0 || there < 5 {
		t.Error("the kills did not come on both sides of the frame")
	}
}

// TestExclusiveCreateOverAFileMadeByHalf: a server before task 8m5 stored the
// verifier with a Setattr of its own, and a kill before it left the file without
// one. Such a file stays what it was: nobody's, so every verifier gets EXIST.
func TestExclusiveCreateOverAFileMadeByHalf(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	q := fsapi.NewRequest(c.cred)
	old := fsapi.Command{Operation: fsapi.Create, Mount: r.vol.Info.Volume, Parent: r.vol.Info.Root, Name: "x", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}}
	if err := r.vol.Service.Dispatch(t.Context(), q, old); err != nil {
		t.Fatal(err)
	}
	if res, err := q.Completion().Wait(t.Context()); err != nil || res.Code != fsapi.OK {
		t.Fatal(res.Code, err)
	}
	for _, again := range []string{"in the same run", "after a restart"} {
		if st, _, _ := c.createExclusive(root, "x", stepVerifier); st != nfs3ErrExist {
			t.Error(again, st)
		}
		r.restart()
		c = r.dial()
		c.mnt("/")
	}
}

var stepVerifier = [8]byte{9, 8, 7, 6, 5, 4, 3, 2}

// answersExclusive sends the CREATE and reports whether an answer came.
func (c *client) answersExclusive(root []byte) bool {
	c.t.Helper()
	e := fhArgs(root)
	e.opaque([]byte("x"))
	e.uint32(createExclusive)
	e.fixed(stepVerifier[:])
	_ = c.conn.SetDeadline(time.Now().Add(60 * time.Second))
	if err := writeRecord(c.conn, c.encodeCall(procCreate, e.b)); err != nil {
		c.t.Fatal(err)
	}
	_, err := readRecord(c.conn)
	if err != nil && isTimeout(err) {
		c.t.Fatal("server neither replied nor died")
	}
	return err == nil
}

func endChild(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	mustDieKilled(t, cmd)
}

// oneAfterKill opens dir after the kill at step n and sends the call again. It
// reports whether the file was there before that.
func oneAfterKill(t *testing.T, dir string, root []byte, n int, trim bool) bool {
	t.Helper()
	r := &rig{t: t, dir: dir, limits: nfsdev.DefaultLimits(), open: func(dir string) (*nfsdev.Volume, error) {
		return nfsdev.OpenGate(context.Background(), dir, nfsbudget.Default(), nfsdev.GateOptions{Trim: trim})
	}}
	r.start()
	defer r.stop()
	c := r.dial()
	defer func(conn net.Conn) { _ = conn.Close() }(c.conn)
	c.mnt("/")
	st, fh := c.lookup(root, "x")
	if st != nfs3OK && st != nfs3ErrNoEnt {
		t.Fatalf("step %d: LOOKUP %d", n, st)
	}
	again, own, _ := c.createExclusive(root, "x", stepVerifier)
	if again != nfs3OK {
		t.Errorf("step %d: the same call again got %d for its own file", n, again)
	} else if st == nfs3OK && !bytes.Equal(own, fh) {
		t.Errorf("step %d: the same call again made another file", n)
	}
	if got, _, _ := c.createExclusive(root, "x", [8]byte{1}); got != nfs3ErrExist {
		t.Errorf("step %d: another verifier got %d", n, got)
	}
	return st == nfs3OK
}
