package nfsfront

import (
	"bytes"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// sameXID makes c's next call reuse the xid of other's last call, as a
// kernel client does when it retransmits after a reconnect.
func (c *client) sameXID(other *client) { c.xid = other.xid - 1 }

// TestDuplicateRequestCache: a non-idempotent call retransmitted with the
// same xid, also on a new connection, gets the first reply instead of a
// second execution.
func TestDuplicateRequestCache(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "f", createGuarded, 0o644)
	if st != nfs3OK {
		t.Fatal(st)
	}
	g.reset()
	again := r.dial()
	again.sameXID(c)
	if st, got := again.create(root, "f", createGuarded, 0o644); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("retransmitted GUARDED CREATE must get the cached reply", st)
	}
	if ops := g.ops(); len(ops) != 0 {
		t.Fatal("a duplicate reached the service", ops)
	}
	// Negative: a new xid is a new call.
	if st, _ := c.create(root, "f", createGuarded, 0o644); st != nfs3ErrExist {
		t.Fatal("new GUARDED CREATE of an existing name", st)
	}
	// Negative: the same xid with other arguments is not a duplicate.
	other := r.dial()
	other.sameXID(c)
	if st, _ := other.create(root, "g", createGuarded, 0o644); st != nfs3OK {
		t.Fatal("same xid, other arguments", st)
	}
	// Negative: another user with the same xid and arguments is not one either.
	stranger := r.dial()
	stranger.cred = fsapi.Cred{UID: c.cred.UID + 1000, GID: c.cred.GID + 1000}
	stranger.sameXID(other)
	// It runs: "g" exists and the root is not the stranger's, so not NFS3_OK.
	if st, _ := stranger.create(root, "g", createGuarded, 0o644); st == nfs3OK {
		t.Fatal("same xid and arguments, other credentials: answered from the cache")
	}
}

// TestDuplicateCacheSkipsIdempotentCalls: GETATTR with a repeated xid runs
// again; only non-idempotent procedures are cached.
func TestDuplicateCacheSkipsIdempotentCalls(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	c.nfs(procGetattr, fhArgs(root).b)
	g.reset()
	idem := r.dial()
	idem.sameXID(c)
	idem.nfs(procGetattr, fhArgs(root).b)
	if ops := g.ops(); len(ops) == 0 {
		t.Fatal("GETATTR was answered from the cache")
	}
}

// TestDuplicateWaitsForCallInProgress: a retransmission that arrives while
// the first execution is still running waits for its reply; the service
// runs the call once.
func TestDuplicateWaitsForCallInProgress(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	g.mu.Lock()
	g.holdOn, g.hold, g.held = fsapi.DirectoryDurability, make(chan struct{}), make(chan struct{}, 1)
	g.mu.Unlock()
	g.reset()
	first := make(chan []byte, 1)
	dup := r.dial()
	dup.sameXID(c)
	dup.xid++ // the xid c's next call uses; set before c runs concurrently
	go func() { _, fh := c.create(root, "f", createGuarded, 0o644); first <- fh }()
	<-g.held
	second := make(chan []byte, 1)
	go func() { _, fh := dup.create(root, "f", createGuarded, 0o644); second <- fh }()
	select {
	case <-second:
		t.Fatal("duplicate answered while the first call is still running")
	case <-time.After(200 * time.Millisecond):
	}
	g.release()
	a, b := <-first, <-second
	if a == nil || !bytes.Equal(a, b) {
		t.Fatal("duplicate reply differs")
	}
	creates := 0
	for _, op := range g.ops() {
		if op == fsapi.Create {
			creates++
		}
	}
	if creates != 1 {
		t.Fatal("service ran the call", creates, "times")
	}
}

// TestDuplicateCacheIsBounded: the cache holds at most its configured
// number of replies; the oldest is dropped first.
func TestDuplicateCacheIsBounded(t *testing.T) {
	d := newDRC(2)
	key := func(x uint32) drcKey { return drcKey{xid: x} }
	for x := uint32(1); x <= 3; x++ {
		e, dup := d.begin(key(x))
		if dup {
			t.Fatal("fresh key reported as duplicate", x)
		}
		d.finish(e, []byte{byte(x)})
	}
	if d.len() != 2 {
		t.Fatal("entries", d.len())
	}
	if _, dup := d.begin(key(1)); dup {
		t.Fatal("the oldest entry must have been dropped")
	}
	if e, dup := d.begin(key(3)); !dup || !bytes.Equal(e.wait(nil), []byte{3}) {
		t.Fatal("newest entry lost")
	}
	if newDRC(0) != nil {
		t.Fatal("a zero bound disables the cache")
	}
}
