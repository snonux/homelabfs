package normalnode

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// tellingPair is C, which takes a PROGRESS, and B, which wrote the receiver checkpoints 2 to
// count+1 for one stream of C. No push ran.
type tellingPair struct {
	*catchUpNet
	session record.UUID
	cks     []receiver.Checkpoint
}

func newTellingPair(t *testing.T, seed uint64, count int) *tellingPair {
	t.Helper()
	n, session := pushingPair(t, seed)
	p := &tellingPair{catchUpNet: n, session: session}
	n.tr[roleB].own = &ownJournals{}
	p.write(count)
	return p
}

func (p *tellingPair) write(count int) {
	p.w.t.Helper()
	s := p.stream(roleC, "c")
	for range count {
		k := uint64(len(p.cks) + 1)
		last, err := record.NormalReference(p.frame(s, roleC, k))
		if err != nil {
			p.w.t.Fatal(err)
		}
		c := p.checkpointOf(roleB, k+1, s, last)
		p.cks = append(p.cks, c)
		p.tr[roleB].own.wrote(c.Ref, c.Frame)
	}
}

func (p *tellingPair) link() carrierLink {
	p.w.t.Helper()
	l, err := p.carriers[roleB].link(p.w.nodes[roleC].launch)
	if err != nil {
		p.w.t.Fatal(err)
	}
	return l
}

// has wants C to keep exactly the checkpoints from k on, and no request for a new start.
func (p *tellingPair) has(k int) {
	p.w.t.Helper()
	kept := func() (out []uint64) {
		_ = p.tr[roleC].kept.each(p.stream(roleB, "own"), func(ref record.NormalRef, _ []byte) error {
			out = append(out, ref.Sequence)
			return nil
		})
		slices.Sort(out)
		return out
	}
	var want []uint64
	for _, c := range p.cks[k:] {
		want = append(want, c.Ref.Sequence)
	}
	p.await("the checkpoints", func() bool { return slices.Equal(kept(), want) })
	table := p.tr[roleC].table
	table.mu.Lock()
	defer table.mu.Unlock()
	if e := table.latest[p.w.nodes[roleB].launch][p.stream(roleC, "c")]; e.restart != 0 {
		p.w.t.Fatal("C was asked to start again")
	}
}

// Every checkpoint goes before the DURABLE, each once on a session, also beside a push.
func TestCheckpointsGoBeforeADurable(t *testing.T) {
	p := newTellingPair(t, 9101, 3)
	b := p.tr[roleB]
	b.tellBefore(t.Context(), p.link())
	p.has(0)
	b.tellBefore(t.Context(), p.link())
	p.write(2)
	for range 2 * progressSteady {
		b.push(t.Context(), p.cks[len(p.cks)-1:])
	}
	b.tellBefore(t.Context(), p.link())
	p.write(1)
	b.tellBefore(t.Context(), p.link())
	p.has(0)
	if !p.w.nodes[roleB].r.SessionReady(p.session) {
		t.Fatal("the session ended")
	}
}

// What was on its way as a session ended comes again, but only to a peer that named its own
// journal: another one ends its session over a PROGRESS that is older than one it has.
func TestANewSessionTellsAgain(t *testing.T) {
	for _, names := range []bool{true, false} {
		p := newTellingPair(t, 9102, 3)
		b, first := p.tr[roleB], 3
		b.tellBefore(t.Context(), p.link())
		p.has(0)
		p.tr[roleC].kept = keptProgress{} // as if they had been lost
		p.write(1)
		l := p.link()
		if err := l.link.(*SocketLink).Close(); err != nil {
			t.Fatal(err)
		}
		p.await("the end of the session", func() bool { return !p.w.nodes[roleC].r.SessionReady(p.session) })
		id, _ := p.open(roleC, roleB)
		next := p.link()
		if next.header.Session != id || next.header.Session == l.header.Session {
			t.Fatal("no new session")
		}
		if names {
			next.journal, first = &record.NormalRef{}, 0
		}
		b.tellBefore(t.Context(), next)
		p.has(first)
		if !p.w.nodes[roleB].r.SessionReady(id) {
			t.Fatal("the session ended")
		}
	}
}

