package nfsfront

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Task 265: the drop rule of the front end's references (refs.go).

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func testID(n byte) fsapi.ObjectID {
	return fsapi.ObjectID{Home: fsapi.UUID{1}, Allocation: fsapi.UUID{n}}
}

func forgets(out []release) []fsapi.ObjectID {
	var ids []fsapi.ObjectID
	for _, r := range out {
		if !r.reap {
			ids = append(ids, r.id)
		}
	}
	return ids
}

func TestRefsDropAtOnceWhenUnlinked(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(DefaultIdleRelease, 8, clk.now)
	a := testID(1)
	if extra, _ := tab.keep(fsapi.Cred{}, a, nameKey{testID(9), "a"}); extra {
		t.Fatal("first reference not kept")
	}
	if extra, _ := tab.keep(fsapi.Cred{}, a, nameKey{testID(9), "a"}); !extra {
		t.Fatal("second reference of the same object kept")
	}
	if id, ok := tab.named(nameKey{testID(9), "a"}); !ok || id != a {
		t.Fatal("name not known")
	}
	if got := forgets(tab.unlinked(a)); !slices.Equal(got, []fsapi.ObjectID{a}) {
		t.Fatal("unlinked object with no call in flight not dropped at once", got)
	}
	if tab.held() != 0 || tab.holds(a) {
		t.Fatal("dropped reference still held")
	}
}

func TestRefsNeverDropWithACallInFlight(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(time.Second, 1, clk.now)
	a, b := testID(1), testID(2)
	tab.keep(fsapi.Cred{}, a, nameKey{})
	tab.begin(fsapi.Cred{}, []fsapi.ObjectID{a})
	// Unlinked: waits for the call.
	if out := tab.unlinked(a); out != nil {
		t.Fatal("dropped at unlink with a call in flight", out)
	}
	// Idle: never with a call in flight.
	clk.add(time.Hour)
	if out := tab.expire(); out != nil {
		t.Fatal("idle drop with a call in flight", out)
	}
	// LRU: the table is full of references in use, so the new one is not
	// kept and nothing is evicted.
	if extra, evicted := tab.keep(fsapi.Cred{}, b, nameKey{}); !extra || evicted != nil {
		t.Fatal("LRU evicted a reference with a call in flight", extra, evicted)
	}
	if !tab.holds(a) {
		t.Fatal("reference with a call in flight not reported")
	}
	// The last call ends: the unlinked object is dropped now.
	if got := forgets(tab.end([]fsapi.ObjectID{a})); !slices.Equal(got, []fsapi.ObjectID{a}) {
		t.Fatal("not dropped when the last call ended", got)
	}
}

func TestRefsIdleRelease(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(DefaultIdleRelease, 8, clk.now)
	a, b := testID(1), testID(2)
	tab.keep(fsapi.Cred{}, a, nameKey{})
	clk.add(100 * time.Second)
	tab.keep(fsapi.Cred{}, b, nameKey{})
	clk.add(DefaultIdleRelease - 100*time.Second - time.Nanosecond)
	if out := tab.expire(); out != nil {
		t.Fatal("dropped before IdleRelease", out)
	}
	clk.add(time.Nanosecond)
	if got := forgets(tab.expire()); !slices.Equal(got, []fsapi.ObjectID{a}) {
		t.Fatal("idle reference not dropped", got)
	}
	// Use resets the idle time.
	tab.begin(fsapi.Cred{}, []fsapi.ObjectID{b})
	tab.end([]fsapi.ObjectID{b})
	clk.add(DefaultIdleRelease - time.Second)
	if out := tab.expire(); out != nil {
		t.Fatal("used reference dropped", out)
	}
	clk.add(time.Second)
	if got := forgets(tab.expire()); !slices.Equal(got, []fsapi.ObjectID{b}) {
		t.Fatal("idle reference not dropped after its last use", got)
	}
}

