package coord

// The record of a withdrawn fence request (ad5, T13; Takeover.md P7, third condition;
// docs/spec/Coordination.md, "Withdrawals").

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Withdrawal is the withdrawals/<volume>/<node> value: the last FENCE_REQUEST_WITHDRAWN of that
// node which the controller recorded. It opens the gate of that one request of that one launch, and
// proves nothing to anybody else.
type Withdrawal struct {
	Format          uint64
	Cluster, Volume fsapi.UUID
	Node            Launch
	Authority       string
	Request         uint64 // ordinal of the FENCE_REQUESTED in the node's log
	Ordinal         uint64 // ordinal of its withdrawal there
}

// WithdrawalRecord is a withdrawal and its modification revision.
type WithdrawalRecord struct {
	Withdrawal Withdrawal
	Revision   int64
}

// GateLook is what the gate of a serving node needs of etcd, all at one revision: a reservation
// writes no grant, so the grant alone hides an attempt that began. Revision is the store's own.
type GateLook struct {
	Observation
	Revision    int64
	Reservation *ReservationRecord
	Withdrawal  *WithdrawalRecord // of the node that asks
}

// GateLook reads all of it in one call that the client library does not repeat. It needs a quorum.
func (c *Client) GateLook(ctx context.Context, volume, node fsapi.UUID) (GateLook, error) {
	if err := c.check(); err != nil {
		return GateLook{}, err
	}
	if !volume.Valid() || !node.Valid() {
		return GateLook{}, ErrDenied
	}
	values, err := c.store.read(ctx, false, c.grantKey(volume), c.activationKey(volume), c.reservationKey(volume), c.withdrawalKey(volume, node))
	if err != nil {
		return GateLook{}, err
	}
	look := GateLook{Revision: values[0].observed}
	if look.Observation, err = c.observation(values[0], values[1], volume); err != nil {
		return GateLook{}, err
	}
	if v := values[2]; v.revision != 0 {
		r, err := c.reservation(v, volume)
		if err != nil {
			return GateLook{}, err
		}
		look.Reservation = &r
	}
	if v := values[3]; v.revision != 0 {
		w, err := c.withdrawal(v, volume, node)
		if err != nil {
			return GateLook{}, err
		}
		look.Withdrawal = &w
	}
	return look, nil
}

// RecordWithdrawal records w if the store still holds exactly what look found: an attempt that was
// reserved or activated since is an ErrConflict, and nothing is written. To record w again changes
// nothing. After a lost answer the caller looks again: w is there or it is not. Under a loss_hold
// it is refused as beside every other attempt that runs: the reservation is then that of the
// rollback, which the activation names only from its L7 on.
func (c *Client) RecordWithdrawal(ctx context.Context, look GateLook, w Withdrawal) error {
	if err := c.check(); err != nil {
		return err
	}
	if c.capability != Controller || !w.validFor(c.cluster, w.Volume, w.Node.Node) {
		return ErrDenied
	}
	if look.Grant == nil || look.Activation == nil || look.Activation.Activation.Volume != w.Volume || look.Activation.Activation.Authority != w.Authority {
		return fmt.Errorf("%w: etcd does not name the authority of this withdrawal", ErrConflict)
	}
	if r := look.Reservation; r != nil && r.Reservation.Attempt != look.Activation.Activation.Attempt {
		return fmt.Errorf("%w: attempt %s has reserved volume %s", ErrConflict, r.Reservation.Attempt, w.Volume)
	}
	var reserved, before int64
	if look.Reservation != nil {
		reserved = look.Reservation.Revision
	}
	if look.Withdrawal != nil {
		if look.Withdrawal.Withdrawal == w {
			return nil
		}
		before = look.Withdrawal.Revision
	}
	data, err := encodeBounded(w, maxClosureKeyBytes)
	if err != nil {
		return err
	}
	key := c.withdrawalKey(w.Volume, w.Node.Node)
	_, err = c.store.commit(ctx, []condition{{c.grantKey(w.Volume), look.Grant.Revision}, {c.activationKey(w.Volume), look.Activation.Revision},
		{c.reservationKey(w.Volume), reserved}, {key, before}}, []update{{key, data}})
	return err
}

func (c *Client) withdrawalKey(volume, node fsapi.UUID) string {
	return c.prefix + "withdrawals/" + volume.String() + "/" + node.String()
}

func (c *Client) withdrawal(v value, volume, node fsapi.UUID) (WithdrawalRecord, error) {
	var w Withdrawal
	if err := decodeBounded(v, maxClosureKeyBytes, &w); err != nil {
		return WithdrawalRecord{}, err
	}
	if !w.validFor(c.cluster, volume, node) {
		return WithdrawalRecord{}, fmt.Errorf("invalid stored withdrawal")
	}
	return WithdrawalRecord{Withdrawal: w, Revision: v.revision}, nil
}

func (w Withdrawal) validFor(cluster, volume, node fsapi.UUID) bool {
	return w.Format == 1 && w.Cluster == cluster && cluster.Valid() && w.Volume == volume && volume.Valid() &&
		w.Node.Node == node && node.Valid() && w.Node.Incarnation.Valid() && validHash(w.Authority) && w.Request > 0 && w.Ordinal > w.Request
}
