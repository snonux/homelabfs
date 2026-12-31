package normalnode

// The base of an authority that came of a takeover, as a file (task ad5, T14; docs/spec/Takeover/21-a-node-that-comes-back.md, "The
// base"). B and C made that view of their disks, and have it as long as they run. The node that comes back was not there. It takes the
// file from one of them:
//
//	<authority file>.base-<SHA-256 of the successor, 64 hex digits>

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"golang.org/x/sys/unix"
)

const (
	baseInfix     = ".base-"
	baseTempInfix = ".base-new-" // of a write that did not end
	// maxBaseBytes is above all that a view can have: its files are in memory whole.
	maxBaseBytes = 4 << 30
	baseRead     = 1 << 20 // of lookAtBase, from one look at its context to the next
)

var (
	// ErrBaseFile: the base beside the authority file cannot be used. It stays as it is.
	ErrBaseFile = errors.New("normalnode: the base of the successor cannot be used")
	// ErrNoBase: this node does not have what the installed authority began with.
	ErrNoBase = errors.New("normalnode: this node does not have what this authority began with")
)

// WriteBase writes what the installed authority began with. Each node that has it writes the same bytes.
func (n *Node) WriteBase(ctx context.Context, w io.Writer) error {
	hash, ok := n.repl.installedHash()
	k := n.repl.roles.succeeds(hash)
	if !ok || k == nil || k.view == nil {
		return fmt.Errorf("%w, or it came of no takeover, or it has transactions", ErrNoBase)
	}
	return k.view.WriteBase(contextWriter{ctx, w}, hash)
}

// SaveBase puts the base of the installed authority beside its file again, and names what a node needs that comes back: the file of the
// authority and this one. It has been there since I3 (preparation).
func (n *Node) SaveBase(ctx context.Context) ([]string, error) {
	a, hash, ok := n.repl.installed()
	switch {
	case n.takeover == nil:
		return nil, ErrNoTakeover
	case n.takeover.successors == nil:
		return nil, n.takeover.noSuccessor
	}
	if k := n.repl.roles.keptRunsOf(); ok && k != nil && *k == hash {
		return n.saveRuns(ctx, hash)
	}
	if on, _ := a.Runs(); ok && on && !record.FirstAuthority(a) {
		return nil, fmt.Errorf("%w in its store. If it was of the takeover, the log of its daemon says why. The other node that serves since the takeover can write it", ErrNoBase)
	}
	if !ok || n.repl.roles.succeeds(hash) == nil || n.repl.roles.succeeds(hash).view == nil {
		return nil, fmt.Errorf("%w, or it came of no takeover", ErrNoBase)
	}
	return n.saveBase(ctx, hash, n.repl.roles.succeeds(hash))
}

// saveBase puts what the successor hash begins with, k, in the place where a node looks for it that starts again. B and C do it before
// they serve: from then on each of the two disks alone has what no journal of the new epoch says. A base that is there is replaced, by
// the same bytes.
func (n *Node) saveBase(ctx context.Context, hash record.Hash, k *succession) ([]string, error) {
	var raw bytes.Buffer
	if err := k.view.WriteBase(contextWriter{ctx, &raw}, hash); err != nil {
		return nil, err
	}
	s := n.takeover.successors
	if s == nil {
		return nil, n.takeover.noSuccessor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	files := []string{s.path(hash), s.BasePath(hash)}
	if k.restored { // the authority of a rollback is the authority file itself
		files = []string{s.name, s.BasePath(hash), s.StartPath(hash)}
		if _, err := os.Lstat(s.StartPath(hash)); err != nil {
			return nil, fmt.Errorf("the record of the rollback, which is the same file at each node: %w", err)
		}
	} else if _, ok, err := s.load(hash); err != nil || !ok {
		return nil, errors.Join(fmt.Errorf("%w: %s", ErrSuccessorAbsent, s.path(hash)), err)
	}
	if err := s.sweepOf(baseTempInfix); err != nil {
		return nil, err
	}
	switch same, err := holds(s.BasePath(hash), raw.Bytes()); { // as at V1, behind I3: a second one would need the room again
	case err != nil:
		return nil, fmt.Errorf("%w: %s: %w", ErrBaseFile, s.BasePath(hash), err)
	case same:
		return files, errors.Join(s.syncBytes(s.BasePath(hash)), s.syncNames(filepath.Dir(s.name)))
	}
	temp, err := writePrivateTempAs(s.name+baseTempInfix, raw.Bytes(), s.syncFile)
	if err != nil {
		return nil, err
	}
	if err := s.rename(temp, s.BasePath(hash)); err != nil {
		return nil, errors.Join(fmt.Errorf("base: %w", err), os.Remove(temp))
	}
	return files, s.syncNames(filepath.Dir(s.name))
}

// baseSeen is one state of a base file.
type baseSeen struct {
	successor       record.Hash
	dev, ino        uint64
	size            int64
	written, change unix.Timespec
}

type contextWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c contextWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}

