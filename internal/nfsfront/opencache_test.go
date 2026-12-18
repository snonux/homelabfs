package nfsfront

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task h55 (NFS12): the bounded open-handle cache (opencache.go).

func countOps(g *opHold, op fsapi.Operation) int {
	n := 0
	for _, c := range g.commands() {
		if c.Operation == op {
			n++
		}
	}
	return n
}

// otherUser is an AUTH_SYS identity that differs from the test process.
func otherUser() fsapi.Cred {
	uid := uint32(4242)
	if uint32(os.Geteuid()) == uid {
		uid++
	}
	return fsapi.Cred{UID: uid, GID: uid}
}

// cacheRig is a real volume behind an opHold recorder.
func cacheRig(t *testing.T) (*rig, *opHold) {
	t.Helper()
	g := &opHold{}
	return newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g }), g
}

func readOK(t *testing.T, c *client, fh []byte, what string) {
	t.Helper()
	if st, _, _ := c.read(fh, 0, 16); st != nfs3OK {
		t.Fatal(what, st)
	}
}

// Calls by one user reuse one service handle per access mode; Close (a
// restart) releases every cached handle.
func TestOpenCacheReusesHandleUntilClose(t *testing.T) {
	r, g := cacheRig(t)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	for i := range 3 {
		if st, _, _, _ := c.write(fh, uint64(i), []byte("x"), stableFileSync); st != nfs3OK {
			t.Fatal("WRITE", st)
		}
		readOK(t, c, fh, "READ")
	}
	if o, rel := countOps(g, fsapi.Open), countOps(g, fsapi.Release); o != 2 || rel != 1 {
		t.Fatalf("opens %d releases %d, want 2 opens (read, write) and only CREATE's release", o, rel)
	}
	if n := r.srv.CachedHandles(); n != 2 {
		t.Fatal("cached handles", n)
	}
	r.stop()
	if o, rel := countOps(g, fsapi.Open), countOps(g, fsapi.Release); rel != o+1 {
		t.Fatalf("after Close: opens %d releases %d", o, rel)
	}
}

// Mutant: a cached handle is reused by another user. The owner's handle of
// a 0600 file must not let another user read it.
func TestOpenCacheNotSharedBetweenUsers(t *testing.T) {
	r, g := cacheRig(t)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "private", createGuarded, 0o600)
	c.write(fh, 0, []byte("secret"), stableFileSync)
	readOK(t, c, fh, "owner READ")
	opens := countOps(g, fsapi.Open)
	other := r.dial()
	other.cred = otherUser()
	if st, data, _ := other.read(fh, 0, 16); st != nfs3ErrAcces || data != nil {
		t.Fatalf("other user read the owner's file through the cache: %d %q", st, data)
	}
	if countOps(g, fsapi.Open) != opens+1 {
		t.Fatal("other user's READ did not open for itself")
	}
	// The same uid with other groups is another identity too.
	grouped := r.dial()
	grouped.cred.Groups = []uint32{4242}
	readOK(t, grouped, fh, "owner with groups")
	if countOps(g, fsapi.Open) != opens+2 {
		t.Fatal("groups not part of the cache key")
	}
}

// A cached handle is checked again on reuse: after a chmod by any path
// the next call opens anew and is refused.
func TestOpenCacheRechecksPermissionOnReuse(t *testing.T) {
	r, g := cacheRig(t)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	other := r.dial()
	other.cred = otherUser()
	readOK(t, other, fh, "READ by other user")
	readOK(t, other, fh, "second READ by other user")
	if countOps(g, fsapi.Open) != 1 {
		t.Fatal("second READ did not reuse the handle")
	}
	mode := uint16(0o600)
	nfs4Direct(t, r, fsapi.Command{Operation: fsapi.Setattr, Object: handleID(t, r, fh), Attributes: fsapi.Attributes{Mode: &mode}})
	if st, data, _ := other.read(fh, 0, 16); st != nfs3ErrAcces || data != nil {
		t.Fatalf("READ after chmod 0600 through a cached handle: %d %q", st, data)
	}
	if n := r.srv.CachedHandles(); n != 0 {
		t.Fatal("handle opened under the old mode still cached", n)
	}
}

