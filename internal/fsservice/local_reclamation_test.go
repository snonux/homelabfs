package fsservice

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task 265: the local reclamation policy of the disposable profile and the
// start sweep (docs/design/Storage-core-S4-plan.md 5).

func localPolicy(t *testing.T, f *fixture) *LocalReclamation {
	t.Helper()
	p, err := NewLocalReclamation(*f.c.Validation)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// orphanOf leaves an unlinked file of 8 bytes that nothing references.
func orphanOf(f *fixture, name string) fsapi.ObjectID {
	a := f.create(f.c.Storage.Root, name)
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: []byte("retained")})
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: name})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	return a.Attr.Object
}

func TestLocalReclamationRefusesWhilePinnedOrReferenced(t *testing.T) {
	f := setup(t, "sim")
	p := localPolicy(t, f)
	id := fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: uid(500)}
	r := RetirementRequest{Authority: f.c.Authority, Generation: f.c.Workspace.ID, Through: f.c.Selection.Through, Object: storage.Object{Attr: fsapi.Attr{Object: id, Revision: 3}, LedgerRevision: 2}}
	pinned := r
	pinned.Pins = []storage.Pin{{Object: id, Active: false}, {Object: id, Active: true}}
	if _, err := p.AuthorizeRetirement(t.Context(), pinned); !errors.Is(err, fsapi.Busy) {
		t.Fatal("granted with an active pin", err)
	}
	var held atomic.Bool
	held.Store(true)
	p.SetReferences(func(o fsapi.ObjectID) bool { return o == id && held.Load() })
	if _, err := p.AuthorizeRetirement(t.Context(), r); !errors.Is(err, fsapi.Busy) {
		t.Fatal("granted with a front-end reference", err)
	}
	held.Store(false)
	drained := r
	drained.Pins = []storage.Pin{{Object: id, Active: false}}
	proof, err := p.AuthorizeRetirement(t.Context(), drained)
	if err != nil || proof.Object != id || proof.Revision != 3 || proof.LedgerRevision != 2 || proof.Retention != r.Through || proof.Fence != nil || proof.Lease == nil {
		t.Fatal("not granted without pins or references", err, proof)
	}
}

func TestLocalReclamationOnlyInItsProfile(t *testing.T) {
	if _, err := NewLocalReclamation(ValidationProfile{Name: "x"}); err == nil {
		t.Fatal("policy for a profile that is not disposable")
	}
	f := setup(t, "sim")
	p, err := NewLocalReclamation(ValidationProfile{Disposable: true, Name: "another profile"})
	if err != nil {
		t.Fatal(err)
	}
	f.c.Reclamation = p
	if _, err := New(t.Context(), f.c); !errors.Is(err, fsapi.Permission) {
		t.Fatal("local policy accepted for another profile", err)
	}
}

// An unlinked file that nothing holds is reclaimed at once.
func TestLocalReclamationReclaimsAtOnce(t *testing.T) {
	f := setup(t, "sim")
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	id := orphanOf(f, "a")
	assertCode(t, f.request(fsapi.Command{Operation: fsapi.Getattr, Object: id}), fsapi.NotFound)
}

// Reap with an object offers that one orphan only (a front end whose last
// call on it ended).
func TestReapOneObject(t *testing.T) {
	f := setup(t, "sim")
	p := localPolicy(t, f)
	f.c.Reclamation = p
	f.start()
	var held atomic.Bool
	held.Store(true)
	p.SetReferences(func(fsapi.ObjectID) bool { return held.Load() })
	a, b := orphanOf(f, "a"), orphanOf(f, "b")
	held.Store(false)
	f.ok(fsapi.Command{Operation: fsapi.Reap, Object: a})
	assertCode(t, f.request(fsapi.Command{Operation: fsapi.Getattr, Object: a}), fsapi.NotFound)
	f.ok(fsapi.Command{Operation: fsapi.Getattr, Object: b})
}

