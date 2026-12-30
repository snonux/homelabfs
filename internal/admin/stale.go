package admin

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// RemoveStaleSocket removes the admin socket that a process left at path when it was killed or lost its power. Without that the next
// start is refused until a person does it.
//
// The caller must hold a lock that every process which makes a socket at path keeps from before the bind until its socket is closed.
// That lock is what shows that the socket belongs to no living process. That nothing listens there is only looked at beside it: FreeBSD
// refuses a connection to a busy listener as well, and a process between bind and listen refuses too.
//
// Everything else at path stays and is an error: no socket, another owner or mode, a directory that is not private, or an answer.
func RemoveStaleSocket(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := privateParent(path); err != nil {
		return fmt.Errorf("existing admin socket path preserved: %w", err)
	}
	return removeStale("admin", path, 0o600)
}

// removeStale is RemoveStaleSocket in a directory that was checked. The mode is the one that Listen gives, exactly.
func removeStale(kind, path string, mode uint32) error {
	why := func(err error) error {
		return fmt.Errorf("existing %s socket path preserved: %s: %w. Make sure that no process has it, remove it and start again", kind, path, err)
	}
	var st, now unix.Stat_t
	if err := unix.Lstat(path, &st); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return why(err)
	}
	if uint32(st.Mode) != unix.S_IFSOCK|mode || st.Uid != uint32(os.Geteuid()) {
		return why(fmt.Errorf("not a socket of the daemon uid with mode %#o", mode))
	}
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err == nil {
		return why(errors.Join(errors.New("a process answers there"), conn.Close()))
	}
	if !errors.Is(err, unix.ECONNREFUSED) {
		return why(err)
	}
	if err := unix.Lstat(path, &now); err != nil || now.Dev != st.Dev || now.Ino != st.Ino {
		return why(errors.Join(errors.New("it was replaced meanwhile"), err))
	}
	if err := os.Remove(path); err != nil {
		return why(err)
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
