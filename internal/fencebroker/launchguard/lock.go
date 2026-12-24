package launchguard

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const (
	lockTries = 50
	lockPause = 100 * time.Millisecond
)

// lockHelper takes the host helper's lock file, so that no inspect, arm, stop
// or observe runs until it is closed. lockf(1), which the helper uses, takes
// the same flock(2) lock. A helper call holds it for a few seconds, so this
// waits up to five. The file is made at installation, never here, and no child
// inherits it: bhyve would keep it for its whole life.
func lockHelper(path string, uid int, sleep func(time.Duration)) (_ *os.File, retErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: helper lock %s: %w", ErrBusy, path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, f.Close())
		}
	}()
	for try := 1; ; try++ {
		if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) || try == lockTries {
			return nil, fmt.Errorf("%w: helper lock %s: %w", ErrBusy, path, err)
		}
		sleep(lockPause)
	}
	var held, named unix.Stat_t
	if err := errors.Join(unix.Fstat(fd, &held), unix.Lstat(path, &named)); err != nil {
		return nil, fmt.Errorf("%w: helper lock: %w", ErrBusy, err)
	}
	mode := uint32(held.Mode)
	if mode&unix.S_IFMT != unix.S_IFREG || int(held.Uid) != uid || mode&0o022 != 0 || held.Dev != named.Dev || held.Ino != named.Ino {
		return nil, fmt.Errorf("%w: helper lock %s has mode %o, owner %d, or was replaced", ErrBusy, path, mode, held.Uid)
	}
	return f, nil
}
