package normalnode

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Task 9d5: the client path over the in-memory carriers, where a test can lose
// any single message. The same path over sockets and real journals is in
// daemoncli (clientio_test.go).

type clientWorld struct {
	*simWorld
	net     *memNet
	clients [roles]*Client
	hosts   [roles]*Node           // with the client path alone
	disks   [roles]segment.Backend // each node's journal root
	ac      fsapi.UUID             // the session A-C
	past    pastClaims             // what A's view had, also since a pass retired it
	lister  copyLister             // where producers find A's copies; nil: B's and C's own journals
}

func newClientWorld(t *testing.T, seed uint64, timeout time.Duration) *clientWorld {
	t.Helper()
	return newClientWorldWith(t, seed, ClientOptions{ReadTimeout: timeout})
}

func newClientWorldWith(t *testing.T, seed uint64, options ClientOptions) *clientWorld {
	t.Helper()
	return newClientWorldLimited(t, seed, options, simLimits)
}

// newClientWorldLimited is newClientWorldWith with other limits of A's view. edit changes
// each node's roles at the end.
func newClientWorldLimited(t *testing.T, seed uint64, options ClientOptions, limits logicalview.Limits, edit ...func(*RoleConfig)) *clientWorld {
	t.Helper()
	return newClientWorldUnder(t, seed, options, limits, func(*clientWorld) {}, edit...)
}

// newClientWorldUnder lets under change the authority before a node installs it.
func newClientWorldUnder(t *testing.T, seed uint64, options ClientOptions, limits logicalview.Limits, under func(*clientWorld), edit ...func(*RoleConfig)) *clientWorld {
	t.Helper()
	c := &clientWorld{}
	c.simWorld, c.net = newCarrierWorldWith(t, seed, true, func(i int, rc *RoleConfig) {
		carrier := rc.Carrier.(*SessionCarrier)
		c.disks[i] = rc.Journals.(SegmentJournals).Backend
		rc.Limits = limits
		if limits.MaxSnapshotBytes > simLimits.MaxSnapshotBytes {
			rc.Budget = roomyBudget(t)
		}
		rc.Committed = EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}
		n := &Node{repl: carrier.repl, carrier: carrier}
		cfg, err := n.prepareClient(ReplicationConfig{OrderedReplica: options.LabRestart, Roles: rc, Carrier: &CarrierOptions{}, Client: &options})
		if err != nil {
			t.Fatal(err)
		}
		*rc = *cfg.Roles
		carrier.planner, carrier.observe = cfg.Carrier.Planner, cfg.Carrier.Observe
		c.hosts[i] = n
		for _, e := range edit {
			e(rc)
		}
	})
	under(c)
	c.install()
	for i, n := range c.hosts {
		n.journal = c.disks[i]
		n.repl.phaseSlots = n.repl.roles.cfg.runs != nil                      // as Node.markPhaseSlots
		if err := n.refuseEarlierData(t.Context(), c.authority); err != nil { // as before an install
			t.Fatal(err)
		}
		n.startClient()
		c.clients[i] = n.client
		t.Cleanup(func() { _ = n.client.Close() })
	}
	c.net.open(roleA, roleB)
	c.ac = c.net.open(roleA, roleC)
	return c
}

// create dispatches a CREATE of name at node i.
func (c *clientWorld) create(i int, name string) (*fsapi.Request, error) {
	c.t.Helper()
	root, err := c.clients[i].Root()
	if err != nil {
		c.t.Fatal(err)
	}
	return c.dispatch(i, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o644, Flags: clientFlags})
}

func (c *clientWorld) dispatch(i int, command fsapi.Command) (*fsapi.Request, error) {
	command.Mount = c.authority.Volumes[0].Volume
	r := fsapi.NewRequest(fsapi.Cred{})
	return r, c.clients[i].Dispatch(c.t.Context(), r, command)
}

// code waits for a request and returns its code.
func (c *clientWorld) code(r *fsapi.Request) fsapi.Errno {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), gcWait)
	defer cancel()
	result, err := r.Completion().Wait(ctx)
	if err != nil {
		c.t.Fatalf("a call never completed: %v", err)
	}
	return result.Code
}

// published returns the slots that A's view shows.
func (c *clientWorld) published() uint64 {
	a := c.nodes[roleA].r
	cl, _ := a.roles.closureFor(a.hash)
	cut, _ := cl.published.Newest()
	return cut.Slot.Serial
}

// requests counts the REQUESTs that were sent.
func (n *memNet) requestsSent() (count int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, f := range n.sent {
		if c, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := c.Payload.(record.Request); ok {
				count++
			}
		}
	}
	return count
}

