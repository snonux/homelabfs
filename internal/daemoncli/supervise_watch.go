package daemoncli

// Whether the daemon still answers after it was ready (task 7c5; review 2 of ta5, N3).
// This only looks and tells. A daemon that seems to hang may be busy, and it still has the
// volume and its locks: ending it unasked could itself cut a data path that works.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"golang.org/x/sys/unix"
)

// Tests replace these.
var (
	superviseProbe  = 10 * time.Second // between two questions to the daemon
	superviseAnswer = 5 * time.Second  // for each of the two answers
	// superviseOperation is the limit of HomelabFSSnapshotStale for one operation.
	superviseOperation = time.Minute
)

// superviseMissed is how many intervals without a good answer are no hang yet.
const superviseMissed = 3

// answer is what one question gave: err is nil if it is a good one, and csi is set if the
// daemon said something about its claim.
type answer struct {
	csi *admin.NFSCSI
	err error
}

// watch asks the daemon from a goroutine of its own, one question at a time. A question
// that hangs, on the disk of the admin socket for example, delays nothing: the intervals
// are counted, not the answers. The zero value watches nothing.
type watch struct {
	answers <-chan answer
	tick    *time.Ticker
	cancel  context.CancelFunc
	missed  int   // intervals since the last good answer
	last    error // the last bad one since then
}

func (s *supervisor) watchDaemon(ctx context.Context, pid int, every time.Duration) watch {
	ctx, cancel := context.WithCancel(ctx)
	answers := make(chan answer)
	go func() {
		for ctx.Err() == nil {
			a := s.ask(ctx, pid)
			select {
			case answers <- a:
			case <-ctx.Done():
				return
			}
			select {
			case <-time.After(every):
			case <-ctx.Done():
			}
		}
	}()
	return watch{answers: answers, tick: time.NewTicker(every), cancel: cancel}
}

func (w *watch) stop() {
	if w.cancel != nil {
		w.cancel()
		w.tick.Stop()
	}
	*w = watch{}
}

// ticks is nil, and so never ready, while nothing is watched.
func (w *watch) ticks() <-chan time.Time {
	if w.tick == nil {
		return nil
	}
	return w.tick.C
}

func (w *watch) answered(err error) {
	if w.last = err; err == nil {
		w.missed = 0
	}
}

// overdue counts one interval, and says why the daemon seems to hang if it does.
func (w *watch) overdue() string {
	w.missed++
	switch {
	case w.missed <= superviseMissed:
		return ""
	case w.last == nil:
		return "the daemon does not answer: the question itself hangs"
	}
	return "the daemon does not answer: " + w.last.Error()
}

// ask gives a good answer if the daemon answers at the export, and at its admin socket that its
// volume's worker does not hang. pid makes sure that it is this daemon. A volume that
// answers JUKEBOX or IO does answer.
func (s *supervisor) ask(ctx context.Context, pid int) answer {
	if err := askExport(ctx, s.n.listen); err != nil {
		return answer{err: fmt.Errorf("the export: %w", err)}
	}
	n, err := s.observe(ctx, pid)
	if err != nil {
		return answer{err: err}
	}
	return answer{n.CSI, hungWorker(n)}
}

// observe asks the admin socket of exactly this daemon.
func (s *supervisor) observe(ctx context.Context, pid int) (*admin.NFS, error) {
	ctx, cancel := context.WithTimeout(ctx, superviseAnswer)
	defer cancel()
	r, err := admin.CallProcess(ctx, socketPath(s.c), admin.Request{Version: 1, Operation: "nfs"}, pid)
	if err != nil {
		return nil, fmt.Errorf("the admin socket: %w", err)
	}
	if r.NFS == nil || r.NFS.CSI == nil {
		return nil, errors.New("the admin socket: no observation of a daemon under nfs_csi")
	}
	return r.NFS, nil
}

// hungWorker finds a worker that hangs on the volume's disk. The front end then still
// answers what needs no worker, so nothing else here shows it.
func hungWorker(n *admin.NFS) error {
	if age := time.Duration(n.CSI.OperationMS) * time.Millisecond; age > superviseOperation {
		return fmt.Errorf("the volume's worker has been in one operation for %s", age.Round(time.Second))
	}
	return nil
}

// askExport sends NFS NULL. The export admits only the guest, so it normally turns this
// host away: it closes the connection. That is an answer too, since the kernel alone takes a
// connection but never closes it. Only silence, or no listener, is none.
func askExport(ctx context.Context, export netip.AddrPort) error {
	ctx, cancel := context.WithTimeout(ctx, superviseAnswer)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", export.String())
	if errors.Is(err, unix.ECONNRESET) {
		return nil // turned away already, before this side saw the connection made
	}
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(superviseAnswer)); err != nil {
		return err
	}
	var null []byte
	// One fragment of 40 bytes: xid, CALL, RPC 2, NFS 3, procedure 0, no credentials.
	for _, word := range []uint32{1<<31 | 40, 0x7c5, 0, 2, 100003, 3, 0, 0, 0, 0, 0} {
		null = binary.BigEndian.AppendUint32(null, word)
	}
	if _, err = conn.Write(null); err == nil {
		_, err = conn.Read(make([]byte, 1))
	}
	if errors.Is(err, io.EOF) || errors.Is(err, unix.ECONNRESET) || errors.Is(err, unix.EPIPE) {
		return nil
	}
	return err
}
