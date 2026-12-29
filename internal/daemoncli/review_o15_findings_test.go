package daemoncli

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/secevent"
)

// FINDING when it fails: strangers take places of nodes. Behind their sixteen lines the events of
// strangers go to a line of their reason, which counts as a node's.
func TestReviewO15StrangersTakeNoNodesLine(t *testing.T) {
	nodes := func(strangers bool) int {
		l := newSecurityLog(nil)
		if strangers {
			for i := range 300 {
				a := secevent.SourceOf(netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)}))
				l.record(secevent.Event{Reason: secevent.TransportSourceRefused, Source: a})
				l.record(secevent.Event{Reason: secevent.TransportHandshakeRefused, Source: a})
				l.record(secevent.Event{Reason: secevent.AdminPeerRefused, UID: uint32(i)})
			}
		}
		for i := range maxSecurityLines - maxStrangers {
			l.record(secevent.Event{Reason: secevent.TransportStreamDenied, Peer: o15Node(i)})
		}
		n := 0
		for k := range l.counts {
			if k.peer.Valid() {
				n++
			}
		}
		return n
	}
	if alone, crowded := nodes(false), nodes(true); alone != crowded {
		t.Fatalf("%d nodes have a line, with strangers before them %d", alone, crowded)
	}
}

// Three healthy daemons with the key, one of which is stopped and started again: what the log says
// of it. FINDING when a line has direction 2 and the reason of a message: this daemon did
// not send something, and says that it refused what came from another.
func TestReviewO15HealthyClusterLog(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		s.configs[m].AllOriginSecurityLog = true
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.start(serveOptions{timeout: 3 * time.Second, tick: 50 * time.Millisecond, maxBackoff: 200 * time.Millisecond})
	s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	time.Sleep(5 * time.Second) // sessions end at the timeout and come again
	s.stop()
	for m := range s.logs {
		for line := range strings.Lines(s.logs[m].String()) {
			if strings.Contains(line, "security:") {
				t.Errorf("daemon %d: %s", m, line)
			}
		}
	}
}