// cutAt loses the k-th envelope from now on between A and C, and every later
// one, and ends their session on both sides, as a broken connection does. The
// returned function reports how many envelopes were seen.
func (c *clientWorld) cutAt(k int64) (seen func() int64) {
	var count atomic.Int64
	c.net.lose.set(func(f transport.Frame) bool {
		if f.Session != c.ac {
			return false
		}
		n := count.Add(1)
		if n == k {
			for _, i := range []int{roleA, roleC} {
				go c.nodes[i].r.CloseSession(c.ac)
			}
		}
		return k > 0 && n >= k
	})
	return count.Load
}

// The connection to A is lost at every single message of a CREATE in turn. The
// call always completes, never with a success that is not published, never as
// "not done" once the REQUEST left, and the REQUEST is sent at most once. The
// last cases, where the cut comes too late, succeed.
func TestClientSessionLostAtEveryMessage(t *testing.T) {
	whole := newClientWorld(t, 100, time.Second)
	seen := whole.cutAt(0)
	r, err := whole.create(roleC, "file")
	if err != nil || whole.code(r) != fsapi.OK {
		t.Fatalf("without a cut: %v", err)
	}
	whole.net.settle()
	total := seen()
	var inDoubt, done int
	for k := int64(1); k <= total+1; k++ {
		c := newClientWorld(t, 100+uint64(k), time.Second)
		c.cutAt(k)
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatalf("cut %d: %v", k, err)
		}
		switch code := c.code(r); code {
		case fsapi.OK:
			done++
			if c.published() != 1 {
				t.Fatalf("cut %d: success, but A published nothing", k)
			}
		case fsapi.IO:
			inDoubt++
		default:
			t.Fatalf("cut %d: %v for a mutation in doubt", k, code)
		}
		if n := c.net.requestsSent(); n != 1 {
			t.Fatalf("cut %d: %d REQUESTs", k, n)
		}
	}
	if inDoubt < 5 || done == 0 {
		t.Fatalf("%d messages: %d in doubt, %d done", total, inDoubt, done)
	}
}

// A's answer can arrive before the Send of the request has returned. It ends
// the wait and must not cancel that Send: the transport closes a connection
// whose Send is cancelled, and with it every other call of the session.
func TestClientReplyDoesNotCancelTheSend(t *testing.T) {
	c := newClientWorld(t, 150, 2*gcWait)
	r, err := c.create(roleC, "file")
	if err != nil || c.code(r) != fsapi.OK {
		t.Fatalf("create: %v", err)
	}
	c.net.settle()
	k := c.clients[roleC]
	answered := func() bool {
		k.replies.mu.Lock()
		defer k.replies.mu.Unlock()
		for _, w := range k.replies.waiting {
			if w.reply != nil {
				return true
			}
		}
		return false
	}
	var checked atomic.Int64
	c.net.sending.set(func(ctx context.Context, f transport.Frame) {
		m, err := record.DecodeControl(f.Body)
		if err != nil {
			return
		}
		switch m.Payload.(type) {
		case record.Request, record.ReadRequest:
			// An origin that notes the denial itself first waits for its own
			// Submit, so a denial may not overtake. A read's answer always can.
			// It comes, so the wait for it is long: a second was too short on a loaded machine.
			_, read := m.Payload.(record.ReadRequest)
			limit := time.Second
			if read {
				limit = gcWait
			}
			for deadline := time.Now().Add(limit); !answered() && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
			if read && !answered() || ctx.Err() != nil {
				t.Errorf("%T: answered %v, its Send: %v", m.Payload, answered(), ctx.Err())
			}
			checked.Add(1)
		}
	})
	if r, err = c.create(roleC, "file"); err != nil || c.code(r) != fsapi.Exists {
		t.Fatalf("a denied create: %v", err)
	}
	root, err := k.Root()
	if err != nil {
		t.Fatal(err)
	}
	if r, err = c.dispatch(roleC, fsapi.Command{Operation: fsapi.Getattr, Object: root}); err != nil || c.code(r) != fsapi.OK {
		t.Fatalf("a read: %v", err)
	}
	if checked.Load() != 2 {
		t.Fatalf("checked %d sends", checked.Load())
	}
}

