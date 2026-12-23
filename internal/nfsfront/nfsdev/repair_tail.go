package nfsdev

import (
	"context"
	"errors"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// RepairTail cuts half a frame off the end of the journal of the volume in dir
// (task 9c5, docs/design/Torn-tail-repair.md). With an empty confirm it only
// returns the plan. The workspace that the REUSE pointer names is evidence, also
// for a volume that now starts with Reuse off.
func RepairTail(ctx context.Context, dir string, b nfsbudget.Budget, confirm string) (_ fsservice.TailPlan, retErr error) {
	var none fsservice.TailPlan
	v := &Volume{}
	defer func() { retErr = errors.Join(retErr, v.Close()) }()
	if err := v.lockVolume(dir); err != nil {
		if v.lock == nil { // no manifest to lock
			_, state := readManifest(dir)
			return none, errors.Join(err, state)
		}
		return none, &fsservice.TailRefused{Condition: 1, Err: err}
	}
	m, err := readManifest(dir)
	if err != nil {
		return none, err
	}
	c, err := serviceConfig(m)
	if err != nil {
		return none, err
	}
	c.Limits = fsservice.Limits{}
	if err = b.Apply(&c); err != nil {
		return none, err
	}
	kept, err := readReusePointer(dir)
	if err != nil {
		return none, &fsservice.TailRefused{Condition: 7, Err: err}
	}
	source, err := vfs.NewOS(ctx, filepath.Join(dir, "source"))
	if err != nil {
		return none, err
	}
	v.roots = append(v.roots, source)
	c.Source = source
	var data storage.Filesystem
	if kept != "" {
		root, err := vfs.NewOS(ctx, filepath.Join(dir, "workspaces", kept, "data"))
		if err != nil {
			return none, &fsservice.TailRefused{Condition: 7, Err: err}
		}
		v.roots = append(v.roots, root)
		data = root
	}
	if confirm == "" {
		return fsservice.PlanTailRepair(ctx, c, data)
	}
	return fsservice.RepairTail(ctx, c, data, confirm)
}
