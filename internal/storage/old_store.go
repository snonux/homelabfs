package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrNoIndex says that a data root has no index with a checkpoint in it: nothing was ever
// committed there.
var ErrNoIndex = errors.New("no committed index")

// LastOperation is the ID of the last operation that the index in data has committed, false for
// an index with none. The store must be one without Trim that nobody uses: it is opened to read
// only, and nothing in it changes.
func LastOperation(ctx context.Context, data Filesystem) (id fsapi.UUID, some bool, err error) {
	host, ok := data.(interface{ HostPath() string })
	if !ok || host.HostPath() == "" {
		return id, false, errors.New("the index cannot be read on this backend")
	}
	if info, err := data.Stat(ctx, indexFile); errors.Is(err, fs.ErrNotExist) || err == nil && info.Size == 0 {
		return id, false, ErrNoIndex
	} else if err != nil {
		return id, false, err
	}
	// A page that was never written may end bbolt with a panic.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", index.ErrCorrupt, p)
		}
	}()
	ix, err := index.OpenBolt(filepath.Join(host.HostPath(), indexFile), index.BoltOptions{Layout: index.V2, ReadOnly: true})
	if err != nil {
		return id, false, err
	}
	defer func() { err = errors.Join(err, ix.Close()) }()
	err = ix.View(func(r index.Reader) error {
		raw, ok, err := r.Get(index.Meta, index.StateKey)
		if err != nil || !ok {
			return errors.Join(err, ErrNoIndex)
		}
		c, err := index.DecodeCheckpoint(raw)
		if err != nil || c.Totals.Receipts == 0 {
			return err
		}
		// Without Trim the receipts are those of the slots from 1 on, so the last has their number.
		raw, ok, err = r.Get(index.Receipts, index.SlotKey(c.Totals.Receipts))
		if err != nil || !ok {
			return errors.Join(err, fmt.Errorf("%w: the last receipt is missing", index.ErrCorrupt))
		}
		receipt, err := index.DecodeReceipt(raw)
		id, some = receipt.ID, err == nil
		return err
	})
	return id, some, err
}

// SyncIndex makes the index in data durable, which a store without Reuse does not do.
func SyncIndex(ctx context.Context, data Filesystem) error {
	f, err := data.Open(ctx, indexFile, 0, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(ctx), f.Close())
}

// Allocations calls visit with the allocation of each object that has a directory in data,
// also of those that no index names yet.
func Allocations(ctx context.Context, data vfs.Discovery, visit func(fsapi.UUID) error) error {
	return eachName(ctx, data, "objects", func(group string) error {
		return eachName(ctx, data, "objects/"+group, func(name string) error {
			id, err := fsapi.ParseUUID(name)
			if err != nil {
				return fmt.Errorf("objects/%s/%s: %w", group, name, err)
			}
			return visit(id)
		})
	})
}

func eachName(ctx context.Context, data vfs.Discovery, dir string, visit func(string) error) error {
	d, err := data.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	for {
		page, readErr := d.ReadDir(ctx, 64)
		for _, e := range page {
			if err := visit(e.Name); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
