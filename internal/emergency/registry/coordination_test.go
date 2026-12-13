package registry

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// fakeReader is a read-only coord.Reader returning one snapshot.
type fakeReader struct {
	snap coord.Snapshot
	err  error
}

func (f fakeReader) GetPolicy(context.Context) (coord.Snapshot, error) { return f.snap, f.err }
func (f fakeReader) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}
func (f fakeReader) WatchPolicy(context.Context, int64) (<-chan coord.Event, error) {
	return nil, coord.ErrUnavailable
}

type fakeHolds []em.LossHold

func (h fakeHolds) LossHolds(context.Context) ([]em.LossHold, error) { return h, nil }

func TestCoordPolicyObservation(t *testing.T) {
	holds := fakeHolds{{Closure: id(0x99), Transition: id(0x97)}}
	snap := coord.Snapshot{Policy: coord.Policy{Format: 1, Mode: coord.Normal}, Revision: 41}
	o, err := CoordPolicy{Reader: fakeReader{snap: snap}, Holds: holds}.ObservePolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if o.Mode != em.PolicyModeNormal || o.Source != em.ObservationLinearizable || o.ModificationRevision != 41 || len(o.LossHolds) != 1 {
		t.Fatalf("observation %+v", o)
	}
	snap.Policy.Mode = coord.Emergency
	o2, err := CoordPolicy{Reader: fakeReader{snap: snap}, Holds: holds}.ObservePolicy(t.Context())
	if err != nil || o2.Mode != em.PolicyModeEmergency || o2.PolicySHA256 == o.PolicySHA256 {
		t.Fatalf("emergency observation %+v %v", o2, err)
	}
	// Fail closed: no hold source, unreadable coordination, unknown mode.
	if _, err := (CoordPolicy{Reader: fakeReader{snap: snap}}).ObservePolicy(t.Context()); err == nil {
		t.Fatal("observation without a loss_hold source")
	}
	if _, err := (CoordPolicy{Reader: fakeReader{err: coord.ErrUnavailable}, Holds: holds}).ObservePolicy(t.Context()); !errors.Is(err, coord.ErrUnavailable) {
		t.Fatalf("unreadable coordination: %v", err)
	}
	snap.Policy.Mode = "other"
	if _, err := (CoordPolicy{Reader: fakeReader{snap: snap}, Holds: holds}).ObservePolicy(t.Context()); err == nil {
		t.Fatal("unknown policy mode accepted")
	}
}

func TestRegistryRefusesThroughCoordPolicy(t *testing.T) {
	w := newMemWorld(t)
	cfg := w.config()
	snap := coord.Snapshot{Policy: coord.Policy{Format: 1, Mode: coord.Normal}, Revision: 7}
	cfg.Policy = CoordPolicy{Reader: fakeReader{snap: snap}, Holds: fakeHolds{{Closure: id(0x99), Transition: id(0x97)}}}
	r, err := Enroll(t.Context(), cfg, genesis(), guard(1))
	if err != nil {
		t.Fatal(err)
	}
	c, ref := current(t, r)
	_, err = r.CAS(t.Context(), w.intent(c, ref, 0x03, 0x23).proposal)
	wantErr(t, err, ErrLossHold)
}

// TestLossObserverSeesStartedAndEndedEmergency: an emergency that started
// and exited between two loss rechecks clears Member but moves the
// revision, and a pending registry is unreadable (the loss step waits).
func TestLossObserverSeesStartedAndEndedEmergency(t *testing.T) {
	host := NewMemStore()
	w := newWorld(t, host, NewMemStore())
	r := w.enroll()
	obs := LossObserver{Registry: r}
	before, err := obs.Observe(t.Context(), record.UUID(id(0x99)))
	if err != nil {
		t.Fatal(err)
	}
	c, ref := w.activate(r)
	ex := w.newTransition(c, ref, planSpec{transition: 0x05, generation: 0x23, action: em.ActionExit}, em.PhaseExitIntent)
	w.cas(r, ex.proposal)
	for _, ph := range []em.Phase{em.PhasePairDurable, em.PhaseNormalRequired} {
		c, ref := current(t, r)
		w.cas(r, advance(c, ref, ph))
	}
	exit, err := em.EncodeObject(em.KindExitCommitted, []byte("opaque exit fixture"))
	if err != nil {
		t.Fatal(err)
	}
	exitRef := mustRef(t, exit)
	c, ref = current(t, r)
	p := advance(c, ref, em.PhaseExitCommitted)
	p.Next.Exit, p.Objects = &exitRef, [][]byte{exit}
	w.cas(r, p)
	after, err := obs.Observe(t.Context(), record.UUID(id(0x99)))
	if err != nil || after.Member || after.Revision == before.Revision {
		t.Fatalf("after exit %+v (before %+v) %v", after, before, err)
	}
	// A failed CURRENT replace leaves the registry pending: unreadable.
	c, ref = current(t, r)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeNormal })
	again := w.intent(c, ref, 0x06, 0x26)
	again.proposal.Next.Exit = nil
	host.FailPointerAfter(CurrentName, 0)
	if _, err := r.CAS(t.Context(), again.proposal); err == nil || errors.Is(err, ErrTransition) {
		t.Fatalf("CAS with a failed CURRENT replace: %v", err)
	}
	if _, err := obs.Observe(t.Context(), record.UUID(id(0x99))); !errors.Is(err, ErrPending) {
		t.Fatalf("pending observation: %v", err)
	}
}

func TestGatedKeepsNormalRequired(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := w.activate(r)
	ex := w.newTransition(c, ref, planSpec{transition: 0x05, generation: 0x23, action: em.ActionExit}, em.PhaseExitIntent)
	w.cas(r, ex.proposal)
	c, ref = current(t, r)
	w.cas(r, advance(c, ref, em.PhasePairDurable))
	c, ref = current(t, r)
	p := advance(c, ref, em.PhaseNormalRequired)
	req := em.RecordRef{Encoding: em.EncodingV1, Protection: em.ProtectionNormal, Frame: em.FrameRefV1{
		StreamKind: em.StreamOwner, Position: pos(0x23, 9), SHA256: hash(0xd9)}}
	p.Next.NormalRequired = []em.RecordRef{req}
	w.cas(r, p)
	c, ref = current(t, r)
	gate := advance(c, ref, em.PhaseGated)
	gate.Next.NormalRequired = nil
	_, err := r.CAS(t.Context(), gate)
	wantErr(t, err, ErrTransition)
	w.cas(r, advance(c, ref, em.PhaseGated))
}