// BasePath is the place of the base of that successor.
func (s *SuccessorFiles) BasePath(successor record.Hash) string {
	return s.name + baseInfix + hex.EncodeToString(successor[:])
}

// openBase opens a base for reading, nil if there is none. The caller closes it.
func openBase(path string) (_ *os.File, st unix.Stat_t, err error) {
	f, st, err := openPrivate(path, maxBaseBytes)
	if err != nil {
		err = fmt.Errorf("%w: %s: %w", ErrBaseFile, path, err)
	}
	return f, st, err
}

// openPrivate opens a private file of at most most bytes, nil if there is none.
func openPrivate(path string, most int64) (_ *os.File, st unix.Stat_t, err error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, st, nil
	}
	if err != nil {
		return nil, st, err
	}
	f := os.NewFile(uintptr(fd), path)
	if err = unix.Fstat(fd, &st); err == nil {
		err = checkPrivateUpTo(st, most)
	}
	if err != nil {
		return nil, st, errors.Join(err, f.Close())
	}
	return f, st, nil
}

// lookAtBase reads the base of that successor from the disk now. It takes no lock and syncs nothing, so no step of a takeover waits
// for it: a base is only ever replaced as a whole.
func (s *SuccessorFiles) lookAtBase(ctx context.Context, successor record.Hash) (*nextview.View, error) {
	path := s.BasePath(successor)
	f, st, err := openBase(path)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, fmt.Errorf("%w: %s is gone", ErrNoBase, path)
	}
	defer func() { _ = f.Close() }()
	raw := make([]byte, st.Size)
	for at := 0; at < len(raw); at += baseRead {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(f, raw[at:min(at+baseRead, len(raw))]); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrBaseFile, path, err)
		}
	}
	v, err := nextview.ReadBase(raw, successor)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBaseFile, path, err)
	}
	return v, ctx.Err()
}

// base is the base of that successor, nil if there is none. The file and its name are synced: a person brought it.
func (s *SuccessorFiles) base(successor record.Hash) (*nextview.View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.BasePath(successor)
	f, st, err := openBase(path)
	if f == nil || err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	is := baseSeen{successor, st.Dev, st.Ino, st.Size, st.Mtim, st.Ctim}
	if s.refused != nil && s.refusedBase == is {
		return nil, s.refused // the daemon asks at each tick, and the file can be large
	}
	raw := make([]byte, st.Size)
	if _, err := io.ReadFull(f, raw); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBaseFile, path, err)
	}
	v, err := nextview.ReadBase(raw, successor)
	if err != nil {
		s.refusedBase, s.refused = is, fmt.Errorf("%w: %s: %w", ErrBaseFile, path, err)
		return nil, s.refused
	}
	if err := s.synced(s.syncFile(f)); err != nil {
		return nil, err
	}
	return v, s.syncNames(filepath.Dir(path))
}
