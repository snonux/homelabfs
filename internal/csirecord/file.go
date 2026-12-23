package csirecord

import (
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"

	"git.buetow.org/homelabfs/internal/vfs"
)

// The record file and the temporary file that replaces it, both directly in
// the store's own directory.
const (
	recordName = "records"
	recordTemp = "records.tmp"
)

// writeRecords replaces the record file: temporary file, file sync, rename,
// directory sync. After an error the durable file is the old or the new one,
// never a part. A started write ignores cancellation.
func writeRecords(ctx context.Context, fs vfs.FS, data []byte) (retErr error) {
	ctx = context.WithoutCancel(ctx)
	f, err := fs.Open(ctx, recordTemp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			retErr = errors.Join(retErr, f.Close())
		}
	}()
	if n, err := f.WriteAt(ctx, data, 0); err != nil || n != len(data) {
		return errors.Join(err, fmt.Errorf("wrote %d of %d record bytes", n, len(data)))
	}
	if err := f.Sync(ctx); err != nil {
		return err
	}
	err, f = f.Close(), nil
	if err != nil {
		return err
	}
	if err := fs.Rename(ctx, recordTemp, recordName); err != nil {
		return err
	}
	return fs.SyncDir(ctx, ".")
}

// ReadStages returns the recorded stages without opening the store: it writes
// nothing and needs no lock. Beside a running daemon the answer can be old the
// moment it is given. Every error means that a stage may exist.
func ReadStages(ctx context.Context, fs vfs.FS) ([]Stage, error) {
	d, err := readRecords(ctx, fs)
	return d.Stages, err
}

// CheckClaim requires the claim to name the volume's recorded stage now, as Readopt does, but
// without opening the store: it writes nothing and needs no lock.
func CheckClaim(ctx context.Context, fs vfs.FS, claims ClaimStore, volume ID) error {
	d, err := readRecords(ctx, fs)
	if err != nil {
		return err
	}
	if claims.clusterID() != d.Cluster {
		return fmt.Errorf("%w: claim store of another cluster", ErrInvalid)
	}
	i, ok := d.find(volume)
	if !ok {
		return ErrNotStaged
	}
	s := &Store{claims: claims, owner: owner{Worker: d.Worker, Store: d.Store}}
	_, err = s.verify(ctx, d.Stages[i])
	return err
}

func readRecords(ctx context.Context, fs vfs.FS) (_ document, retErr error) {
	f, err := fs.Open(ctx, recordName, os.O_RDONLY, 0)
	if errors.Is(err, iofs.ErrNotExist) {
		return document{}, ErrNoRecords
	}
	if err != nil {
		return document{}, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	var data []byte
	for buf := make([]byte, 16<<10); len(data) <= maxRecordBytes; {
		n, err := f.ReadAt(ctx, buf, int64(len(data)))
		data = append(data, buf[:n]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return document{}, err
		}
	}
	return decodeDocument(data)
}
