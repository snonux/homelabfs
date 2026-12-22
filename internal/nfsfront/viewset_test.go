package nfsfront

import (
	"bytes"
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// viewSetRig serves three views of one volume: RW, RO and an RO subtree.
type viewSetRig struct {
	set    *ViewSet
	auths  []*Authority
	claims []*fakeClaim
	rigs   []*rig
	tree   viewTree
}

func newViewSetRig(t *testing.T, r *rig, wrap func(i int) fsapi.Filesystem) *viewSetRig {
	t.Helper()
	v := &viewSetRig{tree: plant(t, r.dial())}
	var configs []Config
	for i, view := range []View{{}, {ReadOnly: true}, {ReadOnly: true, Subtree: objectOf(t, v.tree.in)}} {
		a := NewAuthority()
		if err := a.Grant(uint64(i + 1)); err != nil {
			t.Fatal(err)
		}
		v.auths = append(v.auths, a)
		c := r.viewConfig(wrap(i), view, a)
		claim := newFakeClaim(ClaimCurrent)
		c.Claim = claim
		v.claims = append(v.claims, claim)
		configs = append(configs, c)
	}
	set, err := NewViewSet(configs...)
	if err != nil {
		t.Fatal(err)
	}
	v.set = set
	for _, s := range set.Servers() {
		v.rigs = append(v.rigs, r.listen(s))
	}
	return v
}

// TestRevokingOneViewLeavesTheOthersServing, also while the revoked view
// has a call inside the service.
func TestRevokingOneViewLeavesTheOthersServing(t *testing.T) {
	r := newRig(t, nil)
	hold := &opHold{inner: r.vol.Service}
	v := newViewSetRig(t, r, func(i int) fsapi.Filesystem {
		if i == 0 {
			return hold
		}
		return nil
	})
	fh := v.tree.f
	conns := []*client{v.rigs[0].dial(), v.rigs[1].dial(), v.rigs[2].dial()}
	for i, c := range conns {
		if st, _ := c.getattr(fh); st != nfs3OK {
			t.Fatal("view", i, st)
		}
	}
	busy := v.rigs[0].dial()
	release := hold.holdNext(t, fsapi.Write)
	e := fhArgs(fh)
	e.uint64(0)
	e.uint32(4)
	e.uint32(0)
	e.opaque([]byte("late"))
	if err := nfs4Send(busy.conn, 1, progNFS, procWrite, busy.cred, e.b); err != nil {
		t.Fatal(err)
	}
	hold.waitHeld(t)
	short, cancel := context.WithCancel(context.Background())
	cancel()
	if err := v.auths[0].Revoke(short); err != ErrNotClosed {
		t.Fatal("Revoke with a call in the service:", err)
	}
	others := func(when string) {
		t.Helper()
		for i := 1; i < 3; i++ {
			// The same connection, so it was not reset, and a new one.
			fresh := v.rigs[i].dial()
			for _, c := range []*client{conns[i], fresh} {
				if st, _, _ := c.read(fh, 0, 10); st != nfs3OK {
					t.Fatal(when, "view", i, st)
				}
			}
			_ = fresh.conn.Close() // stay below the connection limit
			if epoch, serving := v.auths[i].Serving(); !serving || epoch != uint64(i+1) || v.auths[i].Quiesced() {
				t.Fatal(when, "authority", i, epoch, serving)
			}
		}
	}
	others("while revoking")
	release()
	if err := v.auths[0].Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	others("revoked")
	if st, _ := v.rigs[0].dial().getattr(fh); st != nfs3ErrJukebox {
		t.Fatal("the revoked view answers", st)
	}
	if err := v.auths[0].Grant(9); err != nil {
		t.Fatal(err)
	}
	if st, _ := v.rigs[0].dial().getattr(fh); st != nfs3OK {
		t.Fatal("the view granted again answers", st)
	}
	others("granted again")
	// Closing one view's server leaves the others too.
	if err := v.set.Servers()[0].Close(); err != nil {
		t.Fatal(err)
	}
	others("one server closed")
}

// TestViewSetEnforcesPerListener: the same handle and call get each
// view's own answer.
func TestViewSetEnforcesPerListener(t *testing.T) {
	r := newRig(t, nil)
	v := newViewSetRig(t, r, func(int) fsapi.Filesystem { return nil })
	for i, want := range []uint32{nfs3OK, nfs3ErrROFS, nfs3ErrROFS} {
		c := v.rigs[i].dial()
		if st, _ := c.create(v.tree.in, "x", createUnchecked, 0o644); st != want {
			t.Error("CREATE in view", i, st)
		}
	}
	for i, want := range []uint32{nfs3OK, nfs3OK, nfs3ErrStale} {
		if st, _ := v.rigs[i].dial().getattr(v.tree.of); st != want {
			t.Error("GETATTR outside the subtree in view", i, st)
		}
	}
	for i, want := range [][]byte{v.tree.root, v.tree.root, v.tree.in} {
		if !bytes.Equal(v.rigs[i].dial().mnt("/"), want) {
			t.Error("root of view", i)
		}
	}
}

// TestViewSetHolds: the volume's reclamation policy must see a reference
// held by any view.
func TestViewSetHolds(t *testing.T) {
	r := newRig(t, nil)
	v := newViewSetRig(t, r, func(int) fsapi.Filesystem { return nil })
	id := objectOf(t, v.tree.g)
	if v.set.Holds(id) {
		t.Fatal("held before any lookup")
	}
	if st, _ := v.rigs[1].dial().lookup(v.tree.sub, "g"); st != nfs3OK {
		t.Fatal(st)
	}
	if !v.set.Holds(id) {
		t.Fatal("a reference of the middle view is not seen")
	}
	if err := v.set.Close(); err != nil {
		t.Fatal(err)
	}
	if v.set.Holds(id) {
		t.Fatal("held after Close")
	}
}

func TestViewSetConfiguration(t *testing.T) {
	r := newRig(t, nil)
	config := func(a *Authority) Config {
		c := r.viewConfig(nil, View{}, a)
		c.Claim = newFakeClaim(ClaimCurrent)
		return c
	}
	a, b := NewAuthority(), NewAuthority()
	other := config(b)
	other.Volume[0] ^= 0xff
	other.Root.Home = other.Volume
	disabled := config(b)
	disabled.Enabled = false
	unclaimed := config(b)
	unclaimed.Claim = nil
	for name, cs := range map[string][]Config{
		"no view":              nil,
		"no authority":         {config(a), config(nil)},
		"one shared authority": {config(a), config(a)},
		"two volumes":          {config(a), other},
		"a disabled view":      {config(a), disabled},
		"no claim source":      {config(a), unclaimed},
	} {
		if _, err := NewViewSet(cs...); err == nil {
			t.Error("accepted", name)
		}
	}
	// The views share the service's limits, so the defaults are shared out.
	explicit := config(b)
	explicit.References, explicit.OpenHandles = 7, -1
	set, err := NewViewSet(config(a), explicit)
	if err != nil {
		t.Fatal(err)
	}
	if c := set.Servers()[0].c; c.References != DefaultReferences/2 || c.OpenHandles != DefaultOpenHandles/2 {
		t.Error("default bounds", c.References, c.OpenHandles)
	}
	if c := set.Servers()[1].c; c.References != 7 || c.OpenHandles != 0 {
		t.Error("explicit bounds", c.References, c.OpenHandles)
	}
}
