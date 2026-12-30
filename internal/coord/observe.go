package coord

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Observation is what one linearizable read finds for a volume: its latest
// allocation and its activation, nil where the store has none. It was true
// when the store answered and says nothing about any later moment; it admits,
// fences and closes nothing. Store is etcd's own ID of the cluster that answered,
// which an etcd set up anew does not share; the memory backend has none, 0.
type Observation struct {
	Store      uint64
	Grant      *Allocation
	Activation *ActivationRecord
}

// Observe reads the allocation and the activation of volume at one revision, in
// one call that the client library does not repeat. It needs a quorum.
func (c *Client) Observe(ctx context.Context, volume fsapi.UUID) (Observation, error) {
	if err := c.check(); err != nil {
		return Observation{}, err
	}
	if !volume.Valid() {
		return Observation{}, ErrDenied
	}
	values, err := c.store.read(ctx, false, c.grantKey(volume), c.activationKey(volume))
	if err != nil {
		return Observation{}, err
	}
	return c.observation(values[0], values[1], volume)
}

func (c *Client) observation(grant, activation value, volume fsapi.UUID) (Observation, error) {
	o := Observation{Store: grant.cluster}
	if grant.revision != 0 {
		a, err := c.allocation(grant, volume)
		if err != nil {
			return Observation{}, err
		}
		o.Grant = &a
	}
	if activation.revision != 0 {
		a, err := c.activation(activation, volume)
		if err != nil {
			return Observation{}, err
		}
		o.Activation = &a
	}
	return o, nil
}

// AnswersLocally asks for any answer of one member, which it gives without a
// quorum. What the member holds may be stale, so nothing of it is returned.
func (c *Client) AnswersLocally(ctx context.Context, volume fsapi.UUID) error {
	if err := c.check(); err != nil {
		return err
	}
	if !volume.Valid() {
		return ErrDenied
	}
	_, err := c.store.read(ctx, true, c.grantKey(volume))
	return err
}
