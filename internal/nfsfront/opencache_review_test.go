package nfsfront

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 965: unit tests from the h55 review (REVIEW-h55.md N1 to N3).

// handles lists the open handles in out.
func handles(out []release) []fsapi.OpenHandle {
	var hs []fsapi.OpenHandle
	for _, r := range out {
		if r.handle != 0 {
			hs = append(hs, r.handle)
		}
	}
	slices.Sort(hs)
	return hs
}

// N1: two calls with the same key in flight open two handles; the second
// put hands the extra one back to its caller, and Close releases the
// cached one, so every opened handle is released exactly once.
func TestOpenCacheDuplicatePutReleasesExtra(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(time.Minute, 8, clk.now)
	tab.openLimit = 4
	cred := fsapi.Cred{UID: 1}
	a := testID(1)
	tab.keep(cred, a, nameKey{testID(9), "a"})
	tab.setEpoch(1)
	tab.begin(cred, []fsapi.ObjectID{a})
	tab.begin(cred, []fsapi.ObjectID{a})
	for range 2 {
		if _, hit, _ := tab.takeOpen(a, cred, fsapi.ReadOnly, 1); hit {
			t.Fatal("hit with nothing cached")
		}
	}
	opened := []fsapi.OpenHandle{7, 8}
	var released []fsapi.OpenHandle
	if own, out := tab.putOpen(a, cred, fsapi.ReadOnly, cachedOpen{handle: 7, cred: cred, epoch: 1}); own || len(out) != 0 {
		t.Fatal("first put not cached", own, out)
	}
	own, out := tab.putOpen(a, cred, fsapi.ReadOnly, cachedOpen{handle: 8, cred: cred, epoch: 1})
	if !own || len(out) != 0 {
		t.Fatal("second put with the same key cached, extra handle not handed back", own, out)
	}
	released = append(released, 8)
	if got := tab.openCount(1); got != 1 {
		t.Fatal("cached handles", got)
	}
	released = append(released, handles(tab.end([]fsapi.ObjectID{a, a}))...)
	released = append(released, handles(tab.drain())...)
	slices.Sort(released)
	if !slices.Equal(released, opened) {
		t.Fatal("opens != releases after Close: opened", opened, "released", released)
	}
	if tab.opens.Len() != 0 || len(tab.refs) != 0 {
		t.Fatal("cache not empty after Close", tab.opens.Len(), len(tab.refs))
	}
}

// N2: an entry with no lookup reference that still caches a handle (its
// held reference was dropped and a call by file handle cached one since) is
// dropped with its handle when found unlinked.
func TestRefsUnlinkedDropsCachedHandleWithoutLookup(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(time.Minute, 8, clk.now)
	tab.openLimit = 4
	cred := fsapi.Cred{UID: 1}
	a := testID(1)
	tab.setEpoch(1)
	tab.begin(cred, []fsapi.ObjectID{a})
	if own, _ := tab.putOpen(a, cred, fsapi.ReadOnly, cachedOpen{handle: 7, cred: cred, epoch: 1}); own {
		t.Fatal("put not cached")
	}
	if out := tab.end([]fsapi.ObjectID{a}); len(out) != 0 {
		t.Fatal("entry with a cached handle dropped after the call", out)
	}
	if got := handles(tab.unlinked(a)); !slices.Equal(got, []fsapi.OpenHandle{7}) {
		t.Fatal("cached handle of an unlinked object without lookup not released", got)
	}
	if tab.holds(a) || tab.opens.Len() != 0 {
		t.Fatal("unlinked object still held")
	}
}

// N3: a handle opened under epoch 1 and put back after the epoch moved to
// 2 is never cached: its caller releases it.
func TestOpenCachePutAfterEpochChange(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tab := newRefTable(time.Minute, 8, clk.now)
	tab.openLimit = 4
	cred := fsapi.Cred{UID: 1}
	a := testID(1)
	tab.keep(cred, a, nameKey{testID(9), "a"})
	tab.begin(cred, []fsapi.ObjectID{a})
	if _, hit, _ := tab.takeOpen(a, cred, fsapi.ReadOnly, 1); hit {
		t.Fatal("hit with nothing cached")
	}
	if out := tab.setEpoch(2); len(out) != 0 {
		t.Fatal("released with nothing cached", out)
	}
	if own, out := tab.putOpen(a, cred, fsapi.ReadOnly, cachedOpen{handle: 7, cred: cred, epoch: 1}); !own || len(out) != 0 {
		t.Fatal("handle of an earlier epoch cached", own, out)
	}
	if _, hit, _ := tab.takeOpen(a, cred, fsapi.ReadOnly, 2); hit {
		t.Fatal("handle of epoch 1 used under epoch 2")
	}
	if got := handles(append(tab.end([]fsapi.ObjectID{a}), tab.drain()...)); len(got) != 0 {
		t.Fatal("a handle the caller owns released again", got)
	}
}
