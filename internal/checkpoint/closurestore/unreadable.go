package closurestore

// Files that the disk cannot give any more (task 9d5, finding B1 of 6c5c). ZFS hands out no
// block whose checksum is wrong, so damage shows there as a read error alone, each time. One
// such error proves nothing. But for a file whose name is the hash of its content the right
// bytes are right whatever the old ones were, so after three failed passes it is written
// again. CURRENT has no such name and is never written for a read error.
//
// Only the read itself counts, of a file that is open and has the store's mode and one
// link. An open that fails says nothing about either.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	// unreadPasses is in how many passes a file must fail to be read.
	unreadPasses = 3
	// maxDamaged bounds the kept copies of a store. A path to the disk that gives other
	// bytes at each read would fill the disk with them.
	maxDamaged = 4
)

// ErrUnreadable is a file that could not be read in unreadPasses passes. A store that heals
// writes it again when it is given the right bytes.
var ErrUnreadable = errors.New("closure store: the disk cannot give the bytes of a file")

var errNoLink = errors.New("the backend makes no second names")

// failedReads counts, for each file, the passes in a row that could not read it. The stores
// of one process hand it on with Known; one of them is open at a time.
type failedReads struct {
	pass  uint64
	files map[string]failedRead
}

type failedRead struct {
	pass   uint64 // the last one that failed
	passes int
}

// NextPass begins another pass of the producer. Failed reads of one pass count once.
func (s *Store) NextPass() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.heal != nil {
		s.heal.reads.pass++
	}
}

// contentNamed reports whether the name of a file fixes its bytes.
func contentNamed(name string) bool {
	return strings.HasPrefix(name, artifactPrefix) || strings.HasPrefix(name, manifestPrefix)
}

// readFailed makes the error of a read of name, and counts it if the disk is the cause.
func (s *Store) readFailed(name string, err error) error {
	err = errors.Join(io.ErrUnexpectedEOF, err)
	if s.heal == nil || !contentNamed(name) || !vfs.Unreadable(err) {
		return err
	}
	r := s.heal.reads
	f := r.files[name]
	if f.passes == 0 || f.pass != r.pass {
		f = failedRead{pass: r.pass, passes: f.passes + 1}
		r.files[name] = f
	}
	if f.passes < unreadPasses {
		return err
	}
	return fmt.Errorf("%w: %s failed in %d passes: %w", ErrUnreadable, name, f.passes, err)
}

// wasRead ends the count of name: all of it was read, or it is a new file.
func (s *Store) wasRead(name string) {
	if s.heal != nil {
		delete(s.heal.reads.files, name)
	}
}

// linkAside keeps the unreadable file name under a second name, and returns that. With two
// links the first one is not taken for the store's file. The rename of the right bytes over
// it ends that; if it does not come, unlinkHalf does.
func (s *Store) linkAside(ctx context.Context, name string) (string, error) {
	l, ok := s.b.(vfs.Linker)
	if !ok {
		return "", errNoLink
	}
	i, err := s.b.Stat(ctx, s.dir+"/"+name)
	if err != nil {
		return "", err
	}
	if err := s.roomAside(ctx); err != nil {
		return "", err
	}
	aside := fmt.Sprintf("%s%s-unread-%x", damagedPrefix, name, i.Identity.File)
	s.heal.half, s.heal.unsettled = aside, true // also if it fails: it may have taken effect
	if err := l.Link(ctx, s.dir+"/"+name, s.dir+"/"+aside); err != nil {
		return "", err
	}
	return aside, nil
}

// unlinkHalf takes the second name of linkAside back if the first one still names the same
// file. If it cannot tell or cannot do it, the next call tries again. Nothing waits for that:
// a file with two links is refused by whoever reads it.
func (s *Store) unlinkHalf(ctx context.Context) {
	if s.heal.half == "" {
		return
	}
	aside := s.dir + "/" + s.heal.half
	i, err := s.b.Stat(ctx, aside)
	if err == nil && i.Links > 1 {
		err = s.b.Unlink(ctx, aside)
	}
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		s.heal.half = ""
	}
}

// unlinkHalves does that for what a crash left, before anything is read. What it cannot list
// it leaves alone: an unreadable file that is kept must not shut the store.
func (s *Store) unlinkHalves(ctx context.Context) error {
	if s.heal == nil {
		return nil
	}
	entries, _ := s.damagedFiles(ctx)
	for _, e := range entries {
		if e.Info.Links > 1 {
			s.heal.half, s.heal.unsettled = e.Name, true
			s.unlinkHalf(ctx)
		}
	}
	return s.ready(ctx)
}

// roomAside refuses one more copy when maxDamaged are there.
func (s *Store) roomAside(ctx context.Context) error {
	kept, err := s.damagedFiles(ctx)
	if err == nil && len(kept) >= maxDamaged {
		err = fmt.Errorf("%d earlier copies are there already", len(kept))
	}
	return err
}

func (s *Store) damagedFiles(ctx context.Context) (out []vfs.Entry, err error) {
	d, err := s.b.OpenDir(ctx, s.dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if strings.HasPrefix(e.Name, damagedPrefix) {
				out = append(out, e)
			}
		}
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}
