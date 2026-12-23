package csihost

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// ErrEndUncertain means that the end of a refused stage may have begun and is not known to
// be complete. The stage is not served meanwhile, and the same call finishes it.
var ErrEndUncertain = errors.New("csihost: the end of the refused stage is not known to be complete; ask again")

// EndRefused ends the stage that got IO because of its claim, on an operator's word: the
// guest has it no longer mounted, and with alone also that no other host has or had a
// stage since (csirecord.Store.EndRefused). It never makes the export serve; a later
// Stage does, if the claim is free by then. A stage that has ended already is no error.
// The operator's word does not prove that nothing of the old mount is on its way, so the
// export is closed as after a guest's end (revokeAll).
func (b *Backend) EndRefused(ctx context.Context, stage uint64, alone bool) error {
	err := b.step(func() error { return b.c.Records.EndRefused(ctx, b.c.Volume, stage, alone, b.revokeAll) })
	if err == nil {
		b.c.Log.Warn("an operator ended the stage that got IO because of its claim", "volume", b.c.Volume.String(), "stage", stage, "claim_released_if_it_named_the_stage", alone)
		return nil
	}
	if errors.Is(err, csirecord.ErrFailed) || errors.Is(err, errBroken) {
		return errors.Join(ErrEndUncertain, err)
	}
	// Neither of these began or continued anything.
	if errors.Is(err, csirecord.ErrClaimNamed) || errors.Is(err, csirecord.ErrBusy) {
		return err
	}
	if cur, ok := b.current(); ok && cur.Generation == stage && cur.State != csirecord.Staged {
		return errors.Join(ErrEndUncertain, err)
	}
	return err
}
