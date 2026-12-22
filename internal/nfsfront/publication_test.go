package nfsfront

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestDropReferencesAfterRevoke: a revoked view keeps its references until the
// host drops them, and a serving view's cannot be dropped.
func TestDropReferencesAfterRevoke(t *testing.T) {
	r := newRig(t, nil)
	v := newViewSetRig(t, r, func(int) fsapi.Filesystem { return nil })
	s, id := v.set.Servers()[0], objectOf(t, v.tree.g)
	if st, _ := v.rigs[0].dial().lookup(v.tree.sub, "g"); st != nfs3OK {
		t.Fatal(st)
	}
	if err := s.DropReferences(t.Context()); !errors.Is(err, ErrNotClosed) || !s.Holds(id) {
		t.Fatal("dropped while serving:", err)
	}
	if err := v.auths[0].Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Holds(id) {
		t.Fatal("Revoke dropped the reference; this test shows nothing")
	}
	if err := s.DropReferences(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Holds(id) || s.HeldReferences() != 0 || s.LeakedReferences() != 0 {
		t.Fatal("kept", s.HeldReferences(), "leaked", s.LeakedReferences())
	}
}

// TestRootFileID is what GETATTR of the export's root shows, per view.
func TestRootFileID(t *testing.T) {
	r := newRig(t, nil)
	v := newViewSetRig(t, r, func(int) fsapi.Filesystem { return nil })
	for i, s := range v.set.Servers() {
		c := v.rigs[i].dial()
		st, a := c.getattr(c.mnt("/"))
		if st != nfs3OK || a.fileid != s.RootFileID() || a.fileid == 0 {
			t.Error("view", i, st, a.fileid, s.RootFileID())
		}
	}
}