// Without a session with A nothing is admitted and nothing is sent.
func TestClientWithoutSessionSendsNothing(t *testing.T) {
	c := newClientWorld(t, 200, time.Second)
	c.nodes[roleC].r.CloseSession(c.ac)
	if _, err := c.create(roleC, "file"); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("dispatch without a session: %v", err)
	}
	// The same when the session ends between Dispatch and the call itself.
	root, err := c.clients[roleC].Root()
	if err != nil {
		t.Fatal(err)
	}
	call := clientCall{request: fsapi.NewRequest(fsapi.Cred{}), command: fsapi.Command{Operation: fsapi.Create, Mount: c.authority.Volumes[0].Volume, Parent: root, Name: "file", Mode: 0o644, Flags: clientFlags}}
	if r := c.clients[roleC].mutate(call); r.Code != fsapi.Unavailable {
		t.Fatalf("a call without a session: %v", r.Code)
	}
	if n := c.net.requestsSent(); n != 0 {
		t.Fatalf("%d REQUESTs", n)
	}
}

// Close ends a mutation that was sent as in doubt and one that still waits as
// not done; afterwards nothing is admitted.
func TestClientClose(t *testing.T) {
	c := newClientWorld(t, 300, time.Second)
	lost := make(chan struct{}, 1)
	c.net.lose.set(func(f transport.Frame) bool {
		if f.Session == c.ac && f.Kind == transport.Data { // A's grant
			select {
			case lost <- struct{}{}:
			default:
			}
			return true
		}
		return false
	})
	first, err := c.create(roleC, "first")
	if err != nil {
		t.Fatal(err)
	}
	<-lost
	second, err := c.create(roleC, "second")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.clients[roleC].Close(); err != nil {
		t.Fatal(err)
	}
	if a, b := c.code(first), c.code(second); a != fsapi.IO || b != fsapi.Unavailable {
		t.Fatalf("the sent one %v, the waiting one %v", a, b)
	}
	if _, err := c.create(roleC, "third"); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("after Close: %v", err)
	}
}

// A read that A does not answer ends at the read timeout, on a session that
// stays; before the first published slot A has no cut to answer from.
func TestClientReadTimeout(t *testing.T) {
	c := newClientWorld(t, 400, 50*time.Millisecond)
	root, err := c.clients[roleC].Root()
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.dispatch(roleC, fsapi.Command{Operation: fsapi.Getattr, Object: root})
	if err != nil || c.code(r) != fsapi.Unavailable {
		t.Fatalf("an unanswered read: %v", err)
	}
	if !c.nodes[roleC].r.SessionReady(c.ac) {
		t.Fatal("the session ended")
	}
}

// Beyond the bounds a call is refused at once with Busy.
func TestClientBounds(t *testing.T) {
	c := newClientWorld(t, 500, time.Minute)
	c.net.lose.set(func(f transport.Frame) bool { return f.Session == c.ac })
	root, err := c.clients[roleC].Root()
	if err != nil {
		t.Fatal(err)
	}
	for name, dispatch := range map[string]func(int) error{
		"reads": func(int) error {
			_, err := c.dispatch(roleC, fsapi.Command{Operation: fsapi.Getattr, Object: root})
			return err
		},
		"mutations": func(i int) error {
			_, err := c.create(roleC, fmt.Sprint(i))
			return err
		},
	} {
		n := 0
		for err = nil; err == nil && n < 1000; n++ {
			err = dispatch(n)
		}
		if !errors.Is(err, fsapi.Busy) || n < clientQueue || n > clientQueue+2 {
			t.Fatalf("%s: %v after %d", name, err, n)
		}
	}
}

// The nodes agree on the root, which depends on the authority alone.
func TestClientRootIsShared(t *testing.T) {
	c := newClientWorld(t, 600, time.Second)
	want, err := c.clients[roleA].Root()
	if err != nil {
		t.Fatal(err)
	}
	for i, k := range c.clients {
		if got, err := k.Root(); err != nil || got != want {
			t.Fatalf("node %d: root %v, %v, want %v", i, got, err, want)
		}
	}
	if authorityID(record.Hash{1}, "ROOT") == authorityID(record.Hash{2}, "ROOT") || authorityID(record.Hash{1}, "ROOT") == authorityID(record.Hash{1}, "ROOT-CREATION") {
		t.Fatal("IDs of different authorities or purposes are equal")
	}
}

