package coord

// Whether etcd lets a certificate write what a controller writes (ad5, T9d;
// docs/spec/Takeover/13-building-the-messages.md, "9d, the rights").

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
	never := []condition{{c.prefix + "policy", -1}} // no key has a negative revision, and a missing one has 0
	var keys []update
	for _, key := range []string{c.attemptKey(volume), c.reservationKey(volume), c.configurationKey(volume), c.grantKey(volume), c.activationKey(volume)} {
		keys = append(keys, update{key, []byte("never written")})
	}
	_, err := c.store.commit(ctx, never, keys)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err == nil {
		err = fmt.Errorf("etcd took a transaction whose condition cannot be true")
	}
	return err
}
