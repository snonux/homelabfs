package nfsfront

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// Task 765, follow-ups of the 565 review: the final refusal reporter is an
// explicit Config field, so no wrapper around the service can drop it; the
// completion path, SETATTR size, COMMIT and the Quota cause are pinned; and
// NOSPC is answered only for the data a WRITE stores, never for COMMIT or a
// directory or metadata commit (RFC 1813 lists NOSPC for neither).

// hiding wraps the service like any adapter that embeds fsapi.Filesystem: it
// has no FinalRefusal method, so a type assertion on Config.Service finds
// none. When late is set, the next Getattr is admitted and then finished
// Unavailable after the volume was blocked, as fsservice run() does for a
// command queued behind the one that blocked the volume (review item 1).
type hiding struct {
	fsapi.Filesystem
	svc  *fsservice.Service
	mu   sync.Mutex
	late bool
}

func (h *hiding) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	h.mu.Lock()
	late := h.late && c.Operation == fsapi.Getattr
	if late {
		h.late = false
	}
	h.mu.Unlock()
	if !late {
		return h.Filesystem.Dispatch(ctx, r, c)
	}
	h.svc.BlockAdmission("task-765-late")
	return r.Completion().Complete(fsapi.Result{Code: fsapi.Unavailable})
}

func newHidingRig(t *testing.T) (*rig, *hiding) {
	h := &hiding{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem {
		h.Filesystem, h.svc = fs, fs.(*fsservice.Service)
		return h
	})
	return r, h
}

// TestWrappedServiceStillAnswersFinalError (review item 4): the front end
// gets the service through a wrapper that hides FinalRefusal; the explicit
// Config.FinalRefusal still turns the blocked volume's refusal final.
func TestWrappedServiceStillAnswersFinalError(t *testing.T) {
	r, _ := newHidingRig(t)
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "f", createUnchecked, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	r.vol.Service.BlockAdmission("task-765-test")
	if st, _, _, _ := c.write(fh, 0, []byte("x"), 2); st != nfs3ErrIO {
		t.Fatalf("WRITE through a wrapper to a blocked volume: %d, want NFS3ERR_IO (10008 is JUKEBOX forever)", st)
	}
}

// TestAdmittedCommandFinishedUnavailableAfterBlock (review item 1, mutant
// M10): a command admitted while serving and completed Unavailable after
// the volume was blocked answers the final error, not JUKEBOX.
func TestAdmittedCommandFinishedUnavailableAfterBlock(t *testing.T) {
	r, h := newHidingRig(t)
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "f", createUnchecked, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	h.mu.Lock()
	h.late = true
	h.mu.Unlock()
	if st, _ := c.getattr(fh); st != nfs3ErrIO {
		t.Fatalf("GETATTR completed Unavailable after the block: %d, want NFS3ERR_IO", st)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.late {
		t.Fatal("the late completion path was not taken")
	}
}

// refuser fails the chosen operations with Unavailable and reports a final
// refusal with the given cause, like a volume whose space ran out.
type refuser struct {
	fsapi.Filesystem
	mu    sync.Mutex
	ops   map[fsapi.Operation]bool
	cause fsapi.Errno
}

func (f *refuser) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	f.mu.Lock()
	refuse := f.ops[c.Operation]
	f.mu.Unlock()
	if refuse {
		return fsapi.Unavailable
	}
	return f.Filesystem.Dispatch(ctx, r, c)
}

func (f *refuser) FinalRefusal() (fsapi.Errno, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cause, f.cause != fsapi.OK
}

func (f *refuser) refuse(cause fsapi.Errno, ops ...fsapi.Operation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cause, f.ops = cause, map[fsapi.Operation]bool{}
	for _, op := range ops {
		f.ops[op] = true
	}
}

