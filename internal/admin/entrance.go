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

// recoveryLock is an empty file beside it, which the daemon that has the entrance keeps locked. The directory is not the daemon's
// control directory, so the lock of that one says nothing about it; and the group can lock the directory itself, but not open this.
const recoveryLock = "replication-recovery.lock"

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
	lock     *os.File
	// Places of its own, so that nobody here takes the daemon owner's; and who only reads
	// takes none of those who may recover.
	recoverers, readers chan struct{}
	done                chan struct{}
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
	lock, err := lockEntrance(c.Dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, lock.Close())
		}
	}()
	if err := removeStale("recovery", path, 0o660); err != nil {
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	e := &entrance{RecoveryEntrance: c, listener: l, path: path, lock: lock, recoverers: make(chan struct{}, maxConnections/2), readers: make(chan struct{}, maxConnections/2), done: make(chan struct{})}
	if e.socket, err = os.Lstat(path); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, l.Close(), e.removeSocket())
		}
	}()
	// The group first: with the mode first, another group could knock for a moment.
	if err := os.Lchown(path, -1, int(gid)); err != nil {
		return nil, fmt.Errorf("recovery socket: the group of %s: %w", c.Dir, err)
	}
	return e, os.Chmod(path, 0o660)
}

// entranceDir checks the directory of the socket at path, which owner made for one group, and
// names the group. Only owner and root can put another socket there, or another directory in
// its place: the daemon changes the mode of what it finds at path.
func entranceDir(path string, owner uint32) (gid uint32, err error) {
	if err := realParents(path); err != nil {
		return 0, err
	}
	for p := filepath.Dir(path); p != "/"; {
		p = filepath.Dir(p)
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil {
			return 0, err
		}
		if st.Uid != 0 && st.Uid != owner || st.Mode&0o022 != 0 && st.Mode&unix.S_ISVTX == 0 {
			return 0, fmt.Errorf("%s above the recovery directory can be changed by others than root and the daemon's user (uid %d)", p, owner)
		}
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

// lockEntrance takes the lock that shows that a socket in dir has no living owner. The file stays: whoever removed it could remove
// one that another daemon has locked.
func lockEntrance(dir string) (*os.File, error) {
	name := filepath.Join(dir, recoveryLock)
	fd, err := unix.Open(name, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("recovery entrance: %s: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), name)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err == nil && (st.Mode != unix.S_IFREG|0o600 || st.Uid != uint32(os.Geteuid())) {
		err = errors.New("not a file of the daemon uid with mode 0600")
	}
	if err == nil {
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("recovery entrance: %s: %w", name, err), f.Close())
	}
	return f, nil
}

// remove lets go of the entrance once nobody listens there.
func (e *entrance) remove() error { return errors.Join(e.removeSocket(), e.lock.Close()) }

func (e *entrance) removeSocket() error {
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
		peer, places, refusal := e.admit(c)
		if refusal == "" {
			select {
			case places <- struct{}{}:
				s.workers.Add(1)
				go func() {
					defer s.workers.Done()
					defer func() { <-places; _ = c.Close() }()
					if c.SetDeadline(time.Now().Add(ioTimeout)) == nil {
						s.serve(c, peer)
					}
				}()
				continue
			default:
				refusal = "busy; nothing was read or done"
			}
		}
		// A new connection has room for this. Only FreeBSD waits for room at the other's end,
		// who may have made none: that must not hold up the loop.
		if c.SetDeadline(time.Now().Add(20*time.Millisecond)) == nil {
			_ = writeFrame(c, Response{Version: protocolVersion, Error: refusal})
		}
		_ = c.Close()
	}
}

// admit looks at the user before anything is read: who is not listed gets no place, no parser
// and no audit line.
func (e *entrance) admit(c *net.UnixConn) (peer Peer, places chan struct{}, refusal string) {
	peer, err := credentials(c)
	if err != nil {
		return peer, nil, "peer credentials unavailable"
	}
	peer.entrance = true
	switch {
	case e.Policy.Allows(peer, Recovery):
		return peer, e.recoverers, ""
	case e.Policy.Allows(peer, Read):
		return peer, e.readers, ""
	}
	e.tell(peer)
	return peer, nil, "permission denied"
}

func (e *entrance) tell(peer Peer) {
	if e.Refused != nil {
		e.Refused(peer.UID)
	}
}

// refusesHere answers who came in by the entrance without the Recovery level and asks for more
// than to read. The audit log is bounded and a full one ends every control, so such a user
// must not write there. It holds for the daemon's own user too: Control is for its own socket.
func (s *Server) refusesHere(c *net.UnixConn, peer Peer, raw []byte) bool {
	if !peer.entrance || s.entrance.Policy.Allows(peer, Recovery) || s.frameLevel(raw) == Read {
		return false
	}
	s.entrance.tell(peer)
	_ = writeFrame(c, Response{Version: protocolVersion, Error: "permission denied"})
	return true
}

// frameLevel is the level of what raw asks for, by the hook that would answer it. A frame that
// is no request counts as Read: it is refused as invalid, without an audit line.
func (s *Server) frameLevel(raw []byte) Level {
	var head struct {
		Operation string `json:"operation"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return Read
	}
	op := head.Operation
	switch {
	case op == OpReplicaInspect && s.config.InspectReplica != nil, op == OpTakeoverPlan && s.config.TakeoverPlan != nil:
		return Read
	case s.config.Snapshot != nil && snapshotFields[op] != nil:
		return snapshotLevels[op]
	}
	if level, ok := LossOperationLevel(op); ok && s.config.Loss != nil {
		return level
	}
	if s.config.Emergency != nil {
		if level, ok := s.config.Emergency.Level(op); ok {
			return level
		}
	}
	return s.level(op)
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
	if err := exchangeDeadline(ctx, c, inspectTimeout+2*ioTimeout); err != nil {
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
	// Others who knock can fill the kernel's queue for a moment.
	for end := time.Now().Add(ioTimeout); errors.Is(err, unix.EAGAIN) && ctx.Err() == nil && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
		conn, err = (&net.Dialer{}).DialContext(ctx, "unix", path)
	}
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
