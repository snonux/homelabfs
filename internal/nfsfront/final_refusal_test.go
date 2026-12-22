package nfsfront

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// Task 565 (from 065): a volume blocked for good answered every WRITE with
// NFS3ERR_JUKEBOX, so a Linux client (soft or hard) retried without end and
// every process touching the mount hung in state D. A refusal that cannot
// end by itself must answer a final error; JUKEBOX stays for states that end
// by themselves (authority handover, recovery, a cut not yet applied).

// retryLikeKernel repeats call while it answers JUKEBOX, as the Linux client
// does, and fails the test if no final answer comes within the bound.
func retryLikeKernel(t *testing.T, what string, call func() uint32) uint32 {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for n := 1; ; n++ {
		st := call()
		if st != nfs3ErrJukebox {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s still answers JUKEBOX after %d retries: a kernel client would hang in state D", what, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestBlockedVolumeWriteEndsWithError: through the real front end and the
// real service, a WRITE to a blocked volume ends with NFS3ERR_IO within a
// bounded time, and so does a read-only call.
func TestBlockedVolumeWriteEndsWithError(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "f", createUnchecked, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	r.vol.Service.BlockAdmission("task-565-test")
	got := retryLikeKernel(t, "WRITE to a blocked volume", func() uint32 {
		st, _, _, _ := c.write(fh, 0, []byte("x"), 2)
		return st
	})
	if got != nfs3ErrIO {
		t.Fatalf("WRITE to a blocked volume: %d, want NFS3ERR_IO", got)
	}
	got = retryLikeKernel(t, "LOOKUP on a blocked volume", func() uint32 {
		st, _ := c.lookup(root, "f")
		return st
	})
	if got != nfs3ErrIO {
		t.Fatalf("LOOKUP on a blocked volume: %d, want NFS3ERR_IO", got)
	}
}

// spaceBlocked reports a final refusal caused by exhausted space, as the
// service does after the progress or catalog-image allowance ran out.
type spaceBlocked struct {
	fsapi.Filesystem
	final bool
}

func (s spaceBlocked) FinalRefusal() (fsapi.Errno, bool) { return fsapi.NoSpace, s.final }

// TestSpaceBlockedVolumeAnswersNoSpaceForWrites: when space is the cause, a
// WRITE answers NFS3ERR_NOSPC and a read-only call NFS3ERR_IO.
func TestSpaceBlockedVolumeAnswersNoSpaceForWrites(t *testing.T) {
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { return spaceBlocked{Filesystem: fs, final: true} })
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "f", createUnchecked, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	r.vol.Service.BlockAdmission("task-565-test")
	if st, _, _, _ := c.write(fh, 0, []byte("x"), 2); st != nfs3ErrNoSpc {
		t.Fatalf("WRITE to a volume blocked by space: %d, want NFS3ERR_NOSPC", st)
	}
	if st, _ := c.lookup(root, "f"); st != nfs3ErrIO {
		t.Fatalf("LOOKUP on a volume blocked by space: %d, want NFS3ERR_IO", st)
	}
}

// TestTransientUnavailableStillAnswersJukebox (negative): Unavailable from a
// service that is not blocked for good still asks the client to retry.
func TestTransientUnavailableStillAnswersJukebox(t *testing.T) {
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { return spaceBlocked{Filesystem: fs, final: false} })
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "f", createUnchecked, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	// The real service is blocked, but the reporter says the refusal ends by
	// itself: the front end must trust the reporter and keep JUKEBOX.
	r.vol.Service.BlockAdmission("task-565-test")
	if st, _, _, _ := c.write(fh, 0, []byte("x"), 2); st != nfs3ErrJukebox {
		t.Fatalf("WRITE while the refusal is transient: %d, want NFS3ERR_JUKEBOX", st)
	}
}

// Task 865: a front end that is not serving (its authority revoked, as by
// nfs-serve's drill hold) answered JUKEBOX before the service was asked, so
// a volume failed for good still hung a hard mount. The final refusal wins:
// once the service reports it, every gated procedure answers NFS3ERR_IO,
// and still nothing reaches the service.
func TestNotServingFinalRefusalAnswersIO(t *testing.T) {
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := newAuthRig(t, auth, nil)
	root := r.dial().mnt("/")
	if err := auth.Revoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3ErrJukebox {
		t.Fatal("not serving and not blocked: GETATTR answered", st)
	}
	r.vol.Service.BlockAdmission("task-865-test")
	for proc := uint32(procGetattr); proc <= procCommit; proc++ {
		var d *decoder
		got := retryLikeKernel(t, "a gated call on a failed, not serving front end", func() uint32 {
			var st uint32
			st, d = c.nfs(proc, fhArgs(root).b)
			return st
		})
		if got != nfs3ErrIO {
			t.Fatalf("procedure %d on a failed, not serving front end: %d, want NFS3ERR_IO", proc, got)
		}
		for range failShape[proc] {
			if d.bool() {
				t.Fatal("failed: attributes in the reply", proc)
			}
		}
	}
	c.call(progNFS, procNull, nil, acceptSuccess)
	c.mnt("/")
}

// TestNotServingWrappedServiceAnswersIO (task 1b5): the not-serving answer
// takes the final refusal from Config.FinalRefusal, like every other place,
// so a wrapper around the service cannot turn it into endless JUKEBOX.
func TestNotServingWrappedServiceAnswersIO(t *testing.T) {
	r := newAuthRig(t, NewAuthority(), func(fs fsapi.Filesystem) fsapi.Filesystem {
		return &hiding{Filesystem: fs, svc: fs.(*fsservice.Service)}
	})
	c := r.dial()
	root := c.mnt("/")
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3ErrJukebox {
		t.Fatal("not serving and not blocked: GETATTR answered", st)
	}
	r.vol.Service.BlockAdmission("task-1b5-test")
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3ErrIO {
		t.Fatalf("GETATTR through a wrapper, blocked and not serving: %d, want NFS3ERR_IO", st)
	}
}

// TestNotServingTransientStillJukebox (negative): while not serving, a
// service whose refusal ends by itself keeps the JUKEBOX answer.
func TestNotServingTransientStillJukebox(t *testing.T) {
	auth := NewAuthority()
	r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { return spaceBlocked{Filesystem: fs, final: false} })
	r.vol.Service.BlockAdmission("task-865-test")
	c := r.dial()
	root := c.mnt("/")
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3ErrJukebox {
		t.Fatal("not serving, transient refusal: GETATTR answered", st)
	}
}