func TestRefsLRUWhenFull(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(DefaultIdleRelease, 2, clk.now)
	a, b, c := testID(1), testID(2), testID(3)
	tab.keep(fsapi.Cred{}, a, nameKey{})
	tab.keep(fsapi.Cred{}, b, nameKey{})
	tab.begin(fsapi.Cred{}, []fsapi.ObjectID{b})
	tab.end([]fsapi.ObjectID{b}) // b is now the most recently used
	extra, evicted := tab.keep(fsapi.Cred{}, c, nameKey{})
	if extra || !slices.Equal(forgets(evicted), []fsapi.ObjectID{a}) {
		t.Fatal("LRU did not evict the least recently used", extra, evicted)
	}
	// The least recently used one has a call in flight: the next is taken.
	tab.begin(fsapi.Cred{}, []fsapi.ObjectID{b})
	extra, evicted = tab.keep(fsapi.Cred{}, a, nameKey{})
	if extra || !slices.Equal(forgets(evicted), []fsapi.ObjectID{c}) {
		t.Fatal("LRU evicted a reference with a call in flight", extra, evicted)
	}
}

// A refusal caused by a call in flight is remembered: the orphan is offered
// again (Reap of the one object) when that call ends.
func TestRefsPendingReapAfterTheCall(t *testing.T) {
	tab := newRefTable(DefaultIdleRelease, 8, time.Now)
	a := testID(1)
	if tab.holds(a) {
		t.Fatal("unreferenced object reported held")
	}
	tab.begin(fsapi.Cred{}, []fsapi.ObjectID{a})
	if !tab.holds(a) {
		t.Fatal("object with a call in flight not reported held")
	}
	out := tab.end([]fsapi.ObjectID{a})
	if len(out) != 1 || !out[0].reap || out[0].id != a {
		t.Fatal("refused orphan not offered again", out)
	}
	tab.begin(fsapi.Cred{}, []fsapi.ObjectID{a})
	if out := tab.end([]fsapi.ObjectID{a}); out != nil {
		t.Fatal("offered without a refusal", out)
	}
}

func TestIdleReleaseSetting(t *testing.T) {
	c := Config{}
	if err := c.defaults(); err != nil || c.IdleRelease != DefaultIdleRelease || c.References != DefaultReferences {
		t.Fatal("defaults", err, c.IdleRelease, c.References)
	}
	for _, bad := range []Config{{IdleRelease: time.Second - 1}, {IdleRelease: -time.Second}, {References: -1}, {References: maxReferences + 1}} {
		if err := bad.defaults(); err == nil {
			t.Fatal("accepted", bad.IdleRelease, bad.References)
		}
	}
	ok := Config{IdleRelease: time.Second}
	if err := ok.defaults(); err != nil {
		t.Fatal(err)
	}
}

// commandsOn lists the recorded operations of op on id.
func commandsOn(g *opHold, op fsapi.Operation, id fsapi.ObjectID) int {
	n := 0
	for _, c := range g.commands() {
		if c.Operation == op && c.Object == id {
			n++
		}
	}
	return n
}

func handleID(t *testing.T, r *rig, fh []byte) fsapi.ObjectID {
	t.Helper()
	id, ok := r.srv.decodeHandle(fh)
	if !ok {
		t.Fatal("handle")
	}
	return id
}

