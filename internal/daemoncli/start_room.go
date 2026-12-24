package daemoncli

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/vfs"
)

// plentyFree is more than a start of the largest volume with an NFS budget can need
// (TestPlentyIsEnough). With it nobody reads the journal for the number.
const plentyFree = 1 << 30

// errStartRoom says that a start was refused before it changed anything, for want of space.
var errStartRoom = errors.New("not enough free space for a start")

// checkStartRoom refuses a start that has no room for its new workspace (task el5,
// docs/spec/Durability/05-full-dataset.md). It writes nothing: a start that fails in the middle
// leaves a part of a workspace behind, which nobody deletes, and has even less room next time.
// A journal that does not read is no matter of room: the start itself says what is wrong.
func checkStartRoom(ctx context.Context, c Config, fc fsservice.Config) (err error) {
	if !fc.DiskReserve {
		return nil
	}
	source, err := vfs.NewOS(ctx, sourcePath(c))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	free, err := freeForStart(ctx, c)
	if err != nil || free >= plentyFree {
		return err
	}
	fc.Source = source
	need, readErr := fsservice.StartDisk(ctx, fc)
	if readErr != nil || free >= uint64(need) {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %s has %d bytes free and a start needs up to %d for a new workspace, so %d more: raise the quota or free space in the pool, and start again; nothing was changed, and all acknowledged data is in the journal",
		errStartRoom, c.VolumeDir, free, need, uint64(need)-free)
}

// freeForStart is what is free where the workspaces are.
func freeForStart(ctx context.Context, c Config) (uint64, error) {
	root, err := vfs.NewOS(ctx, workspacesDir(c))
	if err != nil {
		return 0, err
	}
	space, err := startSpace(ctx, root)
	return space.Free, errors.Join(err, root.Close())
}

// startSpace is a test's way to another answer.
var startSpace = func(ctx context.Context, root *vfs.OS) (vfs.Space, error) { return root.Space(ctx) }
