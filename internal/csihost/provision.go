package csihost

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csirecord"
)

var (
	// ErrClaimLost means that the volume has no claim but had one: this host's
	// records show a stage of it. A new claim would be free while a guest may still
	// have the volume mounted, so an operator must find out what became of the old.
	ErrClaimLost = errors.New("csihost: the volume's claim is lost, not missing for the first time")
	// ErrUncertain means that the claim was written without an answer.
	ErrUncertain = errors.New("csihost: it is not known whether the claim was made; ask again")
)

// Provision makes the volume's first claim, a free one. If there is a claim, in
// whatever state, it changes nothing and returns that one. It looks only at this
// host's records: that no other host ever staged the volume is the caller's word.
func (b *Backend) Provision(ctx context.Context) (c csirecord.Claim, created bool, err error) {
	writing := false
	defer func() {
		if writing && errors.Is(err, errBroken) { // a panic during or after the write
			err = errors.Join(ErrUncertain, err)
		}
	}()
	err = b.step(func() error {
		if _, _, failed, _ := b.view(); failed {
			return csirecord.ErrFailed
		}
		r, err := csirecord.ReadClaim(ctx, b.c.Claims, b.c.Volume)
		if !errors.Is(err, csirecord.ErrNoClaim) {
			c = r.Claim
			if err != nil {
				err = fmt.Errorf("the claim store did not give the claim, and nothing was written: %w", err)
			}
			return err
		}
		if last := b.c.Records.LastStage(); last != 0 {
			return fmt.Errorf("%w: stage %d was recorded here (also of another volume, if this record directory served one before)", ErrClaimLost, last)
		}
		writing = true
		// The write needs the key to be absent still, so it never replaces a claim.
		switch err := csirecord.ProvisionClaim(ctx, b.c.Claims, b.c.Volume); {
		case err == nil:
			created = true
			c = csirecord.Claim{Volume: b.c.Volume}
			return nil
		case errors.Is(err, coord.ErrConflict):
			r, err := csirecord.ReadClaim(ctx, b.c.Claims, b.c.Volume)
			c = r.Claim
			if err != nil {
				err = fmt.Errorf("another call made a claim, and the claim store did not give it: %w", err)
			}
			return err
		case errors.Is(err, coord.ErrDenied):
			return err
		default:
			return errors.Join(ErrUncertain, err)
		}
	})
	return c, created, err
}
