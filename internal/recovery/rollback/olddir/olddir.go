// Package olddir works on the control directory of a node whose daemon is stopped and that a rollback leaves behind: it says what is there
// (State), shuts it for good (Shut, L3) and retires its promises (Retire, first in L7). See docs/design/Rollback-in-the-daemon.md.
package olddir

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrUnread: something there cannot be read whole, or this version does not know it. It can hide anything, so there is no statement.
var ErrUnread = errors.New("the old control directory cannot be read as a whole")

const journalName = "normal-journal"

// Dir is an old directory as the configuration of its node names it.
type Dir struct {
	Control   string // the control directory; the journals are in normal-journal there
	Authority string // the path of the authority file, there or elsewhere
	// Named are the other files that the configuration names: itself, keys, certificates. Those in Control are no data of the daemon. They are
	// neither read nor in the digest.
	Named                 []string
	Cluster, Node, Volume record.UUID
	// Shorter says what the journals lack of what the node noted at its last clean stop, or nothing.
	Shorter func() (string, error)
	// Waits: the daemon is one that begins with the files of a rollback, and has no authority until the last step of that.
	Waits bool
	// Emergency: the registry of this host has more than its enrolment. It lies outside of Control.
	Emergency bool
}

// Held is a Dir under both locks that a daemon of the node takes, so none runs and none starts before Close.
type Held struct {
	d       Dir
	stopped *cluster.Stopped
	lock    io.Closer // of the journals
	control *vfs.OS
	journal *vfs.OS

	step func(string) error // of a test: it runs behind each write
}

// Hold takes the locks and changes nothing. It refuses at once while a daemon, or a command that needs a stopped one, has either.
func Hold(ctx context.Context, d Dir) (_ *Held, retErr error) {
	h := &Held{d: d, step: func(string) error { return nil }}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, h.Close())
		}
	}()
	var err error
	if h.stopped, err = cluster.HoldStopped(d.Control, d.Node); err != nil {
		return nil, err
	}
	if h.control, err = vfs.NewOS(ctx, d.Control); err != nil {
		return nil, err
	}
	name := filepath.Join(d.Control, journalName)
	if info, err := os.Lstat(name); err != nil || !info.IsDir() {
		return nil, errors.Join(fmt.Errorf("%w: %s is no directory. Is its dataset mounted?", ErrUnread, name), err)
	}
	if h.lock, err = h.control.LockDir(ctx, journalName); err != nil {
		return nil, fmt.Errorf("replication runs on this node, or a command that repairs its journals; stop it first: %w", err)
	}
	h.journal, err = vfs.NewOS(ctx, name)
	return h, err
}

// Close releases the locks.
func (h *Held) Close() (err error) {
	if h.journal != nil {
		err = h.journal.Close()
	}
	if h.lock != nil {
		err = errors.Join(err, h.lock.Close())
	}
	if h.control != nil {
		err = errors.Join(err, h.control.Close())
	}
	if h.stopped != nil {
		err = errors.Join(err, h.stopped.Close())
	}
	return err
}
