package coord

// Whether etcd lets a certificate write what a controller writes (ad5, T9d;
// docs/spec/Takeover/18-building-the-controller.md, "9d, the rights").

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// CheckController asks etcd whether this client may write every key that a controller writes
// for volume. It writes nothing: etcd checks the rights of a transaction before its condition, and
// this condition is never true. An etcd without access control lets everybody write, and says so here.
func (c *Client) CheckController(ctx context.Context, volume fsapi.UUID) error {
	if err := c.check(); err != nil {
		return err
	}
	if c.capability != Controller || !volume.Valid() {
		return ErrDenied
	}
	// First a read: only that says that a certificate was refused by TLS.
	if _, err := c.GetPolicy(ctx); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return c.neverWrites(ctx, c.controllerKeys(volume)...)
}

func (c *Client) controllerKeys(volume fsapi.UUID) []string {
	return []string{c.attemptKey(volume), c.reservationKey(volume), c.configurationKey(volume), c.grantKey(volume), c.activationKey(volume), c.withdrawalKey(volume, volume)}
}

// neverWrites is nil if etcd would let this certificate write all of keys. It writes none.
func (c *Client) neverWrites(ctx context.Context, keys ...string) error {
	never := []condition{{c.prefix + "policy", -1}} // no key has a negative revision, and a missing one has 0
	var updates []update
	for _, key := range keys {
		updates = append(updates, update{key, []byte("never written")})
	}
	_, err := c.store.commit(ctx, never, updates)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err == nil {
		err = fmt.Errorf("etcd took a transaction whose condition cannot be true")
	}
	return err
}

// ErrMayWrite: etcd would take a write of a certificate that must write nothing there.
var ErrMayWrite = errors.New("coordination: etcd lets a certificate write that is to write nothing")

// CheckWritesNothing is nil only if etcd itself refuses this certificate each key that a controller writes for volume, the
// policy, and the records of a rollback. That the Client of a daemon refuses every write is another lock, and is not asked. It writes nothing. An
// etcd without access control is an ErrMayWrite, and so is a single right.
func (c *Client) CheckWritesNothing(ctx context.Context, volume fsapi.UUID) error {
	if err := c.check(); err != nil {
		return err
	}
	if !volume.Valid() {
		return ErrDenied
	}
	if _, err := c.GetPolicy(ctx); err != nil && !errors.Is(err, ErrNotFound) {
		return err // as CheckController
	}
	for _, key := range append(c.controllerKeys(volume), c.prefix+"policy", c.lossKey(volume), c.generationKey(volume), c.serialKey()) {
		switch err := c.neverWrites(ctx, key); {
		case err == nil:
			return fmt.Errorf("%w: %s", ErrMayWrite, key)
		case !errors.Is(err, ErrDenied):
			return err
		}
	}
	return nil
}
