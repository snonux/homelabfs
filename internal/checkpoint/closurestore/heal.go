package closurestore

// Healing (task 9d5, slice 6c5c; docs/spec/Checkpoints-W3-producer.md, "Healing"). A
// store never writes over a name that exists, with this one exception, and only if it was
// opened by OpenHealing: a file whose bytes were read and are not what its name says gets
// the right ones. The name fixes them, so nothing else may ever stand there. So does one
// that the disk could not give in three passes (unreadable.go).
//
// It is no proof of damage if a file has another mode or a second link, cannot be opened,
// or is missing. Then nothing changes and the caller gets the error.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	// damagedPrefix begins the names of copies of damaged files, kept for inspection.
	// Nothing reads them.
	damagedPrefix = "damaged-"
	// pieceSize bounds what is held of a file that is only hashed or copied.
	pieceSize = 256 << 10
)

// ErrHealing is what told hears: a damaged file is about to be written again.
var ErrHealing = errors.New("closure store: a damaged file is written again")

// errLength is an artifact of the store's own kind of file, but of a wrong length.
var errLength = errors.New("wrong length")

// Known is what a store learned in its lifetime and a later one of the same process needs
// to open over a damaged manifest or pointer. The zero value knows nothing.
type Known struct {
	opened bool // a store was open, so also "nothing is published" is known
	// next was about to become current when the pointer's rename failed.
	current, previous, next *Checkpoint
	reads                   *failedReads
}

type healer struct {
	Known
	told func(error)
	// unsettled: a healing renamed its file, and the directory is not synced since.
	// Until it is, a crash can bring the damaged file back, so nobody may rest on the
	// right one.
	unsettled bool
	// half is the second name of a file that linkAside made and settle did not look at yet.
	half string
	// renamed is the file that the healing under way replaced. Its count of failed reads
	// was the old file's. It ends when the rename is durable, before anybody reads the new
	// one: until then a crash can bring the old one back.
	renamed string
}

// OpenHealing is Open for a producer that can make damaged files again: Put and Publish
// write over a file with other bytes than its name says, and Mend and Point do so for what
// the store knows itself. known comes from an earlier store of the same process: what
// differs from it is put right here, where Open would refuse. told hears of each damaged
// file before it is replaced. It must not block or call the store.
func OpenHealing(ctx context.Context, b Backend, cluster, closure record.UUID, known Known, told func(error)) (*Store, error) {
	if known.reads == nil {
		known.reads = &failedReads{files: map[string]failedRead{}}
	}
	known.reads.pass++ // a pass opens a store at most once
	return open(ctx, b, cluster, closure, &healer{Known: known, told: told})
}

// Known returns what the store knows, also when it is closed or uncertain.
func (s *Store) Known() Known {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.heal == nil {
		return Known{}
	}
	k := s.heal.Known
	k.opened = true
	return k
}

// Mend puts the right bytes under the names of the current manifest and of the one before
// it, as far as they were read whole once. It writes nothing for a whole file.
func (s *Store) Mend(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil || s.heal == nil {
		return err
	}
	for _, c := range []*Checkpoint{s.heal.previous, s.heal.current} {
		if c == nil {
			continue
		}
		if err := s.mend(ctx, manifestName(c.Digest), c.Object); err != nil {
			return err
		}
	}
	return nil
}

// Point is Named, and a store that heals writes a damaged pointer again. The caller has
// proven the files of the current checkpoint before.
func (s *Store) Point(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	err := s.named(ctx)
	if s.heal == nil || !errors.Is(err, ErrCorrupt) {
		return err
	}
	p, err := s.pointed(ctx)
	if _, err = s.rightPointer(ctx, p, err); err != nil {
		return err
	}
	return s.named(ctx)
}

// rightPointer judges the pointer p, or the error err of reading it, by what is known. A
// damaged one is replaced, and so is that of the checkpoint before, which a disk shows
// that lost a write. One that names a checkpoint nobody here knows, or another closure, is
// somebody's: it stays, and is refused.
func (s *Store) rightPointer(ctx context.Context, p pointer, err error) (pointer, error) {
	k := s.heal.Known
	right := s.pointerTo(k.current)
	switch {
	case err != nil && (!errors.Is(err, ErrCorrupt) || errors.Is(err, errForeign)):
		return p, err
	case err == nil && (p == right || k.next != nil && p == s.pointerTo(k.next)):
		return p, nil
	case err == nil && p != s.pointerTo(k.previous):
		return p, fmt.Errorf("%w: the pointer names a checkpoint that this lifetime does not know", ErrCorrupt)
	}
	return right, s.mend(ctx, pointerName, right.encode())
}

// loadKnown is load, and a damaged manifest that is known is put right first.
func (s *Store) loadKnown(ctx context.Context, d record.Hash) (Checkpoint, error) {
	c, err := s.load(ctx, d)
	if s.heal == nil || !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrUnreadable) {
		return c, err
	}
	for _, k := range []*Checkpoint{s.heal.current, s.heal.next} {
		if k != nil && k.Digest == d {
			if err := s.mend(ctx, manifestName(d), k.Object); err != nil {
				return c, err
			}
			return s.load(ctx, d)
		}
	}
	return c, err
}