// Mutant: a cached handle survives an authority change. After Revoke and a
// new Grant the next call opens anew and the old handle is released.
func TestOpenCacheDroppedOnAuthorityChange(t *testing.T) {
	g := &opHold{}
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	readOK(t, c, fh, "READ epoch 1")
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := r.srv.CachedHandles(); n != 0 {
		t.Fatal("handle of a revoked epoch still usable", n)
	}
	if err := auth.Grant(2); err != nil {
		t.Fatal(err)
	}
	c = r.dial()
	readOK(t, c, fh, "READ epoch 2")
	if o, rel := countOps(g, fsapi.Open), countOps(g, fsapi.Release); o != 2 || rel != 2 {
		t.Fatalf("opens %d releases %d: epoch 1's handle reused or not released", o, rel)
	}
}

// Mutant: a cached handle keeps an unlinked file's budget after the drop.
// REMOVE over NFS frees the space at once although the file's read and
// write handles were cached (4 MiB dev budget, two 3 MiB files).
func TestOpenCacheFreesUnlinkedBudget(t *testing.T) {
	r, g := cacheRig(t)
	c := r.dial()
	root := c.mnt("/")
	st, fh := writeEnd(t, c, root, "a", 3<<20)
	if st != nfs3OK {
		t.Fatal("3 MiB file", st)
	}
	readOK(t, c, fh, "READ")
	if n := r.srv.CachedHandles(); n != 2 {
		t.Fatal("cached handles", n)
	}
	if st := c.dirop(procRemove, root, "a"); st != nfs3OK {
		t.Fatal("REMOVE", st)
	}
	if n := r.srv.CachedHandles(); n != 0 || countOps(g, fsapi.Open) != countOps(g, fsapi.Release)-1 {
		t.Fatal("handles of the unlinked file kept", n)
	}
	if st, _ := writeEnd(t, c, root, "b", 3<<20); st != nfs3OK {
		t.Fatal("budget not returned after REMOVE", st)
	}
	if st, _, _ := c.read(fh, 0, 16); st != nfs3ErrStale {
		t.Fatal("READ of the removed file", st)
	}
}

// After a restart a client uses its file handles without LOOKUP. The
// handles are still cached (they hold the object, Holds), and a REMOVE or a
// RENAME over the name frees the space at once.
func TestOpenCacheWithoutLookupFreesUnlinkedBudget(t *testing.T) {
	for _, how := range []string{"remove", "rename"} {
		t.Run(how, func(t *testing.T) {
			r, g := cacheRig(t)
			c := r.dial()
			root := c.mnt("/")
			if st, _ := writeEnd(t, c, root, "a", 3<<20); st != nfs3OK {
				t.Fatal("3 MiB file", st)
			}
			_, fh := c.lookup(root, "a")
			c.create(root, "x", createGuarded, 0o644)
			r.restart()
			opens := countOps(g, fsapi.Open)
			c = r.dial()
			readOK(t, c, fh, "READ after restart")
			readOK(t, c, fh, "second READ after restart")
			a := handleID(t, r, fh)
			if r.srv.CachedHandles() != 1 || r.srv.HeldReferences() != 0 || !r.srv.Holds(a) {
				t.Fatal("handle not cached as a front-end reference", r.srv.CachedHandles(), r.srv.HeldReferences())
			}
			if countOps(g, fsapi.Open) != opens+1 {
				t.Fatal("second READ opened anew")
			}
			st := uint32(0)
			if how == "remove" {
				st = c.dirop(procRemove, root, "a")
			} else {
				st = c.rename(root, "x", root, "a")
			}
			if st != nfs3OK {
				t.Fatal(how, st)
			}
			if r.srv.CachedHandles() != 0 || r.srv.Holds(a) {
				t.Fatal("handle of the unlinked file kept", how)
			}
			if st, _ := writeEnd(t, c, root, "b", 3<<20); st != nfs3OK {
				t.Fatal("budget not returned", how, st)
			}
		})
	}
}

