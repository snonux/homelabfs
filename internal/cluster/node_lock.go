package cluster

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// nodeLock is the lifetime lock of a control directory: on node.json, and on the directory itself. A person can put another node.json there
// while a daemon hangs, and the lock on the new file would be free. The next launch says that the ones before it are over
// (docs/spec/Takeover/21-a-node-that-comes-back.md), so it may not start beside one.
type nodeLock struct {
	*os.File // node.json
	dir      *os.File
}

// lockNode does not wait. A daemon from before the lock on the directory has the one on node.json.
func lockNode(controlDir string) (_ *nodeLock, retErr error) {
	name := filepath.Join(controlDir, "node.json")
	file, err := openPrivate(name)
	if err != nil {
		return nil, nodeError(name, err)
	}
	l := &nodeLock{File: file}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, l.Close())
		}
	}()
	if err := flock(file); err != nil {
		return nil, err
	}
	fd, err := unix.Open(controlDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: controlDir, Err: err}
	}
	l.dir = os.NewFile(uintptr(fd), controlDir)
	return l, flock(l.dir)
}

func flock(f *os.File) error {
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return &os.PathError{Op: "exclusive node lifecycle: a daemon of this node runs, or another command: lock", Path: f.Name(), Err: err}
	}
	return nil
}

// Close lets the directory go first: whoever gets node.json then finds it free.
func (l *nodeLock) Close() error {
	var err error
	if l.dir != nil {
		err = l.dir.Close()
	}
	return errors.Join(err, l.File.Close())
}