// advance makes c current, and remembers the one before it.
func (s *Store) advance(c *Checkpoint) {
	s.current = c
	h := s.heal
	if h == nil {
		return
	}
	if h.current == nil || h.current.Digest != c.Digest {
		h.previous = h.current
	}
	h.current, h.next = c, nil
}

// ready is asked first by every call that reads or writes the disk.
func (s *Store) ready(ctx context.Context) error {
	if s.err != nil || s.heal == nil || !s.heal.unsettled {
		return s.err
	}
	return s.settle(ctx)
}

func (s *Store) settle(ctx context.Context) error {
	s.unlinkHalf(ctx)
	if err := s.b.SyncDir(ctx, s.dir); err != nil {
		return fmt.Errorf("closure store: a healed file is not durable yet: %w", err)
	}
	s.wasRead(s.heal.renamed)
	s.heal.renamed, s.heal.unsettled = "", s.heal.half != ""
	return nil
}

// mend makes the existing file name hold data, which the caller has checked against the
// name. A failure leaves the damaged file or the right one, never none, and both may be
// there: so the store stays usable, unlike after the rename of a new file.
func (s *Store) mend(ctx context.Context, name string, data []byte) error {
	sum, size, unread := s.sum(ctx, name)
	if unread != nil && !errors.Is(unread, ErrUnreadable) {
		return unread
	}
	if unread == nil && size == int64(len(data)) && sum == sha256.Sum256(data) {
		return nil
	}
	// First the right bytes: the copy of the damaged ones must not take their room.
	temp, err := s.spool(ctx, data)
	if err != nil {
		return err
	}
	s.keep(ctx, name, sum, size, unread)
	if err := ctx.Err(); err != nil {
		_ = s.b.Unlink(context.WithoutCancel(ctx), temp)
		return err
	}
	ctx = context.WithoutCancel(ctx)
	s.heal.unsettled = true // also after a failed rename: it may have taken effect
	if err := s.b.Rename(ctx, temp, s.dir+"/"+name); err != nil {
		_ = s.b.Unlink(ctx, temp)
		return fmt.Errorf("closure store: %s stays damaged: %w", name, err)
	}
	s.heal.renamed = name
	return s.settle(ctx)
}

// keep keeps the damaged file name for inspection if it can, and tells of it. unread is the
// error of its read if the disk does not give its bytes: only the file itself can be kept.
func (s *Store) keep(ctx context.Context, name string, sum record.Hash, size int64, unread error) {
	var kept, what string
	var err error
	if unread != nil {
		what = unread.Error()
		kept, err = s.linkAside(ctx, name)
	} else {
		what = fmt.Sprintf("%s had %d bytes with the hash %x", name, size, sum)
		kept, err = s.setAside(ctx, name, sum)
	}
	if err != nil {
		kept = "nothing: " + err.Error()
	}
	if s.heal.told != nil {
		s.heal.told(fmt.Errorf("%w: %s; kept of it is %s", ErrHealing, what, kept))
	}
}

// setAside copies the damaged file name, whose bytes have the hash sum, and returns the
// name of the copy. Each damage is kept once, however often its healing is tried.
func (s *Store) setAside(ctx context.Context, name string, sum record.Hash) (string, error) {
	aside := damagedPrefix + name + "-" + hex.EncodeToString(sum[:8])
	if _, err := s.b.Stat(ctx, s.dir+"/"+aside); !errors.Is(err, fs.ErrNotExist) {
		return aside, err
	}
	if err := s.roomAside(ctx); err != nil {
		return "", err
	}
	temp, err := s.spoolFrom(ctx, func(f vfs.File) error {
		return s.pieces(ctx, name, func(p []byte, at int64) error { return writeAll(ctx, f, p, at) })
	})
	if err != nil {
		return "", err
	}
	if err := s.b.Rename(ctx, temp, s.dir+"/"+aside); err != nil {
		_ = s.b.Unlink(context.WithoutCancel(ctx), temp)
		return "", err
	}
	return aside, s.b.SyncDir(ctx, s.dir)
}

// sum reads all of the private file name and returns the hash and the number of its bytes.
func (s *Store) sum(ctx context.Context, name string) (sum record.Hash, size int64, err error) {
	h := sha256.New()
	err = s.pieces(ctx, name, func(p []byte, _ int64) error {
		size += int64(len(p))
		_, err := h.Write(p)
		return err
	})
	copy(sum[:], h.Sum(nil))
	return sum, size, err
}

// pieces hands the bytes of the private file name to do, part by part.
func (s *Store) pieces(ctx context.Context, name string, do func(p []byte, at int64) error) (retErr error) {
	f, info, err := s.openPrivate(ctx, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	size := info.Size
	if size > MaxArtifact {
		return fmt.Errorf("%w: %s has %d bytes", ErrCorrupt, name, size)
	}
	buf := make([]byte, min(size, pieceSize))
	for at := int64(0); at < size; at += int64(len(buf)) {
		buf = buf[:min(size-at, int64(len(buf)))]
		if n, err := f.ReadAt(ctx, buf, at); n != len(buf) {
			return s.readFailed(name, err)
		}
		if err := do(buf, at); err != nil {
			return err
		}
	}
	s.wasRead(name)
	return nil
}