// An unlink by another path (no REMOVE seen) is caught on reuse: the call
// answers STALE and the handle is released.
func TestOpenCacheStaleAfterUnlinkElsewhere(t *testing.T) {
	r, g := cacheRig(t)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	readOK(t, c, fh, "READ")
	nfs4Direct(t, r, fsapi.Command{Operation: fsapi.Unlink, Parent: r.vol.Info.Root, Name: "f"})
	if st, data, _ := c.read(fh, 0, 16); st != nfs3ErrStale || data != nil {
		t.Fatal("READ through a cached handle of an unlinked file", st, data)
	}
	if n := r.srv.CachedHandles(); n != 0 || countOps(g, fsapi.Open) != countOps(g, fsapi.Release)-1 {
		t.Fatal("handle of the unlinked file kept", n)
	}
}

// The cache is bounded: beyond its limit the least recently used handle is
// released.
func TestOpenCacheLRU(t *testing.T) {
	r, g := cacheRig(t)
	r.srv.refs.mu.Lock()
	r.srv.refs.openLimit = 2
	r.srv.refs.mu.Unlock()
	c := r.dial()
	root := c.mnt("/")
	var fhs [][]byte
	for _, name := range []string{"a", "b", "c"} {
		_, fh := c.create(root, name, createGuarded, 0o644)
		fhs = append(fhs, fh)
		readOK(t, c, fh, "READ "+name)
	}
	if n := r.srv.CachedHandles(); n != 2 || countOps(g, fsapi.Release) != 3+1 {
		t.Fatal("bound not kept", n, countOps(g, fsapi.Release))
	}
	opens := countOps(g, fsapi.Open)
	readOK(t, c, fhs[2], "READ c again")
	readOK(t, c, fhs[0], "READ a again")
	if countOps(g, fsapi.Open) != opens+1 {
		t.Fatal("LRU evicted the wrong handle")
	}
}

// Unit: a handle taken by a call is not in the cache, so no drop rule can
// release it while the call runs; it is released when put back after its
// reference was dropped.
func TestOpenCacheNeverDropsAHandleInUse(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(time.Minute, 8, clk.now)
	tab.openLimit = 1
	cred := fsapi.Cred{UID: 1}
	a, b := testID(1), testID(2)
	for _, id := range []fsapi.ObjectID{a, b} {
		tab.keep(cred, id, nameKey{})
	}
	tab.setEpoch(1)
	tab.begin(cred, []fsapi.ObjectID{a})
	if own, out := tab.putOpen(a, cred, fsapi.ReadOnly, cachedOpen{handle: 7, cred: cred, epoch: 1}); own || len(out) != 0 {
		t.Fatal("put released", own, out)
	}
	o, ok, _ := tab.takeOpen(a, cred, fsapi.ReadOnly, 1)
	if !ok || o.handle != 7 {
		t.Fatal("take", o, ok)
	}
	if out := tab.unlinked(a); len(out) != 0 {
		t.Fatal("released with a call in flight", out)
	}
	clk.add(time.Hour)
	for _, rel := range tab.expire() {
		if rel.id == a {
			t.Fatal("expired with a call in flight", rel)
		}
	}
	if own, out := tab.putOpen(a, cred, fsapi.ReadOnly, o); !own || len(out) != 0 {
		t.Fatal("handle of an unlinked object cached when put back", own, out)
	}
	if out := tab.end([]fsapi.ObjectID{a}); len(out) != 1 || out[0].id != a || out[0].handle != 0 {
		t.Fatal("reference not dropped after the call", out)
	}
}

// fixedFinal reports a final refusal once set.
type fixedFinal struct{ final atomic.Bool }

func (f *fixedFinal) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, f.final.Load() }

