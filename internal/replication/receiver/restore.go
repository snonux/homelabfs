package receiver

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// RestoreInput binds the original durable BASELINE_REQUIRED frame (not a
// reassertion) and fresh closure facts to a private view. As in Resync,
// the installed authority supplies Inputs.Authority. View must name that
// authority and leave Baseline empty. Its verifier must not reenter resync.
type RestoreInput struct {
	Policy []byte
	Inputs closure.Inputs
	View   logicalview.Config
	Proof  []byte
	// Published requires a complete, verified suffix under the same gate.
	// Nil restores the checkpoint only.
	Published *logicalview.PublishedSuffix
	// Frames holds exact retained creator bytes for the suffix.
	Frames verify.Frames
	// CheckPublished binds a new checker to this checkpoint. The checker
	// sees the retained claims in slot order before the final ROOT check.
	CheckPublished func(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) (logicalview.CheckPublication, error)
	// ToLookAt is logicalview.RangedReplay's. It needs Published.
	ToLookAt bool
	// MaxPart bounds the length of the baseline and of each claim artifact, which are read into
	// memory that no budget of the view counts: one claim artifact at a time, beside the decoded
	// baseline. 0: 64 MiB, the most of a stage.
	MaxPart uint64
}

// RestoreInstalled opens a private view of the adopted single-volume ROOT
// with retired claims in separate artifacts.
// It waits for a resync that runs, a transfer too, and one waits for it: each no longer than its
// ctx. So the checkpoint is the same one all the time.
// The caller owns the returned store. It must keep the lifetime and closure
// gates throughout, prove policy currency and ensure that the suffix has
// been verified and replayed before serving. No release or archive proof.
func (r *Receiver) RestoreInstalled(ctx context.Context, in RestoreInput) (*logicalview.Store, record.ClosureCheckpoint, error) {
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return nil, record.ClosureCheckpoint{}, fmt.Errorf("receiver: a resync of this replica runs: %w", err)
	}
	defer r.resyncMu.Unlock()
	var empty record.ClosureCheckpoint
	p, ref, err := r.checkPolicy(in.Policy)
	if err != nil {
		return nil, empty, err
	}
	d := *p.Checkpoint
	if err := r.checkRestoreRoot(ctx, d, ref); err != nil {
		return nil, empty, err
	}
	m, err := r.restoreManifest(ctx, d, p, in)
	if err != nil {
		return nil, empty, err
	}
	b, err := r.restoreImage(ctx, d, m, in.MaxPart)
	if err != nil {
		return nil, empty, err
	}
	in.View.Baseline = []storage.Snapshot{b.Snapshot}
	if in.Published != nil {
		if in.CheckPublished == nil {
			return nil, empty, fmt.Errorf("receiver: missing publication check")
		}
		check, err := in.CheckPublished(m, func(visit func(logicalview.Claim) error) error { return b.EachClaim(ctx, visit) })
		if err != nil {
			return nil, empty, err
		}
		replay := logicalview.RangedReplay{Suffix: *in.Published, Check: check, ToLookAt: in.ToLookAt, Confirm: func(ctx context.Context) error { return r.checkRestoreRoot(ctx, d, ref) }}
		view, err := b.RestorePublished(ctx, in.View, in.Proof, replay)
		if err != nil {
			return nil, empty, err
		}
		return view, m, nil
	}
	view, err := b.Restore(ctx, in.View, in.Proof)
	if err != nil {
		return nil, empty, err
	}
	if err := r.checkRestoreRoot(ctx, d, ref); err != nil {
		return nil, empty, errors.Join(err, view.Close())
	}
	return view, m, nil
}

// Require completed adoption before reading. A failed install which got
// through the rename must finish reopening its copies on the resync path.
func (r *Receiver) checkRestoreRoot(ctx context.Context, d record.Hash, ref record.NormalRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.pendingRoot != nil || r.broken != nil || r.installed == nil || r.installed.d != d || r.installed.policy != ref {
		return fmt.Errorf("receiver: no matching adopted checkpoint: %w", ErrStagingBlocked)
	}
	root, err := r.readPointer(ctx)
	if err != nil {
		return err
	}
	if root == nil || root.d != d || root.policy != ref {
		return fmt.Errorf("receiver: installed checkpoint changed: %w", ErrStagingBlocked)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	trace, err := exists(ctx, r.cfg.Backend, LostRoot)
	if err != nil {
		return err
	}
	if r.doubt || trace {
		return fmt.Errorf("receiver: disk in doubt: %w", ErrStagingBlocked)
	}
	return ctx.Err()
}

func (r *Receiver) restoreManifest(ctx context.Context, d record.Hash, p record.ReplicaPolicy, in RestoreInput) (record.ClosureCheckpoint, error) {
	var empty record.ClosureCheckpoint
	h, err := record.NormalAuthorityHash(in.View.Authority)
	if err != nil || h != p.Authority || len(r.cfg.Authority.Volumes) != 1 || len(in.View.Baseline) != 0 {
		return empty, fmt.Errorf("receiver: expected an empty view of the installed single-volume authority")
	}
	m, err := r.readManifest(ctx, d)
	if err != nil {
		return empty, err
	}
	in.Inputs.Authority = r.cfg.Authority
	if err := closure.Verify(m, in.Inputs); err != nil {
		return empty, err
	}
	if err := r.checkSuffix(p, m); err != nil {
		return empty, err
	}
	return m, nil
}

// Read only manifest and decoded range references, one file at a time.
// The bytes consumed here must themselves match, even after readPointer.
func (r *Receiver) restoreImage(ctx context.Context, d record.Hash, m record.ClosureCheckpoint, most uint64) (baseline.Baseline, error) {
	dir := r.installDir(d)
	if most == 0 || most > maxStagePart {
		most = maxStagePart
	}
	read := func(ctx context.Context, a record.ArtifactRef) ([]byte, error) {
		if a.Length > most {
			return nil, fmt.Errorf("receiver: a file of the checkpoint has %d bytes, more than %d: %w", a.Length, most, ErrStagingBlocked)
		}
		data := make([]byte, a.Length)
		if err := readVerified(ctx, r.cfg.Backend, dir+"/"+a.Name, a, data); err != nil {
			return nil, err
		}
		return data, nil
	}
	data, err := read(ctx, m.Baseline)
	if err != nil {
		return baseline.Baseline{}, err
	}
	b, err := baseline.Decode(m, data)
	if err != nil {
		return baseline.Baseline{}, err
	}
	// Version 1 may still own handles or outstanding claims. Close could
	// then refuse to free the private view on a late readback failure.
	if !b.Ranged() {
		return baseline.Baseline{}, fmt.Errorf("receiver: restore requires retired claim ranges: %w", ErrStagingBlocked)
	}
	return b.ClaimsFrom(read), nil
}
