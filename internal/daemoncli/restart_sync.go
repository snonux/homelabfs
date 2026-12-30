package daemoncli

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

var errRestartInventory = errors.New("restart: inspected journal inventory changed before report submission")

// LOCAL_VERIFY only reads. After discovery and the durable report intent,
// sync the exact files that pass saw. No copy enters the origin list.
// A partial final file is preserved as evidence, never as a decision.
// The caller keeps the trees private and immutable under the lifetime lock.
func (d *restartDisk) syncReports(ctx context.Context, b segment.Backend, expected []recovery.ReportPrefix) error {
	if len(expected) == 0 || len(d.pending) != 0 || d.local == nil || !slices.Equal(expected, d.origins) {
		return errRestartInventory
	}
	files := restartBudget{Backend: b, listed: d.local}
	for _, name := range slices.Sorted(maps.Keys(d.local)) {
		// This node called each frame up to the floor durable once, and node A relied on it.
		if n, frame := segment.FrameNumber(path.Base(name)); frame && n <= d.floor.At() {
			continue
		}
		if err := files.syncInspected(ctx, name); err != nil {
			return err
		}
	}
	for _, p := range expected {
		if err := b.SyncDir(ctx, segment.OriginDirectory(p.Stream)); err != nil {
			return err
		}
	}
	// Like OpenRollingOriginSource, cover both sides of any unfinished
	// publication rename. The spool is absent on a node that never used it.
	if err := syncReportSpool(ctx, b); err != nil {
		return err
	}
	if err := syncRestartParents(ctx, b, expected); err != nil {
		return err
	}
	return d.confirmReports(ctx, expected)
}

// Only a consistently absent spool excuses ENOENT. A failed sync of
// a directory known to exist is never evidence of durability.
func syncReportSpool(ctx context.Context, b segment.Backend) error {
	_, statErr := b.Stat(ctx, segment.OriginSpool)
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}
	err := b.SyncDir(ctx, segment.OriginSpool)
	if statErr == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, check := b.Stat(ctx, segment.OriginSpool); !errors.Is(check, fs.ErrNotExist) {
		return errors.Join(err, check)
	}
	return ctx.Err()
}

func (b *restartBudget) syncInspected(ctx context.Context, name string) (err error) {
	entry := b.listed[name]
	if entry == nil || !entry.read && entry.info.Size != 0 { // an empty file is never read
		return errRestartInventory
	}
	f, err := b.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	// restartFile compares the entire read with the original digest.
	data := make([]byte, entry.info.Size)
	if len(data) == 0 {
		return f.Sync(ctx)
	}
	if n, err := f.ReadAt(ctx, data, 0); err != nil || n != len(data) {
		return errors.Join(err, errRestartInventory)
	}
	return f.Sync(ctx)
}

// Persist new journal directory names up to the private journal root.
func syncRestartParents(ctx context.Context, b segment.Backend, expected []recovery.ReportPrefix) error {
	seen := make(map[string]bool)
	for _, p := range expected {
		dir := path.Dir(segment.OriginDirectory(p.Stream))
		for dir != "." && !seen[dir] {
			if err := b.SyncDir(ctx, dir); err != nil {
				return err
			}
			seen[dir] = true
			dir = path.Dir(dir)
		}
	}
	return b.SyncDir(ctx, ".")
}

// Do not replace the first pass on a failed retry. Compare every listed
// descriptor and its contents, including seals and verified replica files.
func (d *restartDisk) confirmReports(ctx context.Context, expected []recovery.ReportPrefix) error {
	check := d.again()
	streams, err := check.list(ctx, d.copies.a, d.copies.previous)
	if err != nil {
		return err
	}
	if len(streams) != len(expected) {
		return errRestartInventory
	}
	for i, s := range streams {
		if s != expected[i].Stream {
			return errRestartInventory
		}
		if _, err := check.Scan(ctx, s); err != nil {
			return err
		}
	}
	same := func(a, b *restartEntry) bool { return *a == *b }
	if d.copies.present != check.copies.present || !slices.Equal(check.origins, expected) || !maps.Equal(d.files.opened, check.files.opened) || !maps.EqualFunc(d.files.listed, check.files.listed, same) {
		return errRestartInventory
	}
	return ctx.Err()
}
