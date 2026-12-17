package nfsfront

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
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
