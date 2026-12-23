package csihost

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// ErrEndUncertain means that the end of a refused stage may have begun and is not known to
// be complete. The stage is not served meanwhile. The same call finishes it, or the one with
// both statements if the claim needs that by now.
var ErrEndUncertain = errors.New("csihost: the end of the refused stage is not known to be complete; ask again")

// EndRefused ends the stage that got IO because of its claim, on an operator's word: the
// guest has it no longer mounted, and with alone also that no other host has or had a
// stage since. A claim that names the stage again, or is older than it, needs both
// (csirecord.Store.EndRefused). It never makes the export serve; a later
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
	if errors.Is(err, csirecord.ErrBusy) {
		return err // nothing was looked at
	}
	// Also for a claim that was refused: it can have changed after the end began.
	if cur, ok := b.current(); ok && cur.Generation == stage && cur.State != csirecord.Staged {
		return errors.Join(ErrEndUncertain, err)
	}
	return err
}