// Over NFS: REMOVE of a file whose handle a READ still uses frees nothing
// until that READ has its reply; then the reference is dropped and the
// file's budget returns (4 MiB dev budget, two 3 MiB files).
func TestRemoveWithACallInFlightFreesAfterTheCall(t *testing.T) {
	g := &opHold{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c, c2 := r.dial(), r.dial()
	root := c.mnt("/")
	st, fh := writeEnd(t, c, root, "a", 3<<20)
	if st != nfs3OK {
		t.Fatal("3 MiB file", st)
	}
	a := handleID(t, r, fh)
	release := g.holdNext(t, fsapi.Read)
	got := make(chan uint32, 1)
	go func() { st, _, _ := c.read(fh, 0, 64); got <- st }()
	g.waitHeld(t)
	if st := c2.dirop(procRemove, root, "a"); st != nfs3OK {
		t.Fatal("REMOVE", st)
	}
	if n := commandsOn(g, fsapi.Forget, a); n != 0 || !r.srv.Holds(a) {
		t.Fatal("reference dropped with a call in flight", n)
	}
	if st, _ := writeEnd(t, c2, root, "b", 3<<20); st != nfs3ErrNoSpc {
		t.Fatal("budget returned while a call was in flight", st)
	}
	release()
	<-got
	if n := commandsOn(g, fsapi.Forget, a); n != 1 || r.srv.Holds(a) {
		t.Fatal("reference not dropped when the call ended", n)
	}
	if st, _ := writeEnd(t, c2, root, "c", 3<<20); st != nfs3OK {
		t.Fatal("budget not returned after the call", st)
	}
}

// Over NFS: a kept lookup reference is dropped after IdleRelease without
// use (injected clock), by the next call or the idle loop.
func TestIdleReferenceDroppedOverNFS(t *testing.T) {
	g := &opHold{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	clk := &fakeClock{t: time.Unix(1000, 0)}
	r.srv.refs.mu.Lock()
	r.srv.refs.now = clk.now
	r.srv.refs.mu.Unlock()
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "a", createGuarded, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	a := handleID(t, r, fh)
	clk.add(DefaultIdleRelease - time.Second)
	if st, _ := c.getattr(fh); st != nfs3OK {
		t.Fatal("GETATTR", st)
	}
	clk.add(DefaultIdleRelease - time.Second)
	c.getattr(root)
	if n := commandsOn(g, fsapi.Forget, a); n != 0 || r.srv.HeldReferences() != 1 {
		t.Fatal("dropped while in use", n)
	}
	clk.add(time.Second)
	r.srv.expireIdle()
	if n := commandsOn(g, fsapi.Forget, a); n != 1 || r.srv.HeldReferences() != 0 {
		t.Fatal("idle reference not dropped", n)
	}
}

// Over NFS: with room for two references, a third LOOKUP evicts the least
// recently used one.
func TestReferenceTableLRUOverNFS(t *testing.T) {
	g := &opHold{}
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), limits: nfsdev.DefaultLimits(), references: 2, wrap: func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g }}
	if err := nfsdev.Init(context.Background(), r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	c := r.dial()
	root := c.mnt("/")
	var ids []fsapi.ObjectID
	for _, name := range []string{"a", "b", "c"} {
		st, fh := c.create(root, name, createGuarded, 0o644)
		if st != nfs3OK {
			t.Fatal("CREATE", name, st)
		}
		ids = append(ids, handleID(t, r, fh))
	}
	if r.srv.HeldReferences() != 2 || commandsOn(g, fsapi.Forget, ids[0]) != 1 || commandsOn(g, fsapi.Forget, ids[1]) != 0 {
		t.Fatal("LRU", r.srv.HeldReferences())
	}
}

// RENAME over an existing name drops the replaced file's reference at once.
func TestRenameOverDropsReplaced(t *testing.T) {
	g := &opHold{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	_, fa := c.create(root, "a", createGuarded, 0o644)
	_, fb := c.create(root, "b", createGuarded, 0o644)
	a, b := handleID(t, r, fa), handleID(t, r, fb)
	e := diropArgs(root, "a")
	e.opaque(root)
	e.opaque([]byte("b"))
	if st, _ := c.nfs(procRename, e.b); st != nfs3OK {
		t.Fatal("RENAME", st)
	}
	if commandsOn(g, fsapi.Forget, b) != 1 || r.srv.Holds(b) || !r.srv.Holds(a) {
		t.Fatal("replaced reference not dropped at once")
	}
	if id, ok := r.srv.refs.named(nameKey{dir: handleID(t, r, root), name: "b"}); !ok || id != a {
		t.Fatal("renamed name not moved")
	}
}
