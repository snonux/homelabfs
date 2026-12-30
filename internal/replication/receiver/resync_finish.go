package receiver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// An install that ended between its first changed copy and the root pointer leaves copies that
// take no frame and write no checkpoint (gated). They do not even take the frame of A's stream
// that would name another checkpoint, if A's copy is one of them. So the stage of their anchors
// is finished first, under the policy of its INTENT, whatever A's newest policy is by now.

// FinishResync finishes the install that left copies gated, if there is one, and reports whether
// it published a checkpoint. It fetches nothing: before the first copy changed the stage was
// whole. room is Resync.Room.
//
// STAGED says that the verifier accepted the manifest, so its inputs are not needed again: A may
// have given up the predecessor since. All the bytes are checked again.
func (r *Receiver) FinishResync(ctx context.Context, room func(context.Context, uint64) error) (bool, error) {
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return false, err
	}
	defer r.resyncMu.Unlock()
	if r.pendingRoot != nil {
		root, err := r.adoptPublished(ctx, 0)
		if err != nil {
			return false, err
		}
		if root != nil && r.pendingRoot == nil {
			return true, nil
		}
	}
	r.namedLate(ctx)
	anchors, err := r.gatedAnchors(ctx)
	if err != nil || len(anchors) == 0 {
		return false, err
	}
	p, err := r.unfinished(ctx, anchors)
	if err != nil {
		return false, fmt.Errorf("receiver: an install that is not finished: %w", err)
	}
	p.room, p.noPointer = room, r.installed == nil
	if err := r.install(ctx, p); err != nil {
		return false, err
	}
	return true, nil
}

// gatedAnchors are the top anchors of the copies that an install left gated, and of all that a
// resync changed while the root pointer itself does not read: the newest of their stages is
// published again then. A copy that does not open is no reason to leave the others.
func (r *Receiver) gatedAnchors(ctx context.Context) ([]segment.OriginAnchor, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []segment.OriginAnchor
	for s := range r.streams {
		if !r.copyStream(s) {
			continue
		}
		c, err := r.loadUntil(ctx, s)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || !c.gated && (r.broken == nil || r.installed != nil) {
			continue
		}
		if anchors := c.src.Anchors(); len(anchors) > 0 && anchors[len(anchors)-1].Basis == segment.AnchorResync {
			out = append(out, anchors[len(anchors)-1])
		}
	}
	return out, nil
}

// unfinished is the plan of the newest stage that anchors name, whole and verified. A later
// stage covers what an earlier one does. So without a root pointer that reads, a stage that is
// gone is no hindrance if its policy is older than that of the newest: it was retired.
func (r *Receiver) unfinished(ctx context.Context, anchors []segment.OriginAnchor) (*stagePlan, error) {
	var out *stagePlan
	var errs []error
	var gone []segment.OriginAnchor
	for _, a := range anchors {
		if out != nil && out.d == a.Checkpoint && out.basis == a.Ref {
			continue
		}
		pol, err := r.intentPolicy(ctx, a)
		if r.installed == nil && errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, a)
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if out == nil || pol.Serial > out.policy.Serial {
			out = &stagePlan{d: a.Checkpoint, dir: r.stageDir(a.Checkpoint), policy: pol, basis: a.Ref, tables: map[string][]byte{}}
		}
	}
	for _, a := range gone {
		if out == nil || a.Ref.Stream != out.basis.Stream || a.Ref.Sequence >= out.basis.Sequence {
			errs = append(errs, fmt.Errorf("receiver: the stage of checkpoint %x, which a copy names, is gone: %w", a.Checkpoint, fs.ErrNotExist))
		}
	}
	if out == nil || len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, r.checkStaged(ctx, out)
}

// intentPolicy reads the policy of the stage that a names. It must be the basis of a and hold
// under the installed authority.
func (r *Receiver) intentPolicy(ctx context.Context, a segment.OriginAnchor) (record.ReplicaPolicy, error) {
	raw, err := readBounded(ctx, r.cfg.Backend, r.stageDir(a.Checkpoint)+"/"+intentName, record.MaxFrame+256)
	if err != nil {
		return record.ReplicaPolicy{}, err
	}
	d, launch, bound, err := decodeIntent(raw)
	if err != nil {
		return record.ReplicaPolicy{}, err
	}
	pol, ref, err := r.checkPolicy(bound)
	if err != nil {
		return pol, err
	}
	if d != a.Checkpoint || *pol.Checkpoint != d || ref != a.Ref || launch.Node != r.cfg.Self.Node {
		return pol, fmt.Errorf("receiver: the intent of stage %x is not that of the anchor of a copy: %w", a.Checkpoint, ErrStagingBlocked)
	}
	return pol, nil
}

// checkStaged reads every part of the stage p again.
func (r *Receiver) checkStaged(ctx context.Context, p *stagePlan) error {
	m, err := r.readManifest(ctx, p.d)
	if err != nil {
		return err
	}
	if err := r.checkSuffix(p.policy, m); err != nil {
		return err
	}
	if p.refs, err = stageArtifacts(m); err != nil {
		return err
	}
	p.m = m
	if err := r.stageParts(ctx, p, nil); err != nil {
		return err
	}
	return r.ensureStaged(ctx, p, Resync{})
}
