package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// gateLife is an A that does everything that it does in a daemon, and what it wrote into its
// stream and sent, in order. The names are random and the times real, so a line has kinds,
// lengths and receivers.
type gateLife struct {
	*retireWorld
	mu    sync.Mutex
	lines []string
	each  func() // before a line is noted, or nil
	lose  func(transport.Frame) bool

	granted uint64 // the highest slot of a grant that A wrote or sent
}

func (g *gateLife) note(format string, args ...any) {
	g.mu.Lock()
	each := g.each
	g.mu.Unlock()
	if each != nil {
		each()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lines = append(g.lines, fmt.Sprintf(format, args...))
}

func (g *gateLife) all() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.lines)
}

// notedJournals note every frame that A writes.
type notedJournals struct {
	Journals
	g *gateLife
}

type notedSource struct {
	*segment.OriginSource
	g *gateLife
}

func (j notedJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	src, next, err := j.Journals.Open(ctx, stream)
	if err != nil {
		return nil, 0, err
	}
	return notedSource{src.(*segment.OriginSource), j.g}, next, nil
}

func (s notedSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	s.g.grant(frame)
	s.g.note("append %s", bodyName(frame))
	return s.OriginSource.Append(ctx, frame)
}

// grant notes the slot of a grant.
func (g *gateLife) grant(body []byte) {
	r, err := record.DecodeNormal(body)
	if p, ok := r.Payload.(record.NormalGrant); err == nil && ok {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.granted = max(g.granted, p.Slot.Serial)
	}
}

// bodyName is the kind of a frame or control body, with what it says in one number.
func bodyName(body []byte) string {
	if c, err := record.DecodeControl(body); err == nil {
		switch p := c.Payload.(type) {
		case record.RequestReply:
			return fmt.Sprintf("%T state %d code %d", p, p.State, p.Code)
		case record.CancelReply:
			return fmt.Sprintf("%T state %d", p, p.State)
		case record.ReadReply:
			return fmt.Sprintf("%T slot %d code %d", p, p.Cut.Slot.Serial, p.Code)
		case record.Published:
			return fmt.Sprintf("%T slot %d", p, p.Visible.Slot.Serial)
		}
		return fmt.Sprintf("%T", c.Payload)
	}
	r, err := record.DecodeNormal(body)
	if err != nil {
		return fmt.Sprintf("%d bytes", len(body))
	}
	if a, ok := r.Payload.(record.MemoryAcceptance); ok {
		return fmt.Sprintf("%T phase %d at %d", a, a.Phase, r.Sequence)
	}
	return fmt.Sprintf("%T at %d", r.Payload, r.Sequence)
}

func newGateLife(t *testing.T, seed uint64, edit ...func(*RoleConfig)) *gateLife {
	t.Helper()
	g := &gateLife{}
	nodes := 0
	edit = append(edit, func(c *RoleConfig) {
		if nodes == roleA {
			c.Journals = notedJournals{c.Journals, g}
		}
		nodes++
	})
	g.retireWorld = newRetireWorld(t, seed, 3, edit...)
	g.nodes[roleA].r.OnSessionClose(func(id record.UUID) { // as the end of a socket does
		for _, i := range []int{roleB, roleC} {
			go g.nodes[i].r.CloseSession(id)
		}
	})
	a := g.nodes[roleA].launch.Node
	g.net.lose.set(func(f transport.Frame) bool {
		if f.Source == a {
			g.grant(f.Body)
			g.note("to %v: %s", f.Destination == g.nodes[roleC].launch.Node, bodyName(f.Body))
		}
		g.mu.Lock()
		lose := g.lose
		g.mu.Unlock()
		return lose != nil && lose(f)
	})
	return g
}

func (g *gateLife) losing(lose func(transport.Frame) bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lose = lose
}

func (g *gateLife) says(what string, args ...any) {
	g.net.settle()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lines = append(g.lines, "-> "+what+fmt.Sprint(args...))
}

// try creates name at node i and says how it ended.
func (g *gateLife) try(i int, name string) {
	r, err := g.create(i, name)
	if err != nil {
		g.says("create ", err)
		return
	}
	g.says("create ", g.code(r))
}

// read looks "one" up at node i. Without a session with A the call is not taken.
func (g *gateLife) read(i int) fsapi.Errno {
	g.t.Helper()
	r, err := g.dispatch(i, fsapi.Command{Operation: fsapi.Lookup, Parent: g.rootOf(i), Name: "one", Unreferenced: true})
	if errors.Is(err, ErrNotReady) && errors.Is(err, fsapi.Unavailable) {
		return fsapi.Unavailable
	}
	if err != nil {
		g.t.Fatal(err)
	}
	return g.code(r)
}

// life is everything that moves A's stream or shows its cut: writes of two nodes, a denial, reads,
// an answer once more, a CANCEL, a holder that is lost and returns while another one waits, and a
// checkpoint that retires claims.
func (g *gateLife) life() {
	g.try(roleC, "one")
	g.try(roleB, "two")
	g.try(roleC, "one") // denied
	read := func() {
		g.says("read ", g.read(roleC))
	}
	read()
	if first := g.talks()[1]; first != nil && first.result != nil {
		_ = g.net.carriers[roleC].Data(g.t.Context(), g.nodes[roleA].launch, first.result)
		_ = g.net.send(roleC, roleA, first.durable)
		g.says("again")
	}
	_ = g.net.send(roleC, roleA, record.Cancel{Operation: id(99)})
	g.says("cancel")
	// C's fragment is lost, and C with it, so that its slot stays open.
	var lost atomic.Bool
	gone := make(chan struct{})
	g.losing(func(f transport.Frame) bool {
		if ref, err := record.NormalReference(f.Body); err != nil || f.Kind != transport.Data || ref.Kind != record.NormalFragmentKind {
			return lost.Load() && f.Session == g.ac
		}
		if !lost.Swap(true) {
			close(gone)
		}
		return true
	})
	r, err := g.create(roleC, "held")
	if err == nil {
		ended := make(chan struct{})
		go func() { _ = g.code(r); close(ended) }()
		select {
		case <-gone:
		case <-ended: // a stop came first (gate_stop_test.go)
		}
		g.away(roleC, g.ac)
		<-ended
	}
	g.says("lost")
	g.try(roleB, "behind") // the sweep denies it
	g.losing(nil)
	g.ac = g.net.open(roleA, roleC)
	g.says("back")
	g.try(roleB, "after")
	g.copies.feedAll()
	err = g.p.pass(g.t.Context())
	g.says("pass ", err == nil, len(g.live()))
	read()
}

// goldenGate is the trace of life() on f945bc99, before A's steps had a right.
const goldenGate = "6a981d2276d049b83e6477d3192fd6476f76f8316243d38efebfbd10bc06d92a"

// Without the key, and with a right that nobody stops, A writes and sends the same as before there
// were rights.
func TestTheGateChangesNothing(t *testing.T) {
	for _, with := range []bool{false, true} {
		var edit []func(*RoleConfig)
		if with {
			edit = append(edit, withRights)
		}
		g := newGateLife(t, 9300, edit...)
		if had := g.closureOfA() != nil && g.nodes[roleA].r.roles.cfg.rights != nil; had != with {
			t.Fatal("rights:", had)
		}
		g.life()
		all := strings.Join(g.all(), "\n")
		sum := sha256.Sum256([]byte(all))
		if hex.EncodeToString(sum[:]) != goldenGate {
			t.Errorf("rights %v: %x\n%s", with, sum, all)
		}
	}
}
