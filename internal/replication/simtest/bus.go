package simtest

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/transport"
)

// Action is a fault's verdict on one message about to be delivered.
type Action uint8

const (
	Deliver   Action = iota // Deliver runs the handler.
	Drop                    // Drop loses the message.
	Hold                    // Hold parks the message until Release.
	Duplicate               // Duplicate delivers it and queues an exact copy.
)

// Fault inspects one message before delivery. The first non-Deliver verdict
// of the installed faults applies.
type Fault func(*Message) Action

// Message is one in-process control or DATA message. Frame is the transport
// frame both authorizers check; Label names the protocol step.
type Message struct {
	Seq      int
	From, To Node
	Label    string
	Frame    transport.Frame
	// Unchecked marks a REQUEST: G-09 leaves its document unencodable, so it
	// is the only message that bypasses the authorizers.
	Unchecked bool
	// Copy marks a duplicate the bus made; faults see it like any message.
	Copy    bool
	deliver func() error
	bus     *Bus // the sending closure's view of the bus
}

// Rejection is a message an authorizer refused; its handler never ran.
type Rejection struct {
	Message *Message
	Err     error
}

// link is one FIFO queue: physical sender and receiver machines, class and
// closure (each closure's session between two machines is its own).
type link struct {
	from, to int
	class    transport.Class
	closure  int
}

// wire is the host's shared transport: per-link FIFO queues and the seeded
// link choice that interleaves every closure's traffic, so classes, peers
// and closures interleave differently per seed while each link keeps its
// order.
type wire struct {
	mu     sync.Mutex
	seq    int
	queues map[link][]*Message
	rand   *rand.Rand
}

func newWire(seed uint64) *wire {
	return &wire{queues: map[link][]*Message{}, rand: rand.New(rand.NewPCG(seed, 0x5eed))}
}

// Bus is one closure's view of the host's wire: the closure's faults and
// held messages, and what was delivered, refused or failed for it. Faults
// see only the closure's own messages.
type Bus struct {
	w      *World
	wire   *wire
	held   []*Message
	faults []Fault
	// Log lists delivered labels in order; Rejected and Failed keep
	// authorizer refusals and handler errors for the test to inspect.
	Log      []string
	Rejected []Rejection
	Failed   []error
}

// Fault installs a fault for every later delivery.
func (b *Bus) Fault(f Fault) { b.faults = append(b.faults, f) }

// ClearFaults removes every installed fault.
func (b *Bus) ClearFaults() { b.faults = nil }

func (b *Bus) send(from, to Node, label string, kind transport.Kind, class transport.Class, body []byte, deliver func() error) {
	src, dst := b.w.machines[from].launch(), b.w.machines[to].launch()
	f := transport.Frame{Kind: kind, Class: class, Session: b.w.Session(from, to), Source: src.Node, SourceIncarnation: src.Incarnation,
		Destination: dst.Node, DestinationIncarnation: dst.Incarnation, Body: body}
	b.enqueue(&Message{From: from, To: to, Label: label, Frame: f, deliver: deliver})
}

// enqueue queues a closure message on the link of its physical machines.
func (b *Bus) enqueue(m *Message) {
	m.bus = b
	r := b.w.Rotation
	b.wire.enqueue(m, link{r[m.From], r[m.To], m.Frame.Class, b.w.index})
}

func (x *wire) enqueue(m *Message, k link) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.seq++
	m.Seq = x.seq
	x.queues[k] = append(x.queues[k], m)
}

// Pending reports how many of the closure's queued messages carry label.
func (b *Bus) Pending(label string) int {
	b.wire.mu.Lock()
	defer b.wire.mu.Unlock()
	n := 0
	for _, q := range b.wire.queues {
		for _, m := range q {
			if m.bus == b && m.Label == label {
				n++
			}
		}
	}
	return n
}

// Release re-queues held messages matching keep, in their original order.
func (b *Bus) Release(keep func(*Message) bool) int {
	var out []*Message
	n := 0
	for _, m := range b.held {
		if keep(m) {
			b.enqueue(m)
			n++
		} else {
			out = append(out, m)
		}
	}
	b.held = out
	return n
}

// Held returns the parked messages.
func (b *Bus) Held() []*Message { return slices.Clone(b.held) }

