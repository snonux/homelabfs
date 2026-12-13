package exit

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// pairDurable is the EXIT_INTENT step (exit steps 1-3): reservation and
// freeze, the final cut F of every closure, both durable receipts, and the
// CAS to PAIR_DURABLE citing the B checkpoints and the FinalCut.
func (c *Controller) pairDurable(ctx context.Context, at attempt, cur em.Control, ref em.ObjectRef) error {
	exit := at.plan.Transition
	if err := c.cfg.Reserver.Reserve(ctx, exit, at.plan.Scope); err != nil {
		return err
	}
	if err := c.cfg.Freezer.Freeze(ctx, exit, at.plan.Scope); err != nil {
		return err
	}
	caps, err := c.captures(ctx, at)
	if err != nil {
		return err
	}
	var receipts []em.PairReceipt
	for _, cp := range caps {
		for _, to := range []em.NodeLaunch{at.a, at.b} {
			rc, err := c.hold(ctx, exit, to, cp)
			if err != nil {
				return err
			}
			receipts = append(receipts, rc)
		}
	}
	fc, err := c.finalCut(at, cur, ref, caps, receipts)
	if err != nil {
		return err
	}
	objects := [][]byte{fc}
	var refs []em.ObjectRef
	for _, cp := range caps {
		objects = append(objects, cp.Checkpoint)
	}
	for _, ob := range objects {
		r, err := registry.ObjectRefOf(ob)
		if err != nil {
			return err
		}
		refs = append(refs, r)
	}
	return c.cas(ctx, cur, ref, func(n *em.Control) { n.Evidence = addRefs(n.Evidence, refs...) }, objects)
}

func closureName(prefix string, k em.ClosureKey) string {
	return prefix + "/" + hex.EncodeToString(k.Closure[:])
}

// captures returns F of every scope closure, the stored capture first.
func (c *Controller) captures(ctx context.Context, at attempt) ([]Capture, error) {
	var out []Capture
	for _, k := range at.plan.Scope.Closures {
		cp, err := once(ctx, c.cfg.Steps, at.plan.Transition, closureName("capture", k), func() (Capture, error) {
			cp, err := c.cfg.Cutter.Capture(ctx, at.plan.Transition, at.plan, k)
			if err != nil {
				return Capture{}, err
			}
			return cp, checkCapture(at.plan, k, cp)
		})
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, nil
}

// checkCapture: one emergency-stream position per closure volume, sorted,
// and a kind-10 checkpoint of this closure and generation whose committed
// vector and authorities are exactly the cut's.
func checkCapture(p em.Plan, k em.ClosureKey, cp Capture) error {
	if !reflect.DeepEqual(cp.Closure, k) || len(cp.Cut) != len(k.Volumes) {
		return fmt.Errorf("%w: capture of another closure", ErrReceipt)
	}
	for i, pos := range cp.Cut {
		if pos.Volume != k.Volumes[i] || pos.Generation != p.Generation {
			return fmt.Errorf("%w: cut position %d is not the emergency stream of volume %x", ErrReceipt, i, k.Volumes[i][:4])
		}
	}
	ck, err := em.DecodeCheckpointObject(cp.Checkpoint, minor)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrReceipt, err)
	}
	if ck.Cluster != p.Cluster || ck.Generation != p.Generation || !reflect.DeepEqual(ck.Closure, k) ||
		!reflect.DeepEqual(ck.Committed, cp.Cut) || !reflect.DeepEqual(ck.Authorities, cp.Authorities) {
		return fmt.Errorf("%w: checkpoint is not at F of closure %x", ErrReceipt, k.Closure[:4])
	}
	return nil
}

// hold asks one prospective launch to durably hold F of one closure and
// verifies its receipt; the verified receipt is stored once.
func (c *Controller) hold(ctx context.Context, exit em.UUID, to em.NodeLaunch, cp Capture) (em.PairReceipt, error) {
	ck, err := registry.ObjectRefOf(cp.Checkpoint)
	if err != nil {
		return em.PairReceipt{}, err
	}
	name := closureName("hold/"+hex.EncodeToString(to.Node[:]), cp.Closure)
	return once(ctx, c.cfg.Steps, exit, name, func() (em.PairReceipt, error) {
		rc, err := c.cfg.Pair.Hold(ctx, HoldRequest{Exit: exit, To: to, Closure: cp.Closure, Cut: cp.Cut, Checkpoint: cp.Checkpoint})
		if err != nil {
			return em.PairReceipt{}, err
		}
		return rc, checkReceipt(rc, to, ck, cp.Cut, nil)
	})
}