// TestSpaceBlockedSetattrSizeAndCommit (review items 2 and 3): on a volume
// blocked by space, SETATTR of the size (Truncate) answers NFS3ERR_NOSPC,
// also when quota is the cause; a WRITE whose Write or data Sync is refused
// answers NFS3ERR_NOSPC; COMMIT answers NFS3ERR_IO.
func TestSpaceBlockedSetattrSizeAndCommit(t *testing.T) {
	f := &refuser{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { f.Filesystem = fs; return f })
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "f", createUnchecked, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	for i, cause := range []fsapi.Errno{fsapi.NoSpace, fsapi.Quota} {
		f.refuse(fsapi.OK)
		name := string(rune('a' + i))
		if st, _ := c.create(root, name, createUnchecked, 0o644); st != nfs3OK {
			t.Fatal("CREATE", name, st)
		}
		f.refuse(cause, fsapi.Truncate)
		if st, _ := c.setattr(fh, sattr{size: u64(0)}, nil); st != nfs3ErrNoSpc {
			t.Fatalf("SETATTR size, cause %v: %d, want NFS3ERR_NOSPC", cause, st)
		}
		f.refuse(cause, fsapi.Write)
		if st, _, _, _ := c.write(fh, 0, []byte("x"), 2); st != nfs3ErrNoSpc {
			t.Fatalf("WRITE with Write refused, cause %v: %d, want NFS3ERR_NOSPC", cause, st)
		}
		f.refuse(cause, fsapi.Sync)
		if st, _, _, _ := c.write(fh, 0, []byte("x"), 2); st != nfs3ErrNoSpc {
			t.Fatalf("WRITE with its data Sync refused, cause %v: %d, want NFS3ERR_NOSPC", cause, st)
		}
		if st, _ := c.commit(fh); st != nfs3ErrIO {
			t.Fatalf("COMMIT, cause %v: %d, want NFS3ERR_IO", cause, st)
		}
		if st := c.dirop(procRemove, root, name); st != nfs3ErrIO {
			t.Fatalf("REMOVE whose directory commit is refused, cause %v: %d, want NFS3ERR_IO", cause, st)
		}
	}
	// Negative: a final refusal not caused by space answers IO for writes.
	f.refuse(fsapi.IO, fsapi.Truncate)
	if st, _ := c.setattr(fh, sattr{size: u64(0)}, nil); st != nfs3ErrIO {
		t.Fatalf("SETATTR size, cause IO: %d, want NFS3ERR_IO", st)
	}
}

// TestFinalStatusByCommand pins the choice of NOSPC per command (items 2
// and 3) without a client.
func TestFinalStatusByCommand(t *testing.T) {
	h := fsapi.OpenHandle(7)
	cases := []struct {
		name  string
		cause fsapi.Errno
		cmd   fsapi.Command
		want  fsapi.Errno
	}{
		{"open for writing", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Open, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly}}, fsapi.NoSpace},
		{"open read-only", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Open, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}, fsapi.IO},
		{"write", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Write, Handle: h}, fsapi.NoSpace},
		{"write, quota", fsapi.Quota, fsapi.Command{Operation: fsapi.Write, Handle: h}, fsapi.NoSpace},
		{"truncate", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Truncate}, fsapi.NoSpace},
		{"truncate, quota", fsapi.Quota, fsapi.Command{Operation: fsapi.Truncate}, fsapi.NoSpace},
		{"write's data sync", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Sync, Handle: h, Durability: fsapi.FileDurability}, fsapi.NoSpace},
		{"commit of a file", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Sync, Object: stubRoot, Durability: fsapi.FileDurability}, fsapi.IO},
		{"directory commit", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Sync, Object: stubRoot, Durability: fsapi.DirectoryDurability}, fsapi.IO},
		{"lookup", fsapi.NoSpace, fsapi.Command{Operation: fsapi.Lookup}, fsapi.IO},
		{"write, cause IO", fsapi.IO, fsapi.Command{Operation: fsapi.Write, Handle: h}, fsapi.IO},
	}
	for _, tc := range cases {
		s := &Server{c: Config{FinalRefusal: fixedRefusal{tc.cause, true}}}
		if got := s.final(tc.cmd, fsapi.Unavailable); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	s := &Server{c: Config{FinalRefusal: fixedRefusal{fsapi.NoSpace, false}}}
	if got := s.final(fsapi.Command{Operation: fsapi.Write}, fsapi.Unavailable); got != fsapi.Unavailable {
		t.Errorf("transient refusal: %v, want Unavailable (JUKEBOX)", got)
	}
}

type fixedRefusal struct {
	cause fsapi.Errno
	final bool
}

func (f fixedRefusal) FinalRefusal() (fsapi.Errno, bool) { return f.cause, f.final }

// TestNewRefusesWithoutFinalRefusal (review item 4, fail closed): outside
// tests, a front end without a final refusal reporter does not start, since
// it would answer JUKEBOX forever on a blocked volume.
func TestNewRefusesWithoutFinalRefusal(t *testing.T) {
	saved := finalRefusalOptional
	finalRefusalOptional = func() bool { return false }
	t.Cleanup(func() { finalRefusalOptional = saved })
	c := Config{Enabled: true, Service: stubFS{t}, Volume: stubVolume, Root: stubRoot, IOBytes: 65536, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}
	if _, err := New(c); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("New without FinalRefusal: %v, want Invalid", err)
	}
	c.FinalRefusal = fixedRefusal{}
	if _, err := New(c); err != nil {
		t.Fatalf("New with FinalRefusal: %v", err)
	}
}
