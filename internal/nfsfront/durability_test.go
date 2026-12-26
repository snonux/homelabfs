package nfsfront

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// recorder wraps the real filesystem and records every dispatched command.
// It can hold Sync dispatches of one durability and make them fail (all, or
// only the Sync of one object), fail the next failN commands of one
// operation with failErr, and change the attributes of Create results.
type recorder struct {
	inner      fsapi.Filesystem
	mu         sync.Mutex
	cmds       []fsapi.Command
	holdOn     fsapi.DurabilityRequest
	hold       chan struct{}
	held       chan struct{}
	failSync   bool
	failSyncOn fsapi.ObjectID
	failOp     fsapi.Operation
	failErr    fsapi.Errno
	failN      int
	created    func(*fsapi.Attr) *fsapi.Attr
}

func (g *recorder) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	g.mu.Lock()
	hold, fail, strip := g.hold, g.failSync || (g.failSyncOn.Valid() && c.Object == g.failSyncOn), g.created
	g.cmds = append(g.cmds, c)
	injected := g.failN > 0 && c.Operation == g.failOp
	if injected {
		g.failN--
	}
	g.mu.Unlock()
	if injected {
		return g.failErr
	}
	if c.Operation == fsapi.Sync {
		if hold != nil && c.Durability == g.holdOn {
			g.held <- struct{}{}
			<-hold
		}
		if fail {
			return fsapi.IO
		}
	}
	if strip != nil && c.Operation == fsapi.Create {
		inner := fsapi.NewRequest(r.Credentials())
		if err := g.inner.Dispatch(ctx, inner, c); err != nil {
			return err
		}
		res, err := inner.Completion().Wait(ctx)
		if err != nil {
			return err
		}
		res.Attr = strip(res.Attr)
		return r.Completion().Complete(res)
	}
	return g.inner.Dispatch(ctx, r, c)
}

// release lets a held Sync through; tests register it as a cleanup so a
// failing test does not leave the server waiting forever.
func (g *recorder) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hold != nil {
		close(g.hold)
		g.hold = nil
	}
}

func (g *recorder) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cmds = nil
}

func (g *recorder) ops() []fsapi.Operation {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []fsapi.Operation
	for _, c := range g.cmds {
		out = append(out, c.Operation)
	}
	return out
}

// changes is ops without Getattr. NFS4's STALE pre-check (task 755,
// lifetime.go) reads the handle's attributes before a gated call runs; that
// read changes nothing, so ordering claims about changes and commits ignore
// it. The duplicate cache tests keep ops, where any call counts.
func (g *recorder) changes() []fsapi.Operation {
	var out []fsapi.Operation
	for _, op := range g.ops() {
		if op != fsapi.Getattr {
			out = append(out, op)
		}
	}
	return out
}

func (g *recorder) syncs() []fsapi.Command {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []fsapi.Command
	for _, c := range g.cmds {
		if c.Operation == fsapi.Sync {
			out = append(out, c)
		}
	}
	return out
}

