package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/keptstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// volume-repair-tail (task 9c5, docs/design/Torn-tail-repair.md): cuts half a
// frame off the end of a stopped volume's journal. Without --confirm it only
// says what it would do. What an operator does with it is in the runbook,
// fsservice.TailRunbook; its text quotes the output below.

// repairFailpoints are the test points of the repair, nil outside tests.
var repairFailpoints *failpoint.Registry

// tailStake is what no check can rule out, so the operator has to.
const tailStake = `If this storage ever reported a sync it did not keep, this cut can drop the
last acknowledged writes, and nothing on disk will show it. Check first:
  - the dataset does not have sync=disabled, and zpool status shows no errors;
  - every layer below keeps a flush (bhyve virtual disks: not verified);
  - a kill, a power cut or a write to a full dataset explains the half frame;
  - the log has no failed journal sync. This command cannot know of one;
  - the system log has no memory or disk errors. A whole last frame that such
    an error damaged in several places can look like half a frame.
`

// runRepairTail is the dry run, or with confirm the cut itself.
func runRepairTail(ctx context.Context, c Config, configFile, confirm string, output, stderr io.Writer) (retErr error) {
	if replicationConfig(c).Enabled {
		return &fsservice.TailRefused{Condition: 2, Err: errors.New("the configuration turns replication on; a partner may have accepted the torn frame")}
	}
	lock, v, err := lockForRepair(c)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	fc, err := repairConfig(c, v)
	if err != nil {
		return err
	}
	kept, data, err := keptStore(ctx, c)
	if err != nil {
		return err
	}
	if data != nil {
		defer func() { retErr = errors.Join(retErr, data.Close()) }()
	}
	fc.Logf = func(format string, args ...any) { _, _ = fmt.Fprintf(stderr, format+"\n", args...) }
	source, err := vfs.NewOS(ctx, sourcePath(c))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	fc.Source, fc.Storage.Failpoints = source, repairFailpoints
	if confirm == "" {
		plan, err := fsservice.PlanTailRepair(ctx, fc, kept)
		if err != nil {
			return noTail(output, err)
		}
		return printPlan(output, c, configFile, plan)
	}
	plan, err := fsservice.RepairTail(ctx, fc, kept, confirm)
	if errors.Is(err, segment.ErrCutNotDurable) {
		return fmt.Errorf("NOT done: %w. A power cut could bring the tail back, and the start would refuse it again. "+
			"The tail is kept in %s. Make room in the dataset, then run the command without --confirm again", err, filepath.Join(sourcePath(c), plan.Evidence))
	}
	if err != nil {
		return noTail(output, err)
	}
	_, err = fmt.Fprintf(output, "done: %s was cut from %d to %d bytes, and the cut is durable.\nThe journal ends with frame %d. The %d bytes are kept in\n  %s\nStart the volume as usual; the start checks the journal again.\n%s",
		filepath.Join(sourcePath(c), plan.Segment), plan.Size, plan.Boundary, plan.LastSequence, plan.Size-plan.Boundary, filepath.Join(sourcePath(c), plan.Evidence), onlyCopy(c, plan.Record))
	return err
}

// noTail reports a journal that needs no repair, which is no failure.
func noTail(output io.Writer, err error) error {
	if !errors.Is(err, segment.ErrNoTornTail) {
		return err
	}
	// After ErrCutNotDurable this is the answer too. Writer.logSize then makes the
	// size durable before the first write.
	_, err = fmt.Fprintln(output, "no torn tail: the journal ends with a whole frame. Nothing was changed.\nStart the volume as usual. If an earlier run said \"NOT done\", make room in the dataset first.")
	return err
}

