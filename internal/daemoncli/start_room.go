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
const plentyFree = 4 << 30

// tightStartFlag lets a person start all the same. The bound is right only for the worst
// case, and whoever has no more space could not reach their data otherwise (review of el5, F3).
// After such a start removes work as well, so that room can be made (gl5, G3): they may use
// what is kept for the commit and the stop (fsservice.Config.TightSpace), also when the start
// itself had just enough.
// It takes away this question and nothing else: every write, sync and check is the same, and
// the running volume keeps the rest of its reserve. No configuration key does it, so no supervisor does.
const tightStartFlag = "start-with-less-space"

// errStartRoom says that a start was refused before it changed anything, for want of space.
var errStartRoom = errors.New("not enough free space for a start")

// checkStartRoom refuses a start that has no room for its new workspace (task el5,
// docs/spec/Durability/05-full-dataset.md). It writes nothing: a start that fails in the middle
// leaves a part of a workspace behind, which stays as evidence (oldworkspaces.go), and has even
// less room next time.
// A journal that does not read is no matter of room: the start itself says what is wrong.
func checkStartRoom(ctx context.Context, c Config, fc fsservice.Config, need startNeed) (err error) {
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
	bytes, readErr := need(ctx, fc)
	if readErr != nil || free >= uint64(bytes) {
		return ctx.Err()
	}
	if c.tightStart {
		slog.Default().Warn("starting with less free space than the start may need, as --"+tightStartFlag+" says", "volume", c.VolumeID, "free_bytes", free, "need_bytes", bytes)
		return nil
	}
	return fmt.Errorf("%w: %s has %d bytes free and a start needs up to %d for a new workspace, so %d more: raise the quota or free space in the pool, and start again; nothing was changed, and all acknowledged data is in the journal. If there is no more space to get: the number is a bound, and a start often takes less. nfs-serve with --%s tries it once, to copy the data out or to remove files. It may run out of space in the middle; then the acknowledged data is still in the journal, but the part of a workspace that it leaves in %s takes space too. If an older build filled this volume and still opens it: files that were cut count here by the largest size they had, as ZFS keeps them without compression, so this build can ask for more. Then more space helps, or the flag, or going on with the older build",
		errStartRoom, c.VolumeDir, free, bytes, uint64(bytes)-free, tightStartFlag, workspacesDir(c))
}

// startNeed is the space that a start may take, by a whole reading of the journal without an error.
type startNeed func(context.Context, fsservice.Config) (int64, error)

// needOnce reads the journal at most once, and not at all if the removal of old workspaces has read
// it in this start: the volume's lock is held from before that to the end of the start, so it is the
// same journal (task 6m5). A reading that failed gives no number, and the next question reads again.
func needOnce(o *oldWorkspaces) startNeed {
	var look *fsservice.JournalLook
	if o != nil {
		look = o.journal
	}
	return func(ctx context.Context, fc fsservice.Config) (int64, error) {
		if look == nil {
			read, err := fsservice.ReadJournal(ctx, fc)
			if err != nil {
				return 0, err
			}
			look = &read
		}
		return look.StartDisk, nil
	}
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
