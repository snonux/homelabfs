package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// An unused normal-journal (review of rc5, N8). replication-serve makes the directory
// before it looks whether the volume trims, so one that is refused there, or killed
// in between, leaves it empty. It must not refuse trim for good.
//
// Empty and without incarnations beside it, it never held a frame: the node records
// its lifetime in incarnations before it writes any. Everything else still counts as
// the data of a replication.
//
// Emptiness alone would open the race of N3 again, because a replication that runs
// can have written nothing yet. So replication-serve locks the directory while it
// runs, and a start with trim removes an empty one under that lock, before it makes
// its own mark.

// emptyDir reports whether path is shown to be a directory with nothing in it.
func emptyDir(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	d, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = d.Close() }()
	_, err = d.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

// lockJournalDir locks the directory at path without waiting. The locked directory is
// the one at path: only a holder of the exclusive lock removes it.
func lockJournalDir(path string, how int) (_ *os.File, retErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, f.Close())
		}
	}()
	if err := unix.Flock(fd, how|unix.LOCK_NB); err != nil {
		return nil, &fs.PathError{Op: "lock", Path: path, Err: err}
	}
	held, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if now, err := os.Lstat(path); err != nil || !os.SameFile(held, now) {
		return nil, errors.Join(fmt.Errorf("%s was replaced meanwhile", path), err)
	}
	return f, nil
}

// dropUnusedJournal removes an empty normal-journal that no replication has open.
// checkTrimData has refused every other one, and rmdir removes no other.
func dropUnusedJournal(c Config) error {
	path := filepath.Join(c.ControlDir, "normal-journal")
	if !present(path) {
		return nil
	}
	f, err := lockJournalDir(path, unix.LOCK_EX)
	if err != nil {
		return fmt.Errorf("trim is set, and a replication may be starting on this node: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err = unix.Rmdir(path); err != nil {
		return errors.Join(replicationData(path), err)
	}
	return nil
}

// openServedJournal is openJournalRoot for a replication that runs: the lock comes
// first, so the root is of the directory that stays. The caller closes both.
func openServedJournal(ctx context.Context, dir string) (*os.File, *vfs.OS, error) {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, nil, err
	}
	lock, err := lockJournalDir(dir, unix.LOCK_SH)
	if err != nil {
		return nil, nil, fmt.Errorf("a start with trim, or homelabfs fence-statement, may be running on this node: start again: %w", err)
	}
	journal, err := openJournalRoot(ctx, dir)
	return lock, journal, err
}

// clearServeSocket removes the admin socket that a killed replication-serve left. Each one holds the shared lock on normal-journal from before it
// makes the socket until it has closed it. So under the exclusive lock there is none that lives, and none starts meanwhile. If
// the lock cannot be had, or there is no such directory, the socket stays and the start is refused.
//
// It comes first in a start: the logs of a takeover list the control directory before admin.Listen does.
func clearServeSocket(c Config) (err error) {
	path := filepath.Join(c.ControlDir, serveAdminSocket)
	if !c.AllOriginAdmin && !c.AllOriginTakeover || !present(path) {
		return nil
	}
	node, err := fsapi.ParseUUID(c.NodeID)
	if err == nil {
		err = cluster.CheckNode(c.ControlDir, node)
	}
	if err != nil {
		return err
	}
	lock, err := lockJournalDir(filepath.Join(c.ControlDir, "normal-journal"), unix.LOCK_EX)
	if err != nil {
		return fmt.Errorf("existing admin socket path preserved: %s: a daemon of this node may be running: %w", path, err)
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	return admin.RemoveStaleSocket(path)
}