// A peer that did not show yet that it takes a PROGRESS gets none, and all as it does.
func TestCheckpointsWaitForAPeerThatTakesThem(t *testing.T) {
	p := newTellingPair(t, 9103, 2)
	b, c := p.tr[roleB], p.w.nodes[roleC].launch
	b.mu.Lock()
	delete(b.takes, c.Node)
	b.mu.Unlock()
	b.tellBefore(t.Context(), p.link())
	b.showsItTakes(c)
	if d := b.toldTo(c.Node); d.upTo != 3 {
		t.Fatal("not told as the peer showed that it takes them", d.upTo)
	}
	p.has(0)
}

// Without a DURABLE nothing goes ahead of the push, which knows when a peer is ready.
func TestNothingIsToldWithoutADurable(t *testing.T) {
	p := newTellingPair(t, 9104, 2)
	p.tr[roleB].showsItTakes(p.w.nodes[roleC].launch)
	if d := p.tr[roleB].toldTo(p.w.nodes[roleC].launch.Node); d.upTo != 0 {
		t.Fatal(d.upTo)
	}
}

// The carrier tells before it sends the DURABLE, and before nothing else.
func TestTheCarrierTellsBeforeADurable(t *testing.T) {
	p := newTellingPair(t, 9105, 0)
	s, l, told := p.carriers[roleB], p.link(), 0
	tell := tellOwn(func(context.Context, carrierLink) { told++ })
	s.tells.Store(&tell)
	ref, err := record.NormalReference(p.frame(p.stream(roleB, "own"), roleB, 2))
	if err != nil {
		t.Fatal(err)
	}
	for want, payload := range []any{record.Cancel{Operation: ref.Stream.Journal}, record.Durable{Stream: ref.Stream, Through: 2, Last: ref}} {
		_ = s.Control(t.Context(), l.launch, record.NormalControl{Header: l.header, Payload: payload})
		if told != want {
			t.Fatalf("%T: told %d times", payload, told)
		}
	}
}

// keptOwn bounds what may go in one burst, and what every replica has goes.
func TestOwnCheckpointsAreBounded(t *testing.T) {
	p := newTellingPair(t, 9106, keptOwn+5)
	own := p.tr[roleB].own
	if k := own.kept(); len(k) != keptOwn || k[0].ref != p.cks[5].Ref {
		t.Fatal(len(k))
	}
	last := p.cks[len(p.cks)-1].Ref
	own.drop(last.Stream, last.Sequence-1)
	if k := own.kept(); len(k) != 1 || k[0].ref != last {
		t.Fatal(len(k))
	}
	if keptOwn+pushFrames > maxInbox/4 {
		t.Fatal("a burst may fill the peer's inbox")
	}
}

// The manifest names the first frame of the own journal, and the peer keeps it past the session.
func TestAManifestNamesTheFirstFrame(t *testing.T) {
	c := newCatchUpWorldWith(t, 9107, CatchUpOptions{}, catchUpLimits, func(*catchUpWorld) {})
	first, launch := c.own(roleB), c.w.nodes[roleB].launch
	c.write(roleB, 2)
	frame, _, err := func() ([]byte, record.NormalRef, error) {
		cur, err := first.Cursor(t.Context(), nil)
		if err != nil {
			return nil, record.NormalRef{}, err
		}
		return cur.Next(t.Context())
	}()
	if err != nil {
		t.Fatal(err)
	}
	want, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	id, link := c.open(roleB, roleA)
	got, ok := c.carriers[roleA].begins(launch.Node)
	if !ok || got != want {
		t.Fatal(got, ok)
	}
	l, err := c.carriers[roleB].link(c.w.nodes[roleA].launch)
	if err != nil || l.journal != nil && l.journal.Stream.Origin != l.launch.Node {
		t.Fatal(err, l.journal)
	}
	_ = link.Close()
	c.await("the end of the session", func() bool { return !c.w.nodes[roleA].r.SessionReady(id) })
	if got, ok := c.carriers[roleA].begins(launch.Node); !ok || got != want {
		t.Fatal(got, ok)
	}
}

