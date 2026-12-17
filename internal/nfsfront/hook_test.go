package nfsfront

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Task 7z4, NFS4 review round 4 (M4, M13): a Revoke whose signal lands just
// before the owner sets its next deadline is overwritten by that deadline.
// Only the end-reason check right after each deadline catches it; without
// it the owner waits for the idle or record deadline (1 min here), Revoke
// returns ErrNotClosed after its drain limit (fail closed, but liveness
// lost), and on the write path an old-epoch reply still leaves. Each test
// signals at exactly one hookPoint, through Server.hook.

// hookRevoke arms a hook that, the first time a bound connection reaches
// point, starts Revoke and waits until that connection is signalled, so
// the owner's deadline lands after the signal's.
type hookRevoke struct {
	t       *testing.T
	auth    *Authority
	point   hookPoint
	armed   atomic.Bool
	revoked chan error
}

func (h *hookRevoke) hook(p hookPoint, c *served) {
	if p != h.point || !h.auth.isBound(c) || !h.armed.CompareAndSwap(true, false) {
		return
	}
	go func() { h.revoked <- h.auth.Revoke(context.Background()) }()
	for deadline := time.Now().Add(2 * time.Second); c.reason.Load() != endReset; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			h.t.Error("Revoke did not signal the bound connection")
			return
		}
	}
}

func (a *Authority) isBound(c *served) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.bound[c]
	return ok
}

// hookRig serves a volume with long deadlines, so only the checks can end
// the owner's wait before Revoke's 2 s drain limit, and returns a client
// whose connection is bound (one LOOKUP admitted) and the root handle. The
// hook is armed before that LOOKUP when armFirst is set (it can fire only
// once the connection is bound), otherwise after its reply.
func hookRig(t *testing.T, point hookPoint, armFirst bool) (*hookRevoke, *client, []byte) {
	t.Helper()
	h := &hookRevoke{t: t, auth: NewAuthority(), point: point, revoked: make(chan error, 1)}
	h.auth.drain = 2 * time.Second
	if err := h.auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), limits: nfsdev.DefaultLimits(), auth: h.auth,
		idleTimeout: time.Minute, recordTimeout: time.Minute, hook: h.hook}
	if err := nfsdev.Init(context.Background(), r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	c := r.dial()
	root := c.mnt("/")
	h.armed.Store(armFirst)
	if st, _ := c.lookup(root, "none"); st == nfs3ErrJukebox {
		t.Fatal("not admitted")
	}
	h.armed.Store(true)
	return h, c, root
}

// wait checks that the hook fired and that Revoke reported closed.
func (h *hookRevoke) wait(t *testing.T) {
	t.Helper()
	select {
	case err := <-h.revoked:
		if err != nil {
			t.Fatal("a signal overwritten by the owner's deadline was lost:", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the hook never fired")
	}
}

// TestSignalBeforeIdleDeadlineIsSeen pins M13: the owner, back for the next
// call, sets its idle deadline after the Revoke signal; the check after it
// ends the connection at once instead of after the idle timeout.
func TestSignalBeforeIdleDeadlineIsSeen(t *testing.T) {
	// The owner's next pass reaches the idle point right after the reply.
	h, c, _ := hookRig(t, beforeIdleDeadline, true)
	h.wait(t)
	assertNoReply(t, c.conn)
}

// TestSignalBeforeRecordDeadlineIsSeen: half a record has arrived, so
// Peek returns; the owner sets the record deadline after the signal and
// must not wait for the rest.
func TestSignalBeforeRecordDeadlineIsSeen(t *testing.T) {
	h, c, root := hookRig(t, beforeRecordDeadline, true)
	var rec bytes.Buffer
	look := fhArgs(root)
	look.opaque([]byte("none"))
	if err := nfs4Send(&recordConn{Conn: c.conn, w: &rec}, 9, progNFS, procLookup, c.cred, look.b); err != nil {
		t.Fatal(err)
	}
	if _, err := c.conn.Write(rec.Bytes()[:rec.Len()/2]); err != nil {
		t.Fatal(err)
	}
	h.wait(t)
	assertNoReply(t, c.conn)
}

// TestSignalBeforeWriteDeadlineDropsReply pins M4: the call was admitted
// and answered under epoch 1, Revoke runs before the owner sets the write
// deadline. The reset check after it drops the reply; without it the old
// epoch's reply would leave.
func TestSignalBeforeWriteDeadlineDropsReply(t *testing.T) {
	h, c, root := hookRig(t, beforeWriteDeadline, false)
	look := fhArgs(root)
	look.opaque([]byte("none"))
	if err := nfs4Send(c.conn, 10, progNFS, procLookup, c.cred, look.b); err != nil {
		t.Fatal(err)
	}
	h.wait(t)
	assertNoReply(t, c.conn)
}

// recordConn captures what is written, so a record can be sent in parts.
type recordConn struct {
	net.Conn
	w *bytes.Buffer
}

func (r *recordConn) Write(b []byte) (int, error) { return r.w.Write(b) }