// Leftover orphans are reclaimed once at start, before the first serve: a
// volume served without a policy kept them (the pre-265 NFS path).
func TestStartSweepReclaimsLeftovers(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	a, b := orphanOf(f, "a"), orphanOf(f, "b")
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	f.workspace()
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	for _, id := range []fsapi.ObjectID{a, b} {
		assertCode(t, f.request(fsapi.Command{Operation: fsapi.Getattr, Object: id}), fsapi.NotFound)
	}
	orphans, err := f.service.applied.Store.Orphans(t.Context(), fsapi.ObjectID{}, reapPage)
	if err != nil || len(orphans) != 0 {
		t.Fatal("orphans after the start sweep", orphans, err)
	}
}

// An orphan whose pin a crash left active is not reclaimed by the local
// policy (no fence), and the start does not fail on it.
func TestStartSweepKeepsCrashPinnedOrphan(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	a := f.create(f.c.Storage.Root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "a"})
	f.c.Reclamation = localPolicy(t, f)
	crashRestart(f)
	attr := f.ok(fsapi.Command{Operation: fsapi.Getattr, Object: a.Attr.Object}).Attr
	if attr.Nlink != 0 {
		t.Fatal("not an orphan", attr)
	}
}

// errorPolicy answers every retirement with err.
type errorPolicy struct{ err error }

func (p errorPolicy) AuthorizeRetirement(context.Context, RetirementRequest) (RetirementProof, error) {
	return RetirementProof{}, p.err
}

// reopenWith closes the fixture's service and opens it again in a new
// workspace with policy; it returns New's result.
func reopenWith(t *testing.T, f *fixture, policy ReclamationPolicy) (*Service, error) {
	t.Helper()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	f.workspace()
	f.c.Reclamation = policy
	s, err := New(t.Context(), f.c)
	if s != nil {
		f.service = s
	}
	return s, err
}

// Review 265-1 (BLOCKING): a policy error blocks the service; the start
// sweep must not hide that block behind Serving, also when its code is
// NoSpace.
func TestStartSweepDoesNotMaskBlock(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	orphanOf(f, "a")
	s, err := reopenWith(t, f, errorPolicy{err: fsapi.NoSpace})
	if err == nil {
		t.Fatalf("New served after the start sweep blocked the volume: state %v", s.State())
	}
	if !errors.Is(err, fsapi.NoSpace) {
		t.Fatal("cause lost", err)
	}
}

// armingPolicy grants like LocalReclamation and arms a failure of the
// next apply, which is the apply of the Reclaim frame just appended.
type armingPolicy struct {
	*LocalReclamation
	armed *atomic.Bool
}

func (p armingPolicy) AuthorizeRetirement(ctx context.Context, r RetirementRequest) (RetirementProof, error) {
	proof, err := p.LocalReclamation.AuthorizeRetirement(ctx, r)
	if err == nil {
		p.armed.Store(true)
	}
	return proof, err
}

// A NoSpace from apply after the Reclaim frame was appended blocks the
// volume: New fails instead of serving.
func TestStartSweepNoSpaceAfterAppendFailsNew(t *testing.T) {
	f := setup(t, "sim")
	var armed atomic.Bool
	f.c.Apply.Hook = func(_ context.Context, b apply.Boundary) error {
		if b == apply.BeforeApply && armed.CompareAndSwap(true, false) {
			return fsapi.NoSpace
		}
		return nil
	}
	f.start()
	orphanOf(f, "a")
	if _, err := reopenWith(t, f, armingPolicy{localPolicy(t, f), &armed}); err == nil || !errors.Is(err, fsapi.NoSpace) {
		t.Fatal("New after a blocking NoSpace in the start sweep", err)
	}
}

// A refusal by the journal admission (before any append) leaves the orphan
// and New serves; nothing is appended for it.
func TestStartSweepAdmissionRefusalKeepsOrphan(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	id := orphanOf(f, "a")
	totals, err := f.service.applied.Store.Totals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.c.Storage.Limits.Operations = totals.Receipts
	s, err := reopenWith(t, f, localPolicy(t, f))
	if err != nil {
		t.Fatal("New failed on an admission refusal", err)
	}
	if s.State() != Serving {
		t.Fatal("state", s.State())
	}
	through := s.selection.Through
	attr := f.ok(fsapi.Command{Operation: fsapi.Getattr, Object: id}).Attr
	if attr.Nlink != 0 || attr.Size != 8 {
		t.Fatal("orphan not kept", attr)
	}
	if s.selection.Through != through {
		t.Fatal("a frame was appended")
	}
}
