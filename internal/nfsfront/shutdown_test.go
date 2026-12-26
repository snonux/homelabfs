package nfsfront

import (
	"errors"
	"io"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestCloseFinishesInFlightReplyThenFIN: a clean shutdown answers the call
// in progress, then ends the connection with a normal FIN (the client reads
// EOF, not a reset), also when a pipelined call is still unread. The call is
// released only once the close has signalled every connection: before that the
// pipelined call is rightly answered too.
func TestCloseFinishesInFlightReplyThenFIN(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	g.mu.Lock()
	g.holdOn, g.hold, g.held = fsapi.DirectoryDurability, make(chan struct{}), make(chan struct{}, 1)
	g.mu.Unlock()
	create := fhArgs(root)
	create.opaque([]byte("f"))
	create.uint32(createGuarded)
	create.b = append(create.b, make([]byte, 6*4)...) // empty sattr3
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if err := writeRecord(c.conn, c.encodeCall(procCreate, create.b)); err != nil {
		t.Fatal(err)
	}
	xid := c.xid
	<-g.held
	// A second, pipelined call the server has not read yet.
	if err := writeRecord(c.conn, c.encodeCall(procGetattr, fhArgs(root).b)); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() { r.stop(); close(stopped) }()
	for closing := false; !closing; time.Sleep(time.Millisecond) {
		r.srv.mu.Lock()
		closing = r.srv.closed
		r.srv.mu.Unlock()
	}
	g.release()
	msg, err := readRecord(c.conn)
	_, err2 := readRecord(c.conn)
	<-stopped // before any Fatal: the rig's cleanup must not stop it twice
	if err != nil {
		t.Fatal("in-flight CREATE not answered before the close:", err)
	}
	if d := (&decoder{b: msg}); d.uint32() != xid {
		t.Fatal("reply to another call")
	}
	if !errors.Is(err2, io.EOF) {
		t.Fatal("connection must end with FIN (EOF), got", err2)
	}
}

// TestCloseEndsIdleConnectionWithFIN: an idle connection gets EOF at once,
// not after the idle deadline.
func TestCloseEndsIdleConnectionWithFIN(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	c.mnt("/")
	start := time.Now()
	r.stop()
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := readRecord(c.conn); !errors.Is(err, io.EOF) {
		t.Fatal("idle connection must end with FIN (EOF), got", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("close waited for the idle deadline")
	}
}
