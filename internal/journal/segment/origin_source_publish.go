package segment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNotPublished reports a publication that failed before its rename: the
// stream directory is unchanged and the name may be published again.
var ErrNotPublished = errors.New("origin source file not published; stream directory unchanged")

// Spool says where a file of a stream directory is prepared: Dir is an
// existing private directory on the stream's backend, outside every stream
// directory, and Temp a file name in it that no other attempt uses.
type Spool struct{ Dir, Temp string }

// PublishOriginFile writes data to a synced spool file, renames it into
// stream's directory under name (refusing to replace an existing name) and
// syncs both directories, so neither a failed write nor a crash leaves a torn
// file in the stream. An identical existing file is accepted. The refusal is
// Stat then Rename, which holds only because the caller is the single writer
// of the stream. Before the rename every error wraps ErrNotPublished and the
// spool file may be left behind; after it the name holds the complete bytes,
// but may not be durable. fail, when set, runs after each step.
func PublishOriginFile(ctx context.Context, b Backend, stream record.OriginStream, name string, data []byte, spool Spool, fail func(string) error) error {
	if fail == nil {
		fail = func(string) error { return nil }
	}
	dir := OriginDirectory(stream)
	target, tmp := dir+"/"+name, spool.Dir+"/"+spool.Temp
	if _, err := b.Stat(ctx, target); err == nil {
		return matchExisting(ctx, b, dir, target, data)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(ErrNotPublished, err)
	}
	if err := writeSynced(ctx, b, tmp, data); err != nil {
		return errors.Join(ErrNotPublished, err)
	}
	if err := fail("tmp:" + name); err != nil {
		return errors.Join(ErrNotPublished, err)
	}
	if err := b.Rename(ctx, tmp, target); err != nil {
		return err // whether it happened is unknown
	}
	if err := fail("link:" + name); err != nil {
		return err
	}
	// A rename across directories is durable only once both parents are
	// synced; until then a crash may undo it.
	if err := b.SyncDir(ctx, dir); err != nil {
		return err
	}
	return b.SyncDir(ctx, spool.Dir)
}

func matchExisting(ctx context.Context, b Backend, dir, name string, data []byte) (retErr error) {
	f, err := b.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	got := make([]byte, len(data)+1)
	n, err := f.ReadAt(ctx, got, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if string(got[:n]) != string(data) {
		return fmt.Errorf("origin source publish: %s differs: %w", name, ErrCorrupt)
	}
	return b.SyncDir(ctx, dir)
}

// writeSynced creates name exclusively, writes data and syncs the file.
func writeSynced(ctx context.Context, b Backend, name string, data []byte) (retErr error) {
	f, err := b.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	n, err := f.WriteAt(ctx, data, 0)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return f.Sync(ctx)
}

// AppendSpooled is Append for a writer that must not leave a torn tail (the
// trim's release frame): the frame, and the seal of an instance it rolls, are
// published through spool. A failure before a rename (ErrNotPublished) leaves
// the source usable and the frame unwritten; any later one poisons it like
// Append, over a directory that still opens.
func (s *OriginSource) AppendSpooled(ctx context.Context, data []byte, spool Spool) (record.NormalRef, error) {
	return s.append(ctx, data, func(ctx context.Context, name string, data []byte) error {
		return PublishOriginFile(ctx, s.backend, s.stream, name, data, spool, nil)
	})
}

// AnchorsFull reports that one more anchor would make the stream unopenable
// (maxOriginAnchors; anchors are never removed).
func (s *OriginSource) AnchorsFull() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.anchors) >= s.maxAnchors
}