func printPlan(output io.Writer, c Config, configFile string, p fsservice.TailPlan) error {
	source := sourcePath(c)
	_, err := fmt.Fprintf(output, `DRY RUN: nothing was changed.
volume:    %s
journal:   %s
cut:       from %d to %d bytes, which removes the %d bytes of frame %d that are there
tail:      sha256 %s
last kept: frame %d, sha256 %s
evidence:  the removed bytes are first kept in
           %s
           and described in the .json file beside it
checked:   C1 to C6; %s
plan:      %s
%s
%s
To make this cut:
  homelabfs volume-repair-tail --config %s --disposable-validation --confirm %s
`, p.Volume, filepath.Join(source, p.Segment), p.Size, p.Boundary, p.Size-p.Boundary, p.Sequence, p.TailSHA256,
		p.LastSequence, p.LastSHA256, filepath.Join(source, p.Evidence), recordLine(p.Record), p.Digest, onlyCopy(c, p.Record), tailStake, configFile, p.Digest)
	return err
}

func recordLine(r *fsservice.TailRecord) string {
	if r == nil {
		return "C7 and C8: no record evidence, no kept store"
	}
	return fmt.Sprintf("C7 and C8: checkpoint %d of the kept store names frame %d", r.Epoch, r.Through)
}

// onlyCopy warns of the one mistake after which nothing brings the volume back.
func onlyCopy(c Config, r *fsservice.TailRecord) string {
	if r == nil || r.Anchor == 0 { // not the floor: the first trim can be ahead of it
		return ""
	}
	return fmt.Sprintf(`
This volume was trimmed. What was written up to frame %d is in no journal any
more, only in the kept store
  %s
Never remove, move or empty that directory, also if the next start refuses it.
This command only reads it.
`, r.Anchor, filepath.Join(c.VolumeDir, "workspaces", r.Store))
}

// lockForRepair is C1. The lock comes before anything of the volume is read, and
// without the directory syncs of a start: a dry run writes nothing.
func lockForRepair(c Config) (_ *os.File, v volumeIdentity, retErr error) {
	lock, err := flockVolume(c)
	if errors.Is(err, fs.ErrNotExist) {
		_, err = inspectVolume(c) // says what is missing and what to do
		return nil, v, errors.Join(err, fs.ErrNotExist)
	}
	if err != nil {
		return nil, v, &fsservice.TailRefused{Condition: 1, Err: err}
	}
	if v, err = inspectVolume(c); err != nil {
		return nil, v, errors.Join(err, lock.Close())
	}
	return lock, v, nil
}

// repairConfig is what the volume's start would use, with its journal limits.
func repairConfig(c Config, v volumeIdentity) (fsservice.Config, error) {
	n, err := nfsSettingsOf(c)
	if err != nil {
		return fsservice.Config{}, err
	}
	if n == nil {
		return serviceConfig(v)
	}
	fc, err := nfsServiceConfig(v, n.budget)
	fc.DiskReserve = false // a repair opens no service and writes no new data
	return fc, err
}

// keptStore opens the data root of the store that workspaces/REUSE names; without
// that pointer both are nil. What it cannot read or reach is C7: the store may name
// the torn frame.
func keptStore(ctx context.Context, c Config) (*fsservice.KeptStore, *vfs.OS, error) {
	refuse := func(err error) (*fsservice.KeptStore, *vfs.OS, error) {
		return nil, nil, &fsservice.TailRefused{Condition: 7, Err: fmt.Errorf("the kept store cannot be found: %w", err)}
	}
	workspaces := filepath.Join(c.VolumeDir, "workspaces")
	name, err := keptstore.Read(workspaces)
	if err != nil {
		return refuse(err)
	}
	if name == "" {
		return nil, nil, nil
	}
	paths, _ := workspacePaths(c, name)
	for _, dir := range []string{filepath.Join(workspaces, name), paths[2]} {
		if err = privateDir(dir); err != nil {
			return refuse(err)
		}
	}
	data, err := vfs.NewOS(ctx, paths[2])
	if err != nil {
		return refuse(err)
	}
	return &fsservice.KeptStore{Name: name, Data: data}, data, nil
}
