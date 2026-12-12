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
}

// Rejection is a message an authorizer refused; its handler never ran.
type Rejection struct {
	Message *Message
	Err     error
}

type link struct {
	from, to Node
	class    transport.Class
}

// Bus delivers messages FIFO per (sender, receiver, class) link and picks
// the next link with a seeded generator, so classes and peers interleave
// differently per seed while each link keeps its order.
type Bus struct {
	w      *World
	mu     sync.Mutex
	seq    int
	queues map[link][]*Message
	held   []*Message
	rand   *rand.Rand
	faults []Fault
	// Log lists delivered labels in order; Rejected and Failed keep
	// authorizer refusals and handler errors for the test to inspect.
	Log      []string
	Rejected []Rejection
	Failed   []error
}

func newBus(w *World) *Bus {
	return &Bus{w: w, queues: map[link][]*Message{}, rand: rand.New(rand.NewPCG(w.Seed, 0x5eed))}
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

func (b *Bus) enqueue(m *Message) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	m.Seq = b.seq
	k := link{m.From, m.To, m.Frame.Class}
	b.queues[k] = append(b.queues[k], m)
}

// Pending reports how many queued messages carry label.
func (b *Bus) Pending(label string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, q := range b.queues {
		for _, m := range q {
			if m.Label == label {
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
func (b *Bus) next() *Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	links := make([]link, 0, len(b.queues))
	for k, q := range b.queues {
		if len(q) > 0 {
			links = append(links, k)
		}
	}
	if len(links) == 0 {
		return nil
	}
	slices.SortFunc(links, func(x, y link) int {
		return cmp.Or(cmp.Compare(x.from, y.from), cmp.Compare(x.to, y.to), cmp.Compare(x.class, y.class))
	})
	k := links[b.rand.IntN(len(links))]
	m := b.queues[k][0]
	b.queues[k] = b.queues[k][1:]
	return m
}

// Step delivers one message. It reports false when nothing is queued.
func (b *Bus) Step() bool {
	m := b.next()
	if m == nil {
		return false
	}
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
		return true
	case Hold:
		b.held = append(b.held, m)
		return true
	case Duplicate:
		copied := *m
		copied.Copy = true
		b.enqueue(&copied)
	}
	b.deliver(m)
	return true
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

// Run delivers messages and lets A dispatch until nothing is queued.
func (w *World) Run() {
	w.T.Helper()
	for range 20000 {
		w.A.pump()
		w.History.poll()
		if !w.Bus.Step() {
			w.A.pump()
			w.History.poll()
			if w.Bus.empty() {
				return
			}
		}
	}
	w.fatal("simtest: bus did not quiesce")
}

func (b *Bus) empty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, q := range b.queues {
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
		w.A.pump()
		w.History.poll()
		if cond() {
			return
		}
		if !w.Bus.Step() {
			w.fatal("simtest: bus drained before the condition held")
		}
	}
	w.fatal("simtest: condition never held")
}
