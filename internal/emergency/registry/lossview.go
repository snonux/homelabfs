package registry

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

// LossObserver is the real-registry recovery/loss.Emergency: the loss
// machine reads it before its steps (RC17). Revision is the control
// revision. Member is true in every Active phase for every closure: the
// coordination emergency policy is cluster-wide and a scope's unavailable
// volumes cannot be mapped to closures here, so the observer does not narrow
// by scope (decided 2026-12-13 under the owner's delegation; the owner may
// override). A pending or blocked registry is unreadable, so the step waits.
type LossObserver struct {
	Registry *Registry
}

var _ loss.Emergency = LossObserver{}

// Observe implements loss.Emergency.
func (o LossObserver) Observe(_ context.Context, _ record.UUID) (loss.EmergencyState, error) {
	if o.Registry == nil {
		return loss.EmergencyState{}, errors.New("registry: no emergency registry")
	}
	c, _, err := o.Registry.Current()
	if err != nil {
		return loss.EmergencyState{}, err
	}
	return loss.EmergencyState{Revision: c.Revision, Member: Active(c.Phase)}, nil
}
