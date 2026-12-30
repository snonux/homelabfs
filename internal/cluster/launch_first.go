package cluster

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/vfs"
)

// HasOrdered says whether a lifetime of the control directory dir was recorded by StartOrdered. It only reads.
func HasOrdered(ctx context.Context, dir string) (_ bool, retErr error) {
	d, err := vfs.NewOS(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // no daemon ever started here
	} else if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	if _, err := d.Stat(ctx, orderDir); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// OnlyOrdered says whether first is the only lifetime of the control directory dir and was
// recorded by StartOrdered. It only reads, beside the running lifetime too.
func OnlyOrdered(ctx context.Context, dir string, first Identity) (retErr error) {
	d, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	entries, err := listBounded(ctx, d, orderDir, 1)
	if err != nil {
		return fmt.Errorf("no ordered launch: %w", err)
	}
	name := orderName(1, first.Incarnation)
	if len(entries) != 1 || entries[0].Name != name {
		return errors.New("need exactly one ordered launch, that of this daemon")
	}
	entry, err := orderedEntry(ctx, d, first, Identity{}, 1)
	if err != nil {
		return err
	}
	return matchManifest(ctx, d, orderDir+"/"+name, entry)
}
