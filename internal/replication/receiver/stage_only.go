package receiver

import (
	"context"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Volume returns the volume this receiver is bound to.
func (r *Receiver) Volume() record.UUID { return r.vol.Volume }

// StageResync is the staging half of AdvanceResync for a caller that may
// stage but must not install (EM15: a recovery-only emergency peer). It
// starts or resumes the private stage of the policy's checkpoint D, fetching
// only missing parts, and stops at STAGED: it never creates the install
// root, never touches a copy and never writes the root pointer. It returns
// PhaseStaged once STAGED is durable. If the root pointer already names D
// (an earlier AdvanceResync installed it) it changes nothing and returns
// PhaseReplaying.
func (r *Receiver) StageResync(ctx context.Context, rs Resync) (Phase, error) {
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return r.failedPhase(err)
	}
	defer r.resyncMu.Unlock()
	p, err := r.plan(ctx, rs, true)
	if err != nil {
		return r.failedPhase(err)
	}
	if done, err := r.pointsTo(ctx, p.d); err != nil || done {
		if err != nil {
			return PhaseStaging, err
		}
		return PhaseReplaying, nil
	}
	if err := r.stage(ctx, p, rs); err != nil {
		return r.failedPhase(err)
	}
	return PhaseStaged, nil
}
