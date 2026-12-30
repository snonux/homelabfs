package segment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNotPublished reports a publication that failed before its rename: the
// name does not exist in the stream directory and may be published again.
var ErrNotPublished = errors.New("origin source file not published under its name")

// OriginSpool is the one directory, beside origin-v3/ and replica-v3/, from
// which files are renamed into stream directories. It is fixed, not
// configured: every open must sync it (syncOriginDirectories), so every
// opener must know it, and no spool file can lie inside a stream.
const OriginSpool = "origin-spool-v3"

// EndedMark begins the name of the mark that a node makes before it removes its journals and copies of an authority that
// is over, as a whole (docs/spec/Transactions/13-what-goes-behind-a-start.md, item 4). The authority's hash follows. Such a
// disk cannot say any more what those journals had.
const EndedMark = "origin-reclaim-v3/ended-"

// syncOriginDirectories makes every name in stream's directory durable before
// an opener exposes it. A rename out of the spool that an earlier lifetime did
// not finish syncing is durable only once both of its parents are; a node
// that never published a file has no spool.
func syncOriginDirectories(ctx context.Context, b Backend, stream record.OriginStream) error {
	if err := b.SyncDir(ctx, OriginDirectory(stream)); err != nil {
		return err
	}
	if err := b.SyncDir(ctx, OriginSpool); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// PublishOriginFile writes data to the synced file temp in OriginSpool,
// renames it into stream's directory under name (refusing to replace an
// existing name) and syncs both directories, so neither a failed write nor a
// crash leaves a torn file in the stream. No other attempt may use temp. An
// identical existing file is accepted. The refusal is Stat then Rename, which
// holds only because the caller is the single writer of the stream.
//
// An error before the rename wraps ErrNotPublished, and the spool file may be
// left behind; an existing file that differs or cannot be read does not. From
// the rename on, the name may hold the complete bytes without being durable:
// a crash can still undo it. The caller must then stop using the source, or
// Reopen it: every open syncs both directories before it exposes a name, also
// in a later lifetime. fail, when set, runs after each step.
func PublishOriginFile(ctx context.Context, b Backend, stream record.OriginStream, name string, data []byte, temp string, fail func(string) error) error {
	if fail == nil {
		fail = func(string) error { return nil }
	}
	if temp == "" || strings.Contains(temp, "/") || path.Clean("/"+temp) != "/"+temp {
		return errors.Join(ErrNotPublished, fmt.Errorf("origin source publish: spool name %q", temp))
	}
	target, tmp := OriginDirectory(stream)+"/"+name, OriginSpool+"/"+temp
	if _, err := b.Stat(ctx, target); err == nil {
		return matchExisting(ctx, b, stream, target, data)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(ErrNotPublished, err)
	}
	if err := makeSpool(ctx, b); err != nil {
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
	return syncOriginDirectories(ctx, b, stream)
}

// makeSpool creates the spool. Its own name is made durable every time, since
// an earlier attempt may have failed to: a rename out of a directory that a
// crash removes could be undone with it.
func makeSpool(ctx context.Context, b Backend) error {
	if err := b.Mkdir(ctx, OriginSpool, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return b.SyncDir(ctx, ".")
}

func matchExisting(ctx context.Context, b Backend, stream record.OriginStream, name string, data []byte) (retErr error) {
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
	return syncOriginDirectories(ctx, b, stream)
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
// published through the spool file temp. A failure before a rename
// (ErrNotPublished) leaves the source usable and the frame unwritten, though
// the rolled instance may already be sealed; any later one poisons it like
// Append, over a directory that still opens.
func (s *OriginSource) AppendSpooled(ctx context.Context, data []byte, temp string) (record.NormalRef, error) {
	return s.append(ctx, data, func(ctx context.Context, name string, data []byte) error {
		return PublishOriginFile(ctx, s.backend, s.stream, name, data, temp, nil)
	}, true)
}

// AnchorsFull reports that one more anchor would make the stream unopenable
// (OriginLimits.Anchors). CompactAnchors makes room.
func (s *OriginSource) AnchorsFull() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.anchorsFull()
}
