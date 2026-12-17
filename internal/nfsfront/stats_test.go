package nfsfront

import (
	"context"
	"net"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Stats is a read-only observation (task 855, NFS5): it counts admission,
// calls, JUKEBOX answers and dropped replies, and reading it changes
// nothing a client sees.
func TestStatsCountsAdmissionAndCalls(t *testing.T) {
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, auth: auth}
	r.dir = t.TempDir() + "/vol"
	if err := initVolume(r.dir); err != nil {
		t.Fatal(err)
	}
	r.limits = nfsdev.DefaultLimits()
	r.start()
	t.Cleanup(r.stop)
	if st := r.srv.Stats(); st != (Stats{}) {
		t.Fatalf("fresh server stats %+v", st)
	}
	c := r.dial()
	root := c.mnt("/")
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3OK {
		t.Fatal("GETATTR", st)
	}
	awaitStats(t, r.srv, func(s Stats) bool { return s.Accepted == 1 && s.Open == 1 && s.Calls == 2 })
	if err := auth.Revoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The revoked connection was reset; a new one gets JUKEBOX.
	c = r.dial()
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3ErrJukebox {
		t.Fatal("GETATTR while revoked", st)
	}
	awaitStats(t, r.srv, func(s Stats) bool { return s.Accepted == 2 && s.Calls == 3 && s.Jukebox == 1 })
	before := r.srv.Stats()
	if before.Refused != 0 || before.Limited != 0 || before.Dropped != 0 {
		t.Fatalf("stats %+v", before)
	}
	// Reading twice changes nothing.
	if again := r.srv.Stats(); again != before {
		t.Fatalf("stats changed by reading: %+v -> %+v", before, again)
	}
}

// A connection from an address that is not the allowed client is refused
// and counted, never served.
func TestStatsCountsRefusedPeer(t *testing.T) {
	r := newRig(t, nil)
	s := r.srv
	// The rig admits only 127.0.0.1; this peer connects from 127.0.0.2.
	d := net.Dialer{Timeout: time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}}
	conn, err := d.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("refused peer read data")
	}
	awaitStats(t, s, func(st Stats) bool { return st.Refused == 1 && st.Accepted == 0 && st.Open == 0 })
}

func awaitStats(t *testing.T, s *Server, ok func(Stats) bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := s.Stats()
		if ok(st) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stats %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A reply whose authority was revoked while the call ran is dropped and
// counted.
func TestStatsCountsDroppedReply(t *testing.T) {
	g := &opHold{}
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, dir: t.TempDir() + "/vol", limits: nfsdev.DefaultLimits(), auth: auth,
		wrap: func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g }}
	if err := initVolume(r.dir); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	c := r.dial()
	root := c.mnt("/")
	release := g.holdNext(t, fsapi.Lookup)
	look := fhArgs(root)
	look.opaque([]byte("missing"))
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if err := writeRecord(c.conn, c.encodeCall(procLookup, look.b)); err != nil {
		t.Fatal(err)
	}
	g.waitHeld(t)
	revoked := make(chan error, 1)
	go func() { revoked <- auth.Revoke(context.Background()) }()
	// Revoke waits for the call; release it once admission has stopped.
	for {
		if _, serving := auth.Serving(); !serving {
			break
		}
		time.Sleep(time.Millisecond)
	}
	release()
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	if _, err := readRecord(c.conn); err == nil {
		t.Fatal("reply of a revoked call was sent")
	}
	awaitStats(t, r.srv, func(s Stats) bool { return s.Dropped == 1 && s.Open == 0 })
}
