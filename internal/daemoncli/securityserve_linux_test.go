package daemoncli

import (
	"git.buetow.org/homelabfs/internal/transport"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/secevent"
)

// knock opens a connection from an address to serve, says nothing the daemon knows, and waits
// until the daemon hangs up.
func knock(t *testing.T, serve *replicationServe, from string) {
	t.Helper()
	to, err := serve.node.Transport().Address()
	if err != nil {
		t.Fatal(err)
	}
	d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(from), 0)), Timeout: 5 * time.Second}
	c, err := d.DialContext(t.Context(), "tcp4", to.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_, _ = c.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 1)); err == nil || n != 0 || os.IsTimeout(err) {
		t.Fatalf("%d bytes, %v", n, err)
	}
}

// SEC01, SEC02 (o15): with its key and without a takeover the daemon says who was refused, by
// address and by node. Without the key it says nothing, and refuses the same.
func TestSecurityLogKey(t *testing.T) {
	for _, on := range []bool{true, false} {
		s := newServeCluster(t)
		s.logs[0] = &syncBuffer{}
		opts := serveOptions{timeout: 5 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 100 * time.Millisecond, etcdTimeout: time.Second}
		serve, stop := runSolo(t, s, 0, opts, func(c *Config) { c.AllOriginSecurityLog = on })
		knock(t, serve, "127.0.0.200")
		knock(t, serve, serveAddress(1))
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		said := s.logs[0].String()
		if !on {
			if strings.Contains(said, "security") {
				t.Fatalf("without the key: %s", said)
			}
			continue
		}
		for _, want := range []string{"reason=transport-source-refused", "source=127.0.0.200", "reason=transport-handshake-refused", "peer=" + s.configs[1].NodeID, "source=" + serveAddress(1)} {
			if !strings.Contains(said, want) {
				t.Errorf("%q is missing in %s", want, said)
			}
		}
	}
}

// Many addresses and users take no node's line, and none of their events gets lost.
func TestSecurityLogStrangers(t *testing.T) {
	l := newSecurityLog(nil)
	const many = 200
	for i := range many {
		a := netip.AddrFrom4([4]byte{10, 0, 0, byte(i)})
		l.record(secevent.Event{Reason: secevent.TransportSourceRefused, Source: secevent.SourceOf(a)})
		l.record(secevent.Event{Reason: secevent.AdminPeerRefused, UID: uint32(i)})
	}
	for i := range 3 {
		l.record(secevent.Event{Reason: secevent.TransportSourceRefused, Peer: uuidN(byte(i + 1)), Source: secevent.SourceOf(netip.MustParseAddr("10.0.1.1"))})
	}
	var sum uint64
	nodes := 0
	for k, c := range l.counts {
		sum += c.total
		if k.peer.Valid() {
			nodes++
		}
	}
	if len(l.counts) != maxStrangers+2+3 || nodes != 3 || sum != 2*many+3 {
		t.Fatalf("%d lines, %d of nodes, %d events", len(l.counts), nodes, sum)
	}
}

// SEC09: a start in a control directory without this node's identity, such as the empty place
// of a disk whose key is not loaded, makes nothing there.
func TestARefusedStartLeavesNothing(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	if err := os.Rename(c.ControlDir, c.ControlDir+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.ControlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	c.AllOriginAdmin = true
	writeAllOrigin(t, configName(c), c)
	if err := runReplicationServe(t.Context(), []string{"--config", configName(c)}, new(syncBuffer)); err == nil || !strings.Contains(err.Error(), "never made again") {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(c.ControlDir); err != nil || len(left) != 0 {
		t.Fatalf("%v %v", left, err)
	}
	// With the disk back it starts, and has its journal root.
	if err := os.Remove(c.ControlDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(c.ControlDir+".away", c.ControlDir); err != nil {
		t.Fatal(err)
	}
	startSolo(t, s, 0, defaultServeOptions, func(*Config) {})
	if !present(filepath.Join(c.ControlDir, "normal-journal")) {
		t.Fatal("no journal root")
	}
}

// What this node kept itself from sending is no line, and a quiet stranger gives its place to a
// new one without losing the count.
func TestSecurityLogPlacesAndDirection(t *testing.T) {
	var out syncBuffer
	l := newSecurityLog(slog.New(slog.NewTextHandler(&out, nil)))
	for _, r := range []secevent.Reason{secevent.TransportStreamDenied, secevent.AuthzFrameDenied} {
		l.record(secevent.Event{Reason: r, Peer: uuidN(1), Direction: uint8(transport.Outgoing)})
	}
	if len(l.counts) != 0 {
		t.Fatalf("%d lines for what this node did not send", len(l.counts))
	}
	stranger := func(i int) secevent.Event {
		return secevent.Event{Reason: secevent.TransportSourceRefused, Source: [16]byte{1, byte(i)}}
	}
	for i := range maxStrangers {
		l.record(stranger(i))
	}
	l.tell()
	l.record(stranger(0))
	l.tell() // the others were quiet
	if l.strangers != 1 {
		t.Fatalf("%d strangers keep a line", l.strangers)
	}
	l.record(stranger(maxStrangers))
	total := uint64(0)
	for _, c := range l.counts {
		total += c.total
	}
	if own := l.counts[securityLine{reason: secevent.TransportSourceRefused, source: stranger(maxStrangers).Source, uid: -1}]; own == nil || total != maxStrangers+2 {
		t.Fatalf("the new one's line %v, %d events", own, total)
	}
}
