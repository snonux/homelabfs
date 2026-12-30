package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// gatedWorld is a client world with an open etcd gate at each node.
func gatedWorld(t *testing.T, seed uint64) (*clientWorld, [roles]*EtcdGate) {
	t.Helper()
	c := newClientWorld(t, seed, 200*time.Millisecond)
	var gates [roles]*EtcdGate
	for i, n := range c.nodes {
		gates[i] = &EtcdGate{node: c.hosts[i], changed: make(chan struct{})}
		n.r.etcdGate = gates[i]
		gates[i].Open(n.r.hashNow())
	}
	return c, gates
}

// closesAtRequest closes the gate of the asking node while its request is on the way to A.
func (c *clientWorld) closesAtRequest(g *EtcdGate) {
	c.net.lose.set(func(f transport.Frame) bool {
		if c.request(f) != nil {
			g.Close()
		}
		return false
	})
}

func (c *clientWorld) waits(r *fsapi.Request) {
	c.t.Helper()
	select {
	case <-r.Completion().Done():
		c.t.Fatal("a call ended behind the closed gate")
	case <-time.After(50 * time.Millisecond):
	}
}

// A mutation that is on the way when the gate closes is selected, and nobody is told before the
// gate opens again. Meanwhile nothing new is taken.
func TestEtcdGateHoldsWhatIsOnTheWay(t *testing.T) {
	c, gates := gatedWorld(t, 7100)
	c.closesAtRequest(gates[roleC])
	r, err := c.create(roleC, "a")
	if err != nil {
		t.Fatal(err)
	}
	c.until("the write to be published", func() bool { return c.published() == 1 })
	c.waits(r)
	if _, err := c.create(roleC, "b"); !errors.Is(err, fsapi.Unavailable) || !errors.Is(err, ErrEtcdGate) {
		t.Fatalf("a closed gate took a mutation: %v", err)
	}
	root, _ := c.clients[roleC].Root()
	if _, err := c.dispatch(roleC, fsapi.Command{Operation: fsapi.Getattr, Object: root}); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("a closed gate took a read: %v", err)
	}
	gates[roleC].Open(record.Hash{1})
	c.waits(r)
	c.net.lose.set(nil)
	gates[roleC].Open(c.nodes[roleC].r.hashNow())
	if code := c.code(r); code != fsapi.OK {
		t.Fatalf("after the gate opened: %v", code)
	}
	if code := c.creates(roleC, "b"); code != fsapi.OK {
		t.Fatalf("after the gate opened: %v", code)
	}
}

// Whoever waits hears of an end: a mutation that may be selected is in doubt, one that A refused had no effect.
func TestEtcdGateEndsWhatWaits(t *testing.T) {
	for name, end := range map[string]func(*clientWorld, *EtcdGate){
		"for good": func(c *clientWorld, g *EtcdGate) { g.End(c.nodes[roleC].r.hashNow()) },
		"stop":     func(c *clientWorld, _ *EtcdGate) { _ = c.clients[roleC].Close() },
	} {
		t.Run(name, func(t *testing.T) {
			for file, want := range map[string]fsapi.Errno{"new": fsapi.IO, "there": fsapi.Unavailable} {
				c, gates := gatedWorld(t, 7200)
				if code := c.creates(roleC, "there"); code != fsapi.OK {
					t.Fatal(code)
				}
				c.closesAtRequest(gates[roleC])
				r, err := c.create(roleC, file)
				if err != nil {
					t.Fatal(err)
				}
				c.until("the gate to close", func() bool { return !gates[roleC].opened(c.nodes[roleC].r.hashNow()) })
				c.waits(r)
				end(c, gates[roleC])
				if code := c.code(r); code != want {
					t.Fatalf("%s: %v, want %v", file, code, want)
				}
				gates[roleC].Open(c.nodes[roleC].r.hashNow())
				if name == "for good" && gates[roleC].opened(c.nodes[roleC].r.hashNow()) {
					t.Fatal("a gate that ended opened again")
				}
			}
		})
	}
}

// A closed gate at A denies the requests of the others, whose own gates are open, and answers no
// read. What A has goes on.
func TestEtcdGateAtA(t *testing.T) {
	c, gates := gatedWorld(t, 7300)
	object := c.file(roleC, "f")
	before := c.published()
	gates[roleA].Close()
	if code := c.creates(roleC, "x"); code != fsapi.Unavailable {
		t.Fatalf("a request at a closed A: %v", code)
	}
	if got := c.done(roleC, fsapi.Command{Operation: fsapi.Getattr, Object: object}); got.Code != fsapi.Unavailable {
		t.Fatalf("a read at a closed A: %v", got.Code)
	}
	if c.published() != before {
		t.Fatal("a closed A published")
	}
	gates[roleA].Open(c.nodes[roleA].r.hashNow())
	// A grants, and its gate closes before the origin has written anything.
	first, resume := c.pausedWrite(roleC)
	gates[roleA].Close()
	c.machine(func(cl *closure) {
		q := sequencer.Request{Launch: c.nodes[roleC].launch, Wire: c.lastRequest(roleC)}
		if _, refused, err := c.nodes[roleA].r.refuseGated(t.Context(), cl, q); refused || err != nil {
			t.Fatalf("a request that has a grant is denied: %v", err)
		}
	})
	resume()
	if code := c.code(first); code != fsapi.OK || c.published() != before+1 {
		t.Fatalf("what A had granted: %v, %d slots", code, c.published())
	}
}

// Close returns, and from then on no call ends with a success, however many are at their end.
func TestEtcdGateCloseIsAtOnce(t *testing.T) {
	c, gates := gatedWorld(t, 7400)
	g, hash := gates[roleC], c.nodes[roleC].r.hashNow()
	for range 200 {
		g.Open(hash)
		var ends []*fsapi.Request
		for range 4 {
			r := fsapi.NewRequest(fsapi.Cred{})
			ends = append(ends, r)
			go c.clients[roleC].finishGated(clientCall{request: r}, fsapi.Result{}, false)
		}
		g.Close()
		var ended [4]bool
		for i, r := range ends {
			select {
			case <-r.Completion().Done():
				ended[i] = true
			default:
			}
		}
		time.Sleep(50 * time.Microsecond)
		for i, r := range ends {
			select {
			case <-r.Completion().Done():
				if !ended[i] {
					t.Fatal("a call ended after Close")
				}
			default:
			}
		}
	}
}

// A node says whether it has the gate, and which etcd that saw last.
func TestFactsSayTheEtcdGate(t *testing.T) {
	h, n := inRole(t, roleC)
	if f := h.facts(n); f.Gate || f.Etcd != 0 {
		t.Fatalf("without the gate: %+v", f)
	}
	n.repl.etcdGate = &EtcdGate{node: n, changed: make(chan struct{})}
	if f := h.facts(n); !f.Gate || f.Etcd != 0 {
		t.Fatalf("before a look: %+v", f)
	}
	n.EtcdGate().Saw(77)
	if f := h.facts(n); !f.Gate || f.Etcd != 77 {
		t.Fatalf("%+v", f)
	}
}
