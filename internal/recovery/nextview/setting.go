package nextview

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Why the history of an authority cannot be repeated here. Each names the key.
var (
	// ErrSettingUnknown: neither the authority nor a checkpoint of it says the setting. The key
	// of this node is no evidence of what A did.
	ErrSettingUnknown = errors.New("nextview: the setting of all_origin_nameless_end of the old authority is not known")
	// ErrSettingDiffers: this node runs with the other setting.
	ErrSettingDiffers = fmt.Errorf("nextview: all_origin_nameless_end is not what the authority was made with: %w", logicalview.ErrNamelessEnd)
	// ErrSettingContradicts: the authority says one setting and its checkpoint the other.
	ErrSettingContradicts = errors.New("nextview: the old authority and its checkpoint say different settings of all_origin_nameless_end")
	// ErrTransactions: whether the nodes run transactions is not what the authority says, or a view of ordinary writes alone is
	// asked for under one that has them.
	ErrTransactions = errors.New("nextview: what the authority says of transactions is not what this node does")
)

// Setting returns the setting of all_origin_nameless_end that old wrote with. checkpoint is
// what a checkpoint of old says, or nil without one. Either is enough, and if both speak they
// must agree: before the first checkpoint only the authority has it, and an authority that was
// made before it could say so has only the checkpoint.
func Setting(old record.NormalAuthority, checkpoint *bool) (bool, error) {
	on, known := old.NamelessEnd()
	switch {
	case checkpoint == nil && !known:
		return false, ErrSettingUnknown
	case checkpoint == nil:
		return on, nil
	case known && on != *checkpoint:
		return false, fmt.Errorf("%w: %t and %t", ErrSettingContradicts, on, *checkpoint)
	}
	return *checkpoint, nil
}

// CheckStated refuses a node whose key is not what a itself says of its history, or whose runs, whether it is set for
// transactions, is not. A checks it
// before it makes its first view, so that what the authority says is what A does. One that says
// nothing passes: it was made before an authority could say it.
func CheckStated(a record.NormalAuthority, key, runs bool) error {
	if on, known := a.NamelessEnd(); known && on != key {
		return fmt.Errorf("%w: it says %t, and this node has %t", ErrSettingDiffers, on, key)
	}
	return CheckRuns(a, runs)
}

// CheckRuns is the second half of CheckStated, which holds at every node: B keeps what A does in a transaction, and C has its frames.
func CheckRuns(a record.NormalAuthority, runs bool) error {
	on, known := a.Runs()
	switch {
	case known && on != runs:
		return fmt.Errorf("%w: it says %t, and this node has %t", ErrTransactions, on, runs)
	case !known && runs && a.ManifestSHA256 != record.Hash{}:
		return fmt.Errorf("%w: it says something that this build does not know", ErrTransactions)
	}
	return nil
}

// CheckSetting is Setting for a node whose key is set to key, which must be the same.
func CheckSetting(old record.NormalAuthority, checkpoint *bool, key bool) error {
	on, err := Setting(old, checkpoint)
	if err == nil && on != key {
		err = fmt.Errorf("%w: it ran with %t, and this node with %t", ErrSettingDiffers, on, key)
	}
	return err
}