// checkReceipt: the receipt asserts complete durable storage at exactly the
// prospective launch (node, incarnation and launch), of the checkpoint
// object, covering every cut position and naming every required record.
// Received or applied maxima are not receipts.
func checkReceipt(rc em.PairReceipt, to em.NodeLaunch, ck em.ObjectRef, cut []em.Position, records []em.RecordRef) error {
	if rc.Node != to {
		return fmt.Errorf("%w: receipt of launch %x/%x, want %x/%x", ErrReceipt,
			rc.Node.Node[:2], rc.Node.Incarnation[:2], to.Node[:2], to.Incarnation[:2])
	}
	if rc.Checkpoint != ck || !slices.Contains(rc.Objects, ck) {
		return fmt.Errorf("%w: receipt of another checkpoint", ErrReceipt)
	}
	for _, p := range cut {
		if !slices.ContainsFunc(rc.Durable, func(d em.Position) bool { return covers(d, p) }) {
			return fmt.Errorf("%w: volume %x not durable through %d", ErrReceipt, p.Volume[:4], p.Sequence)
		}
	}
	for _, r := range records {
		if !slices.ContainsFunc(rc.Records, func(x em.RecordRef) bool { return reflect.DeepEqual(x, r) }) {
			return fmt.Errorf("%w: receipt omits a required record", ErrReceipt)
		}
	}
	return nil
}

func covers(d, p em.Position) bool {
	return d.Volume == p.Volume && d.Generation == p.Generation && d.Configuration == p.Configuration &&
		d.Epoch == p.Epoch && d.Sequence >= p.Sequence
}

// finalCut builds the FinalCut object (kind 15) of the attempt.
func (c *Controller) finalCut(at attempt, cur em.Control, ref em.ObjectRef, caps []Capture, receipts []em.PairReceipt) ([]byte, error) {
	f := em.FinalCut{Exit: at.plan.Transition, Plan: at.planRef, Control: ref, Closures: at.plan.Scope.Closures,
		Receipts: sortReceipts(receipts), Coordination: cur.Coordination}
	for _, cp := range caps {
		f.Cut = append(f.Cut, cp.Cut...)
		f.Authorities = append(f.Authorities, cp.Authorities...)
		f.Obligations = append(f.Obligations, cp.Obligations...)
	}
	slices.SortFunc(f.Cut, func(a, b em.Position) int { return compareUUID(a.Volume, b.Volume) })
	slices.SortFunc(f.Authorities, func(a, b em.AuthorityRef) int { return compareUUID(a.Volume(), b.Volume()) })
	slices.SortFunc(f.Obligations, func(a, b em.Obligation) int { return compareUUID(a.Replica, b.Replica) })
	for _, r := range cur.Evidence {
		if r.Kind == em.KindLaunchEvidence {
			f.Fences = append(f.Fences, r)
		}
	}
	b, err := em.EncodeFinalCutObject(f, minor)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReceipt, err)
	}
	return b, nil
}

func sortReceipts(set []em.PairReceipt) []em.PairReceipt {
	out := slices.Clone(set)
	slices.SortFunc(out, func(a, b em.PairReceipt) int {
		if c := compareUUID(a.Node.Node, b.Node.Node); c != 0 {
			return c
		}
		return bytes.Compare(a.Checkpoint.SHA256[:], b.Checkpoint.SHA256[:])
	})
	return out
}

func compareUUID(a, b em.UUID) int { return bytes.Compare(a[:], b[:]) }

// addRefs adds refs to an object-ref set, keeping it sorted uniquely by
// (kind, sha256) as CheckObjectRefSet requires.
func addRefs(set []em.ObjectRef, refs ...em.ObjectRef) []em.ObjectRef {
	out := slices.Clone(set)
	for _, r := range refs {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b em.ObjectRef) int {
		return bytes.Compare(append(a.Encode()[:2:2], a.SHA256[:]...), append(b.Encode()[:2:2], b.SHA256[:]...))
	})
	return out
}