// next pops the head of one nonempty link chosen by the seeded generator.
// With one closure the order is the historical single-world one.
func (x *wire) next() *Message {
	x.mu.Lock()
	defer x.mu.Unlock()
	links := make([]link, 0, len(x.queues))
	for k, q := range x.queues {
		if len(q) > 0 {
			links = append(links, k)
		}
	}
	if len(links) == 0 {
		return nil
	}
	slices.SortFunc(links, func(p, q link) int {
		return cmp.Or(cmp.Compare(p.from, q.from), cmp.Compare(p.to, q.to), cmp.Compare(p.class, q.class), cmp.Compare(p.closure, q.closure))
	})
	k := links[x.rand.IntN(len(links))]
	m := x.queues[k][0]
	x.queues[k] = x.queues[k][1:]
	return m
}

// Step delivers one message of any closure on the host's wire, under the
// faults of the message's closure. It reports false when nothing is queued.
func (b *Bus) Step() bool { return b.wire.step() }

func (x *wire) step() bool {
	m := x.next()
	if m == nil {
		return false
	}
	m.bus.apply(m)
	return true
}

// apply runs the closure's faults on one of its messages and delivers it
// unless dropped or held.
func (b *Bus) apply(m *Message) {
	action := Deliver
	for _, f := range b.faults {
		if a := f(m); a != Deliver {
			action = a
			break
		}
	}
	switch action {
	case Drop:
		b.Log = append(b.Log, "drop "+m.Label)
		return
	case Hold:
		b.held = append(b.held, m)
		return
	case Duplicate:
		copied := *m
		copied.Copy = true
		b.enqueue(&copied)
	}
	b.deliver(m)
}

func (b *Bus) deliver(m *Message) {
	from, to := b.w.machines[m.From], b.w.machines[m.To]
	if to.down {
		b.Log = append(b.Log, "lost "+m.Label)
		return
	}
	if !m.Unchecked {
		if err := b.check(from, to, m); err != nil {
			b.Rejected = append(b.Rejected, Rejection{Message: m, Err: err})
			b.Log = append(b.Log, "reject "+m.Label)
			return
		}
	}
	b.Log = append(b.Log, m.Label)
	if err := m.deliver(); err != nil {
		b.Failed = append(b.Failed, fmt.Errorf("%s %s->%s: %w", m.Label, from.name, to.name, err))
	}
}

// check runs the sender's outgoing and the receiver's incoming normal-role
// authorization. The sender checks against the lifetime the frame addresses,
// not the receiver's current one: a frame queued for an incarnation that
// since restarted is the sender's legitimate send, and only the new lifetime
// may refuse it. A crashed sender's queued bytes still arrive (Crash keeps
// queued frames); only the receiver's view decides then.
func (b *Bus) check(from, to *machine, m *Message) error {
	if !from.down && from.launch().Incarnation == m.Frame.SourceIncarnation {
		peer := to.identity()
		peer.Incarnation = m.Frame.DestinationIncarnation
		if err := from.auth.Check(peer, m.Frame, transport.Outgoing); err != nil {
			return fmt.Errorf("sender %s: %w", from.name, err)
		}
	}
	sender := from.identity()
	sender.Incarnation = m.Frame.SourceIncarnation
	if err := to.auth.Check(sender, m.Frame, transport.Incoming); err != nil {
		return fmt.Errorf("receiver %s: %w", to.name, err)
	}
	return nil
}

// Run delivers messages and lets every closure's A dispatch until nothing
// is queued on the host's wire: the closures share the bus, so one closure's
// run also moves the others' traffic.
func (w *World) Run() {
	w.T.Helper()
	for range 20000 {
		w.host.pump()
		if !w.Bus.Step() {
			w.host.pump()
			if w.host.wire.empty() {
				return
			}
		}
	}
	w.fatal("simtest: bus did not quiesce")
}

// pump lets every closure's A dispatch and records its replies.
func (h *Host) pump() {
	for _, c := range h.closures {
		c.A.pump()
		c.History.poll()
	}
}

func (x *wire) empty() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, q := range x.queues {
		if len(q) > 0 {
			return false
		}
	}
	return true
}

// RunUntil delivers messages until cond holds; it fails if the bus drains
// first.
func (w *World) RunUntil(cond func() bool) {
	w.T.Helper()
	for range 20000 {
		w.host.pump()
		if cond() {
			return
		}
		if !w.Bus.Step() {
			w.fatal("simtest: bus drained before the condition held")
		}
	}
	w.fatal("simtest: condition never held")
}
