package cluster

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/vfs"
)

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
