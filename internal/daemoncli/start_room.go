package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/vfs"
)

// plentyFree is more than a start of the largest volume with an NFS budget can need
// (TestPlentyIsEnough). With it nobody reads the journal for the number.
const plentyFree = 1 << 30

// tightStartFlag lets a person start all the same. The bound is right only for the worst
// case, and whoever has no more space could not reach their data otherwise (review of el5, F3).
// It is a way to the data, not to room: removes mostly get NO_SPACE after such a start, because
// the commit and the stop keep theirs (G3).
// It takes away this question and nothing else: every write, sync and check is the same, and
// the running volume keeps its reserve. No configuration key does it, so no supervisor does.
const tightStartFlag = "start-with-less-space"

// errStartRoom says that a start was refused before it changed anything, for want of space.
var errStartRoom = errors.New("not enough free space for a start")

// checkStartRoom refuses a start that has no room for its new workspace (task el5,
// docs/spec/Durability/05-full-dataset.md). It writes nothing: a start that fails in the middle
// leaves a part of a workspace behind, which stays as evidence (oldworkspaces.go), and has even
// less room next time.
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
	if c.tightStart {
		slog.Default().Warn("starting with less free space than the start may need, as --"+tightStartFlag+" says", "volume", c.VolumeID, "free_bytes", free, "need_bytes", need)
		return nil
	}
	return fmt.Errorf("%w: %s has %d bytes free and a start needs up to %d for a new workspace, so %d more: raise the quota or free space in the pool, and start again; nothing was changed, and all acknowledged data is in the journal. If there is no more space to get: the number is a bound, and a start often takes less. nfs-serve with --%s tries it once, to copy the data out: removes are mostly refused then as well. It may run out of space in the middle; then the acknowledged data is still in the journal, but the part of a workspace that it leaves in %s takes space too",
		errStartRoom, c.VolumeDir, free, need, uint64(need)-free, tightStartFlag, workspacesDir(c))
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
