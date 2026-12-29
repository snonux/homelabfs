package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/sockpath"
)

// The entrance of the recovery administrator (o15; docs/Security.md, "The recovery
// administrator's entrance"). The daemon's own socket stays closed to every other user: mode
// 0600 in a directory of mode 0700. The policy never lists the daemon's user for Recovery, so
// without a second way in nobody could use that level. The entrance is a second listener of
// the same Server, with the same target, controls and audit log, in a directory that the
// operator made for one group. The group lets a user knock. What the user may do is only the
// policy's word about the UID that the kernel names.

// RecoverySocket is the entrance's name in its directory.
const RecoverySocket = "replication-recovery.sock"

// RecoveryEntrance opens the second listener. Dir is owned by the daemon's user with mode
// 0750. Policy admits its Read and Recovery principals and nobody else. Refused, which may be
// nil, hears of everybody else; it must not wait.
type RecoveryEntrance struct {
	Dir     string
	Policy  Policy
	Refused func(uid uint32)
}

type entrance struct {
	RecoveryEntrance
	listener *net.UnixListener
	path     string
	socket   os.FileInfo
	slots    chan struct{} // of its own, so that nobody here takes the daemon owner's
	done     chan struct{}
}

func openEntrance(c RecoveryEntrance) (_ *entrance, retErr error) {
	if err := c.Policy.Validate(); err != nil {
		return nil, err
	}
	if len(c.Policy.Recovery) == 0 {
		return nil, errors.New("admin: a recovery entrance needs a policy that lists somebody for recovery")
	}
	path := filepath.Join(c.Dir, RecoverySocket)
	if err := sockpath.Check("recovery socket", path); err != nil {
		return nil, err
	}
	gid, err := entranceDir(path, uint32(os.Geteuid()))
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("existing recovery socket path preserved: %s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect recovery socket path: %w", err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	e := &entrance{RecoveryEntrance: c, listener: l, path: path, slots: make(chan struct{}, maxConnections), done: make(chan struct{})}
	if e.socket, err = os.Lstat(path); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, l.Close(), e.remove())
		}
	}()
	// The group first: with the mode first, another group could knock for a moment.
	if err := os.Lchown(path, -1, int(gid)); err != nil {
		return nil, fmt.Errorf("recovery socket: the group of %s: %w", c.Dir, err)
	}
	return e, os.Chmod(path, 0o660)
}

// entranceDir checks the directory of the socket at path, which owner made for one group, and
// names the group. Only owner can put another socket there.
func entranceDir(path string, owner uint32) (gid uint32, err error) {
	if err := realParents(path); err != nil {
		return 0, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Dir(path), &st); err != nil {
		return 0, err
	}
	if st.Mode != unix.S_IFDIR|0o750 || st.Uid != owner {
		return 0, fmt.Errorf("recovery directory must be owned by the daemon's user (uid %d) with mode 0750", owner)
	}
	return st.Gid, nil
}

func (e *entrance) remove() error {
	st, err := os.Lstat(e.path)
	switch {
	case err == nil && os.SameFile(st, e.socket):
		return os.Remove(e.path)
	case errors.Is(err, os.ErrNotExist):
		return nil
	}
	return errors.Join(errors.New("recovery socket replaced or inaccessible; preserved"), err)
}

func (s *Server) acceptRecovery(e *entrance) {
	defer close(e.done)
	for {
		c, err := e.listener.AcceptUnix()
		if err != nil {
			return
		}
		select {
		case e.slots <- struct{}{}:
			s.workers.Add(1)
			go func() {
				defer s.workers.Done()
				defer func() { <-e.slots; _ = c.Close() }()
				s.handleRecovery(e, c)
			}()
		default:
			_ = c.Close()
		}
	}
}

// handleRecovery looks at the user before it reads a byte: who is not listed gets no parser,
// no audit line and no place for longer than that.
func (s *Server) handleRecovery(e *entrance, c *net.UnixConn) {
	if err := c.SetDeadline(time.Now().Add(ioTimeout)); err != nil {
		return
	}
	peer, err := credentials(c)
	if err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "peer credentials unavailable"})
		return
	}
	if !e.Policy.Allows(peer, Read) && !e.Policy.Allows(peer, Recovery) {
		if e.Refused != nil {
			e.Refused(peer.UID)
		}
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "permission denied"})
		return
	}
	s.serve(c, peer)
}

// readsFor reports whether peer, who is not the daemon's user, may read here.
func (s *Server) readsFor(peer Peer, level Level) bool {
	return level == Read && s.entrance != nil && s.entrance.Policy.Allows(peer, Read)
}

// CallRecovery sends one request frame to the entrance at path, whose daemon runs as the user
// daemonUID, and returns the whole reply. It checks the directory, the socket and the kernel's
// word about the server before it sends. An error of the reply comes back with it. After
// ErrNoAnswer the daemon may have done what was asked.
func CallRecovery(ctx context.Context, path string, daemonUID uint32, frame []byte) (json.RawMessage, error) {
	if len(frame) >= maxBackupReleaseFrame || bytes.IndexByte(frame, '\n') >= 0 {
		return nil, fmt.Errorf("a recovery request is one line of less than %d bytes", maxBackupReleaseFrame)
	}
	c, err := dialRecovery(ctx, path, daemonUID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	if err := exchangeDeadline(ctx, c, ioTimeout+backupReleaseTimeout); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	// Who is not listed gets the answer and the end before the request is read, so a write
	// that fails can still have an answer.
	_, sent := c.Write(append(bytes.Clone(frame), '\n'))
	raw, err := readFrameLimit(c, maxLossFrame)
	if err != nil {
		err = errors.Join(sent, err)
	}
	var response struct {
		Version int    `json:"version"`
		Error   string `json:"error"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &response)
	}
	if err == nil && response.Version != protocolVersion {
		err = errors.New("unsupported admin response")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if response.Error != "" {
		return raw, errors.New(response.Error)
	}
	return raw, nil
}

func dialRecovery(ctx context.Context, path string, daemonUID uint32) (*net.UnixConn, error) {
	if err := sockpath.Check("recovery socket", path); err != nil {
		return nil, err
	}
	gid, err := entranceDir(path, daemonUID)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return nil, err
	}
	if st.Mode != unix.S_IFSOCK|0o660 || st.Uid != daemonUID || st.Gid != gid {
		return nil, errors.New("recovery socket must be owned by the daemon's user and the directory's group with mode 0660")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	c := conn.(*net.UnixConn)
	peer, err := credentials(c)
	if err == nil && peer.UID != daemonUID {
		err = fmt.Errorf("the server at %s runs as uid %d, not as %d", path, peer.UID, daemonUID)
	}
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return c, nil
}
