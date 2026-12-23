package apply

import (
	"context"

	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// writeFile puts a foreign file into a progress root.
func writeFile(ctx context.Context, f storage.Filesystem, name string, raw []byte) error {
	return vfs.PublishFile(ctx, f, name+".tmp", name, raw, nil)
}
