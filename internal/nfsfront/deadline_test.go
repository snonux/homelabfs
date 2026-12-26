package nfsfront

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// startWith serves the rig's volume with a modified configuration on a new
// listener and returns its address.
func (r *rig) startWith(t *testing.T, edit func(*Config)) string {
	t.Helper()
	_, addr := r.serverWith(t, edit)
	return addr
}

// serverWith is startWith that also returns the server.
func (r *rig) serverWith(t *testing.T, edit func(*Config)) (*Server, string) {
	t.Helper()
	c := Config{Enabled: true, Service: r.fs, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true}
	edit(&c)
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return s, l.Addr().String()
}

// TestStalledConnectionsReleaseSlots: admitted connections that stall,
// idle or halfway through a record, are closed after their deadline, so
// they cannot hold every connection slot. The server frees a slot a little
// after the client sees the close, so the test waits for both slots; the
// deadline also holds for the last client here, which needs time for its call.
func TestStalledConnectionsReleaseSlots(t *testing.T) {
	r := newRig(t, nil)
	s, addr := r.serverWith(t, func(c *Config) {
		c.MaxConnections = 2
		c.IdleTimeout = 2 * time.Second
		c.RecordTimeout = 2 * time.Second
	})
	idle, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	partial, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer partial.Close()
	// A record header that announces 100 bytes, then nothing.
	if _, err := partial.Write([]byte{0x80, 0, 0, 100, 1, 2}); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []net.Conn{idle, partial} {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		if _, err := conn.Read(make([]byte, 1)); err == nil || isTimeout(err) {
			t.Fatal("stalled connection not closed by the server:", err)
		}
	}
	for deadline := time.Now().Add(30 * time.Second); len(s.slots) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d slots are still held", len(s.slots))
		}
	}
	// Both slots are free again: a well-behaved client is answered.
	c := &client{t: t, cred: r.dial().cred}
	c.conn, err = net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.conn.Close()
	c.call(progNFS, procNull, nil, acceptSuccess)
}

// TestActiveConnectionKeepsServing: the idle deadline restarts with every
// record, so a client that keeps calling is never cut off. The calls go on for
// longer than the deadline, which leaves each of them a long pause.
func TestActiveConnectionKeepsServing(t *testing.T) {
	r := newRig(t, nil)
	addr := r.startWith(t, func(c *Config) { c.IdleTimeout, c.RecordTimeout = 2*time.Second, 2*time.Second })
	c := &client{t: t, cred: r.dial().cred}
	var err error
	if c.conn, err = net.Dial("tcp", addr); err != nil {
		t.Fatal(err)
	}
	defer c.conn.Close()
	for began, i := time.Now(), 0; i < 8 || time.Since(began) < 3*time.Second; i++ {
		c.call(progNFS, procNull, nil, acceptSuccess)
		time.Sleep(100 * time.Millisecond)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func TestTimeoutConfigurationBounds(t *testing.T) {
	r := newRig(t, nil)
	base := Config{Enabled: true, Service: r.fs, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}
	for _, bad := range []func(*Config){
		func(c *Config) { c.IdleTimeout = -time.Second },
		func(c *Config) { c.RecordTimeout = -time.Second },
		func(c *Config) { c.DuplicateCacheEntries = -1 },
		func(c *Config) { c.DuplicateCacheEntries = 1 << 20 },
	} {
		c := base
		bad(&c)
		if _, err := New(c); err == nil {
			t.Fatal("invalid configuration accepted", c)
		}
	}
	s, err := New(base)
	if err != nil {
		t.Fatal(err)
	}
	if s.c.IdleTimeout != DefaultIdleTimeout || s.c.RecordTimeout != DefaultRecordTimeout || s.drc == nil || s.drc.max != DefaultDuplicateCacheEntries {
		t.Fatal("defaults", s.c.IdleTimeout, s.c.RecordTimeout)
	}
}

// syncBuffer is an io.Writer safe for the server's concurrent use.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestTraceLogsEveryCallAndReply: with a trace writer, every connection,
// call and reply is one JSON line; a call is matched by its reply.
func TestTraceLogsEveryCallAndReply(t *testing.T) {
	r := newRig(t, nil)
	var log syncBuffer
	addr := r.startWith(t, func(c *Config) { c.Trace = &log })
	c := &client{t: t, cred: r.dial().cred}
	var err error
	if c.conn, err = net.Dial("tcp", addr); err != nil {
		t.Fatal(err)
	}
	root := c.mnt("/")
	c.nfs(procGetattr, fhArgs(root).b)
	c.create(root, "f", createGuarded, 0o644)
	again := &client{t: t, cred: c.cred, xid: c.xid - 1}
	if again.conn, err = net.Dial("tcp", addr); err != nil {
		t.Fatal(err)
	}
	again.create(root, "f", createGuarded, 0o644)
	_ = c.conn.Close()
	_ = again.conn.Close()
	deadline := time.Now().Add(10 * time.Second)
	for strings.Count(log.String(), `"ev":"close"`) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	events, hits := traceCounts(t, log.String())
	if events["open"] != 2 || events["close"] != 2 || events["call"] != 4 || events["reply"] != 4 || hits != 1 {
		t.Fatal("trace events", events, hits, log.String())
	}
}

// traceCounts counts trace events by kind and the cache hits, and fails on
// a call without a reply or a CREATE reply without its status.
func traceCounts(t *testing.T, log string) (map[string]int, int) {
	t.Helper()
	calls, replies, hits := map[uint32]int{}, map[uint32]int{}, 0
	events := map[string]int{}
	dec := json.NewDecoder(strings.NewReader(log))
	for {
		var ev TraceEvent
		if err := dec.Decode(&ev); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		events[ev.Event]++
		switch ev.Event {
		case "call":
			calls[ev.XID]++
		case "reply":
			replies[ev.XID]++
			if ev.Cache == "hit" {
				hits++
			}
			if ev.Proc == procCreate && ev.Status == nil {
				t.Fatal("CREATE reply without its nfsstat3", ev)
			}
		}
	}
	for xid, n := range calls {
		if replies[xid] != n {
			t.Fatal("call without reply", xid)
		}
	}
	return events, hits
}