func TestPrepareClientRefuses(t *testing.T) {
	good := func() ReplicationConfig {
		return ReplicationConfig{Roles: &RoleConfig{Limits: simLimits}, Carrier: &CarrierOptions{}, Client: &ClientOptions{}}
	}
	gated := func(c *ReplicationConfig) {
		c.SnapshotGate, c.Checkpoints = true, &CheckpointOptions{FromCatchUp: true}
	}
	for name, edit := range map[string]func(*ReplicationConfig){
		"no roles":                      func(c *ReplicationConfig) { c.Roles = nil },
		"no carrier":                    func(c *ReplicationConfig) { c.Carrier = nil },
		"another planner":               func(c *ReplicationConfig) { c.Carrier.Planner = (&memNet{}).plan },
		"another observer":              func(c *ReplicationConfig) { c.Carrier.Observe = (&memNet{}).observe },
		"snapshot gate":                 func(c *ReplicationConfig) { c.SnapshotGate = true },
		"gated producer without a gate": func(c *ReplicationConfig) { gated(c); c.SnapshotGate = false },
		"gate and the own producer":     func(c *ReplicationConfig) { gated(c); c.Client.Checkpoints = &ClientCheckpoints{} },
		"gate and retirement":           func(c *ReplicationConfig) { gated(c); c.Client.Retirement = true },
		"gate and checkpoints without retirement": func(c *ReplicationConfig) {
			c.SnapshotGate, c.Client.Checkpoints = true, &ClientCheckpoints{}
		},
		"gate, the own producer and numbers": func(c *ReplicationConfig) {
			c.SnapshotGate, c.Client = true, &ClientOptions{Checkpoints: &ClientCheckpoints{}, Retirement: true, Numbered: true}
		},
		"gate and numbers":              func(c *ReplicationConfig) { gated(c); c.Client.Numbered = true },
		"gate and the internal planner": func(c *ReplicationConfig) { gated(c); c.PlanSnapshotRequests = true },
		"negative timeout":              func(c *ReplicationConfig) { c.Client.ReadTimeout = -1 },
		"negative wait":                 func(c *ReplicationConfig) { c.Client.HolderWait = -1 },
	} {
		c := good()
		edit(&c)
		n := &Node{}
		if _, err := n.prepareClient(c); err == nil || n.client != nil {
			t.Errorf("%s: accepted", name)
		}
	}
	n := &Node{}
	c := good()
	c.Client = nil
	got, err := n.prepareClient(c)
	if err != nil || n.client != nil || got.Roles != c.Roles || got.Carrier != c.Carrier || got.Roles.planner != nil {
		t.Fatalf("without the option: %+v, %v", got, err)
	}
	c = good()
	gated(&c)
	if _, err = n.prepareClient(c); err != nil || n.client.gateWait == 0 {
		t.Fatalf("with the gate: %v", err)
	}
	n = &Node{}
	c = good()
	roles := c.Roles
	if got, err = n.prepareClient(c); err != nil || roles.planner != nil || got.Roles.planner == nil || got.Carrier.Planner == nil || got.Carrier.Observe == nil {
		t.Fatalf("with the option: %+v, %v", got, err)
	}
}

// Only a reply on the call's own session, from A, that ends the request wakes
// the call; the first one counts.
func TestClientRepliesMatchTheirSession(t *testing.T) {
	id := func(s string) record.UUID { return sim.UUID(700, s) }
	header := record.ControlHeader{Session: id("session"), Sender: record.Launch{Node: id("c")}, Receiver: record.Launch{Node: id("a")}}
	replies := clientReplies{waiting: map[fsapi.UUID]*waiter{}}
	ctx, call := replies.add(t.Context(), id("operation"), header)
	reply := func(h record.ControlHeader, operation record.UUID, state uint8) {
		replies.observe(record.NormalControl{Header: h, Payload: record.RequestReply{Operation: operation, State: state, Code: uint16(fsapi.Exists)}})
	}
	other := reversed(header)
	other.Session = id("other session")
	reply(other, id("operation"), replyDenied)
	reply(header, id("operation"), replyDenied) // not from A
	reply(reversed(header), id("other operation"), replyDenied)
	reply(reversed(header), id("operation"), 1) // still under way
	replies.ended(id("other session"))
	if ctx.Err() != nil || call.reply != nil {
		t.Fatalf("woken by a reply that is not the call's: %+v", call.reply)
	}
	reply(reversed(header), id("operation"), replyDenied)
	reply(reversed(header), id("operation"), replyBusy)
	got := replies.take(id("operation"), call)
	if ctx.Err() == nil || got == nil || len(replies.waiting) != 0 {
		t.Fatal("the call's reply did not end its wait")
	}
	if code, ok := denial(*got); !ok || code != fsapi.Exists {
		t.Fatalf("denial %v, %v", code, ok)
	}
	ctx, call = replies.add(t.Context(), id("second"), header)
	replies.ended(header.Session)
	if ctx.Err() == nil || replies.take(id("second"), call) != nil {
		t.Fatal("the session's end did not wake the call without a reply")
	}
}