// A final refusal drops the cache at the next call.
func TestOpenCacheDroppedOnFinalRefusal(t *testing.T) {
	g, ff := &opHold{}, &fixedFinal{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem {
		g.inner = fs
		return struct {
			*opHold
			*fixedFinal
		}{g, ff}
	})
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	readOK(t, c, fh, "READ")
	ff.final.Store(true)
	c.getattr(root)
	if n := r.srv.CachedHandles(); n != 0 || countOps(g, fsapi.Release) != 2 {
		t.Fatal("cache kept after a final refusal", n)
	}
}

// Config.OpenHandles: zero means the default, negative turns the cache
// off (one handle per call, the NFS1 behaviour), above the bound refused.
func TestOpenHandlesSetting(t *testing.T) {
	base := Config{Enabled: true, Service: stubFS{t}, FinalRefusal: fixedRefusal{}, Volume: stubVolume, Root: stubRoot, IOBytes: 65536, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}
	s, err := New(base)
	if err != nil || s.refs.openLimit != DefaultOpenHandles {
		t.Fatal("default", err)
	}
	base.OpenHandles = -1
	if s, err = New(base); err != nil || s.refs.openLimit != 0 {
		t.Fatal("off", err)
	}
	base.OpenHandles = maxOpenHandles + 1
	if _, err = New(base); !errors.Is(err, fsapi.Invalid) {
		t.Fatal("bound", err)
	}
}

// With the cache off every call opens and releases its own handle.
func TestOpenCacheOff(t *testing.T) {
	r, g := cacheRig(t)
	r.srv.refs.mu.Lock()
	r.srv.refs.openLimit = 0
	r.srv.refs.mu.Unlock()
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	readOK(t, c, fh, "READ")
	readOK(t, c, fh, "READ")
	if o, rel := countOps(g, fsapi.Open), countOps(g, fsapi.Release); o != 2 || rel != 3 || r.srv.CachedHandles() != 0 {
		t.Fatal("cache off", o, rel)
	}
}

// BenchmarkOpenHandleCache measures one NFS call per iteration with one
// service handle per call (percall, the NFS1 behaviour) and with the cache
// (cached): a 4 KiB READ, and a 4 KiB WRITE answered FILE_SYNC, in a 64 KiB
// file, in process over loopback, as BenchmarkWrite4KCommit (task 455).
// "lookup": the front end holds the file's lookup reference (task 265);
// "restart": the server restarted and the client kept its file handle, so
// no lookup reference is held.
func BenchmarkOpenHandleCache(b *testing.B) {
	for _, proc := range []string{"read", "write"} {
		for _, ref := range []string{"lookup", "restart"} {
			for _, mode := range []string{"percall", "cached"} {
				b.Run(proc+"/"+ref+"/"+mode, func(b *testing.B) { benchOpenCache(b, proc, ref == "restart", mode == "cached") })
			}
		}
	}
}

func benchOpenCache(b *testing.B, proc string, restart, cached bool) {
	r := benchRig(b)
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "bench", createGuarded, 0o644)
	if st != nfs3OK {
		b.Fatal(st)
	}
	page := make([]byte, 4096)
	for off := 0; off < 64<<10; off += len(page) {
		if st, _, _, _ := c.write(fh, uint64(off), page, 0); st != nfs3OK {
			b.Fatal(st)
		}
	}
	if restart {
		r.restart()
		c = r.dial()
	}
	if !cached {
		r.srv.refs.mu.Lock()
		r.srv.refs.openLimit = 0
		r.srv.refs.mu.Unlock()
	}
	b.SetBytes(int64(len(page)))
	for i := 0; b.Loop(); i++ {
		off := uint64(i*len(page)) % (64 << 10)
		if proc == "read" {
			if st, _, _ := c.read(fh, off, uint32(len(page))); st != nfs3OK {
				b.Fatal(st)
			}
			continue
		}
		page[0] = byte(i)
		if st, _, _, _ := c.write(fh, off, page, 0); st != nfs3OK {
			b.Fatal(st)
		}
	}
}