func newRecorderRig(t *testing.T) (*rig, *recorder) {
	g := &recorder{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	t.Cleanup(g.release)
	return r, g
}

// TestCreateAnsweredOnlyAfterDirectoryCommit: fsapi makes directory
// durability explicit, so a CREATE reply waits for a DirectoryDurability
// Sync of the parent. A failed Sync is never answered NFS3_OK.
func TestCreateAnsweredOnlyAfterDirectoryCommit(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	g.mu.Lock()
	g.holdOn, g.hold, g.held = fsapi.DirectoryDurability, make(chan struct{}), make(chan struct{}, 1)
	g.mu.Unlock()
	g.reset()
	got := make(chan uint32, 1)
	go func() {
		st, _ := c.create(root, "f", createGuarded, 0o644)
		got <- st
	}()
	select {
	case <-g.held:
	case st := <-got:
		t.Fatal("CREATE answered without a directory commit", st)
	case <-time.After(10 * time.Second):
		t.Fatal("CREATE never reached its directory commit")
	}
	if ops := g.changes(); !slices.Equal(ops, []fsapi.Operation{fsapi.Create, fsapi.Sync}) {
		t.Fatal("operations before the reply", ops)
	}
	if s := g.syncs(); s[0].Object != r.vol.Info.Root {
		t.Fatal("the Sync must cover the parent directory", s[0].Object)
	}
	select {
	case st := <-got:
		t.Fatal("CREATE answered before its commit", st)
	case <-time.After(200 * time.Millisecond):
	}
	g.release()
	if st := <-got; st != nfs3OK {
		t.Fatal("CREATE after commit", st)
	}
	// Negative: a failed directory commit is reported, never NFS3_OK.
	g.mu.Lock()
	g.failSync = true
	g.mu.Unlock()
	if st, _ := c.create(root, "g", createGuarded, 0o644); st != nfs3ErrIO {
		t.Fatal("CREATE with a failed commit", st)
	}
	if st, _ := c.create(root, "h", createExclusive, 0); st != nfs3ErrIO {
		t.Fatal("EXCLUSIVE CREATE with a failed commit", st)
	}
}

// TestExclusiveCreateVerifierIsDurable: an EXCLUSIVE CREATE keeps its
// verifier in the new file's metadata. A retransmission with the same
// verifier, also after a server restart, is answered with the same file;
// another verifier gets EXIST.
func TestExclusiveCreateVerifierIsDurable(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	v := [8]byte{0xde, 0xad, 0xbe, 0xef, 1, 2, 3, 4}
	g.reset()
	st, fh, _ := c.createExclusive(root, "x", v)
	if st != nfs3OK {
		t.Fatal("EXCLUSIVE CREATE", st)
	}
	if ops := g.changes(); !slices.Equal(ops[:3], []fsapi.Operation{fsapi.Create, fsapi.Sync, fsapi.Sync}) {
		t.Fatal("the verifier must come with the Create, and nothing between it and the commits", ops)
	}
	// The verifier is file metadata: a FileDurability Sync of the new file
	// (fsapi contract), then the DirectoryDurability Sync of the parent.
	s := g.syncs()
	if len(s) != 2 || s[0].Durability != fsapi.FileDurability || s[0].Object == r.vol.Info.Root ||
		s[1].Durability != fsapi.DirectoryDurability || s[1].Object != r.vol.Info.Root {
		t.Fatal("EXCLUSIVE CREATE commits", s)
	}
	if st, again, _ := c.createExclusive(root, "x", v); st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("retransmitted EXCLUSIVE CREATE", st)
	}
	other := v
	other[7] ^= 1
	if st, _, _ := c.createExclusive(root, "x", other); st != nfs3ErrExist {
		t.Fatal("EXCLUSIVE CREATE with another verifier", st)
	}
	if st, _ := c.create(root, "x", createGuarded, 0o644); st != nfs3ErrExist {
		t.Fatal("GUARDED CREATE over an exclusive file", st)
	}
	// A plain file of the same name never matches a verifier.
	if st, _ := c.create(root, "plain", createGuarded, 0o644); st != nfs3OK {
		t.Fatal(st)
	}
	if st, _, _ := c.createExclusive(root, "plain", [8]byte{}); st != nfs3ErrExist {
		t.Fatal("EXCLUSIVE CREATE over a plain file", st)
	}

	r.restart()
	c = r.dial()
	c.mnt("/")
	if st, again, _ := c.createExclusive(root, "x", v); st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("EXCLUSIVE CREATE retransmitted after a restart", st)
	}
	if st, _, _ := c.createExclusive(root, "x", other); st != nfs3ErrExist {
		t.Fatal("EXCLUSIVE CREATE with another verifier after a restart", st)
	}
}

// TestCommitVerifierMatchesWriteAndChangesPerInstance pins the COMMIT
// verifier: equal to WRITE's within one server instance, different after a
// restart, and absent when the commit fails.
func TestCommitVerifierMatchesWriteAndChangesPerInstance(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	_, _, _, wv := c.write(fh, 0, []byte("abc"), 0)
	st, cv := c.commit(fh)
	if st != nfs3OK || cv != wv {
		t.Fatal("COMMIT verifier differs from WRITE's", st)
	}
	r.restart()
	c = r.dial()
	_, _, _, wv2 := c.write(fh, 0, []byte("abc"), 0)
	if _, cv2 := c.commit(fh); cv2 != wv2 || cv2 == cv {
		t.Fatal("verifier must change with the instance and match WRITE")
	}
	g.mu.Lock()
	g.failSync = true
	g.mu.Unlock()
	if st, _ := c.commit(fh); st != nfs3ErrIO {
		t.Fatal("COMMIT with a failed sync", st)
	}
}
