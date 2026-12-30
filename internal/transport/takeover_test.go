package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/secevent"
)

// refusingNegotiator is the Authorizer of a node without an authority: it offers nothing,
// binds nothing and passes nothing. It counts what it is asked.
type refusingNegotiator struct {
	mu    sync.Mutex
	asked int
}

func (n *refusingNegotiator) count() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.asked++
}
func (n *refusingNegotiator) Check(cluster.Identity, Frame, Direction) error {
	n.count()
	return errors.New("no authority")
}
func (n *refusingNegotiator) Advertise() ([]byte, error) { return nil, errors.New("no authority") }
func (n *refusingNegotiator) Negotiate(cluster.Identity, fsapi.UUID, []byte) error {
	n.count()
	return errors.New("no authority")
}

// takeoverConfig is a node with the key; launch is its incarnation.
func takeoverConfig(t *testing.T, node, launch byte) Config {
	t.Helper()
	cfg := normalConfig(t, node, 3)
	cfg.Takeover, cfg.Identity.Incarnation = true, uid(launch)
	cfg.Limits = Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64}
	cfg.Timeout = 5 * time.Second
	return cfg
}

func short(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func tryTakeover(t *testing.T, a, b *Endpoint) (*TakeoverSession, error) {
	t.Helper()
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	return a.DialTakeover(short(t), b.cfg.Identity.Node, addr)
}

// openTakeover opens a session that a dials to b.
func openTakeover(t *testing.T, a, b *Endpoint) (mine, theirs *TakeoverSession) {
	t.Helper()
	mine, err := tryTakeover(t, a, b)
	if err != nil {
		t.Fatal(err)
	}
	for {
		if theirs, err = b.AcceptTakeover(short(t)); err != nil {
			t.Fatal(err)
		}
		if theirs.Info().Session == mine.Info().Session {
			return mine, theirs
		}
	}
}

func stepsFor(s *TakeoverSession) (ask record.StepAsk, answer record.StepAnswer, refusal record.StepRefusal) {
	i := s.Info()
	return record.StepAsk{Ask: uid(40), Attempt: uid(41), Step: 19, To: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}, Trigger: 1, Closes: []record.StepClose{{Predecessor: record.Hash{1}}}},
		record.StepAnswer{Ask: uid(40), Answer: append([]byte("HFSNTPA\x00"), make([]byte, record.MaxStepAnswer-8)...)},
		record.StepRefusal{Ask: uid(40), Attempt: uid(41), Step: 19, Verdict: record.StepBusy}
}

func say(t *testing.T, from, to *TakeoverSession, payload any) record.NormalControl {
	t.Helper()
	if err := from.Send(short(t), record.Hash{1}, uid(20), payload); err != nil {
		t.Fatalf("%T: %v", payload, err)
	}
	c, err := to.Receive(short(t))
	if err != nil {
		t.Fatalf("%T: %v", payload, err)
	}
	got, err := record.EncodeControl(c)
	want, err2 := record.EncodeControl(record.NormalControl{Header: header(from), Payload: payload})
	if err != nil || err2 != nil || !bytes.Equal(got, want) {
		t.Fatalf("%T came as %+v", payload, c)
	}
	return c
}

// exchange sends an ask from s and a reply back.
func exchange(t *testing.T, s, there *TakeoverSession) {
	t.Helper()
	ask, _, refusal := stepsFor(s)
	q := say(t, s, there, ask)
	if err := record.CheckStepReply(q, say(t, there, s, refusal)); err != nil {
		t.Fatal(err)
	}
}

func ended(t *testing.T, what string, sessions ...*TakeoverSession) {
	t.Helper()
	for _, s := range sessions {
		select {
		case <-s.Done():
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: the session goes on", what)
		}
	}
}

func alive(t *testing.T, what string, sessions ...*TakeoverSession) {
	t.Helper()
	for _, s := range sessions {
		if !s.c.endpoint.current(s.c) {
			t.Fatalf("%s: the session ended", what)
		}
	}
}

// One message each way, the largest answer too, between two nodes of which none has an
// authority. Then it closes. The Authorizers were never asked, and nothing came out of the
// normal accept.
func TestTakeoverSessionWithoutAuthority(t *testing.T) {
	auth := &refusingNegotiator{}
	ends := make([]*Endpoint, 2)
	for i := range ends {
		cfg := takeoverConfig(t, byte(2+i), byte(12+i))
		cfg.Authorizer = auth
		ends[i] = endpoint(t, cfg)
	}
	a, b := ends[0], ends[1]
	mine, theirs := openTakeover(t, a, b)
	if i := mine.Info(); i.Peer != uid(3) || i.Incarnation != uid(13) || i.Limits != takeoverLimits || theirs.Info().Limits != takeoverLimits {
		t.Fatalf("%+v, %+v", i, theirs.Info())
	}
	ask, answer, _ := stepsFor(mine)
	q := say(t, mine, theirs, ask)
	if err := record.CheckStepReply(q, say(t, theirs, mine, answer)); err != nil {
		t.Fatal(err)
	}
	if err := mine.Close(); err != nil {
		t.Fatal(err)
	}
	ended(t, "closed", mine, theirs)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if c, err := b.Accept(ctx); err == nil {
		t.Fatalf("Accept gave %+v", c.Info())
	}
	if auth.asked != 0 || len(a.incarnations)+len(b.incarnations)+len(a.sessions)+len(b.sessions) != 0 {
		t.Fatalf("asked %d times; pins %v %v", auth.asked, a.incarnations, b.incarnations)
	}
	for _, e := range ends {
		awaitNoTakeover(t, e)
	}
}

func awaitNoTakeover(t *testing.T, e *Endpoint) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		e.mu.Lock()
		n := len(e.takeovers) + len(e.conns) + len(e.dials)
		e.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("something is left")
		}
	}
}

// An ask goes only the way of the dial and a reply only back; a wrong one that arrives ends the
// session. No other kind goes, and no ask over an old session.
func TestTakeoverSessionDirection(t *testing.T) {
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, takeoverConfig(t, 3, 13))
	mine, theirs := openTakeover(t, a, b)
	_, answer, refusal := stepsFor(mine)
	back, _, _ := stepsFor(theirs)
	for name, c := range map[string]struct {
		s       *TakeoverSession
		payload any
	}{"an answer by the asker": {mine, answer}, "a refusal by the asker": {mine, refusal}, "an ask by the asked": {theirs, back},
		"a question by the asked": {theirs, record.TakeoverQuestion{Ask: uid(40)}}, "facts by the asker": {mine, record.TakeoverFacts{Ask: uid(40), State: record.FactsRefused, By: header(mine).Sender}},
		"an ask for a report by the asked": {theirs, record.ReportAsk{Ask: uid(40), Attempt: uid(41), Promise: record.Hash{2}, To: header(theirs).Receiver, What: record.ReportSeal}},
		"a part by the asker":              {mine, record.ReportPart{Ask: uid(40), State: record.ReportBusy, By: header(mine).Sender}},
		"an ask about a join by the asked": {theirs, record.FenceAsk{Ask: uid(40), What: record.FenceJoins}},
		"what C3 needs by the asker":       {mine, record.FenceSaid{Ask: uid(40), State: record.FenceRefused, By: header(mine).Sender}},
		"a normal kind":                    {mine, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}}}} {
		if err := c.s.Send(short(t), record.Hash{1}, uid(20), c.payload); err == nil {
			t.Errorf("%s was sent", name)
		}
	}
	if err := mine.c.Send(short(t), Ping, uid(0), uid(9), nil); err == nil {
		t.Error("a PING was sent")
	}
	exchange(t, mine, theirs) // nothing of that ended it
	q := say(t, mine, theirs, record.TakeoverQuestion{Ask: uid(40)})
	if _, err := record.CheckFacts(q, say(t, theirs, mine, record.TakeoverFacts{Ask: uid(40), State: record.FactsRefused, By: header(theirs).Sender, Authority: []byte{}, Members: []record.UUID{}, Blocks: []record.FactsBlock{}, Answered: []record.UUID{}})); err != nil {
		t.Fatal(err)
	}
	most := make([]byte, record.MaxReportPart) // one part each way at once
	q = say(t, mine, theirs, record.ReportAsk{Ask: uid(41), Attempt: uid(41), Promise: record.Hash{2}, To: header(mine).Receiver, What: record.ReportKeep, Digest: record.Hash{3}, Total: 1 << 20, Bytes: most})
	if _, err := record.CheckReport(q, say(t, theirs, mine, record.ReportPart{Ask: uid(41), State: record.ReportTold, By: header(theirs).Sender, Digest: record.Hash{4}, Total: uint64(len(most)), Bytes: most})); err != nil {
		t.Fatal(err)
	}

	h := header(theirs)
	body, err := record.EncodeControl(record.NormalControl{Header: h, Payload: back})
	if err != nil {
		t.Fatal(err)
	}
	wrong := Frame{Kind: NormalControl, Class: Control, Session: h.Session, Connection: theirs.Info().Connection, Source: h.Sender.Node, SourceIncarnation: h.Sender.Incarnation,
		Destination: h.Receiver.Node, DestinationIncarnation: h.Receiver.Incarnation, Correlation: uid(16), Binding: uid(20), Body: body}
	if err := theirs.c.sendFrame(short(t), wrong); err != nil { // past the check of its own side
		t.Fatal(err)
	}
	ended(t, "an ask from the asked side", mine, theirs)
}

// header is that of a message that s sends.
func header(s *TakeoverSession) record.ControlHeader {
	id, i := s.c.endpoint.cfg.Identity, s.Info()
	return record.ControlHeader{Authority: record.Hash{1}, Closure: uid(20), Session: i.Session, Sender: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Receiver: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}
}

// C18. An ask goes only onto a session on which something came within a quarter of the read
// timeout. A reply has no such limit.
func TestTakeoverAskNeedsAYoungSession(t *testing.T) {
	cfg := takeoverConfig(t, 2, 12)
	clock := &shiftedClock{}
	cfg.Clock = clock
	a, b := endpoint(t, cfg), endpoint(t, takeoverConfig(t, 3, 13))
	mine, theirs := openTakeover(t, a, b)
	ask, _, refusal := stepsFor(mine)
	clock.add(cfg.Timeout/4 - 500*time.Millisecond)
	say(t, mine, theirs, ask)
	clock.add(501 * time.Millisecond)
	if err := mine.Send(short(t), record.Hash{1}, uid(20), ask); !errors.Is(err, ErrOldSession) {
		t.Fatalf("an ask on an old session: %v", err)
	}
	say(t, theirs, mine, refusal) // the session goes on, and is young again
	say(t, mine, theirs, ask)
	clock.add(cfg.Timeout)
	next, there := openTakeover(t, a, b)
	exchange(t, next, there)
	ended(t, "replaced", mine, theirs)
}

// shiftedClock is the wall clock and a shift, which only Now has.
type shiftedClock struct {
	wallClock
	mu    sync.Mutex
	shift time.Duration
}

func (c *shiftedClock) add(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.shift += d }
func (c *shiftedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.shift)
}

// C17. Two nodes that ask each other at once have two sessions, and neither cuts the other off.
// A newer one replaces only the one of its own direction.
func TestTakeoverSessionsByDirection(t *testing.T) {
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, takeoverConfig(t, 3, 13))
	var ab, ba *TakeoverSession
	var errs [2]error
	var both sync.WaitGroup
	both.Go(func() { ab, errs[0] = tryTakeover(t, a, b) })
	both.Go(func() { ba, errs[1] = tryTakeover(t, b, a) })
	both.Wait()
	if err := errors.Join(errs[:]...); err != nil {
		t.Fatal(err)
	}
	atB, err := b.AcceptTakeover(short(t))
	if err != nil {
		t.Fatal(err)
	}
	atA, err := a.AcceptTakeover(short(t))
	if err != nil {
		t.Fatal(err)
	}
	exchange(t, ab, atB)
	exchange(t, ba, atA)
	ab2, atB2 := openTakeover(t, a, b)
	ended(t, "replaced", ab, atB)
	exchange(t, ab2, atB2)
	exchange(t, ba, atA)
	_ = ab2.Close()
	ended(t, "closed", ab2, atB2)
	exchange(t, ba, atA)
}

// A launch that is not the pinned one gets in, and also while another is pinned; the pin and the
// normal session stay, and the normal greeting of the new launch goes on being refused.
func TestTakeoverSessionMovesNoPin(t *testing.T) {
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, takeoverConfig(t, 3, 13))
	c, d := connect(t, a, b, Control)
	pins := func() [2]fsapi.UUID {
		a.mu.Lock()
		defer a.mu.Unlock()
		b.mu.Lock()
		defer b.mu.Unlock()
		return [2]fsapi.UUID{a.incarnations[uid(3)], b.incarnations[uid(2)]}
	}
	before := pins()
	if before != [2]fsapi.UUID{uid(13), uid(12)} {
		t.Fatal(before)
	}
	normal := func() {
		t.Helper()
		ready := sessionControl(t, c, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}})
		if err := c.SendNormal(t.Context(), ready); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(receiveWire(t, d), ready) || pins() != before {
			t.Fatalf("another frame, or pins %v", pins())
		}
	}
	// A second daemon of node 2, whose first one is still taken for alive at b.
	later := endpoint(t, takeoverConfig(t, 2, 99))
	in, there := openTakeover(t, later, b)
	if there.Info().Incarnation != uid(99) {
		t.Fatal(there.Info())
	}
	exchange(t, in, there)
	normal()
	out, there2 := openTakeover(t, b, later)
	exchange(t, out, there2)
	normal()
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := later.Dial(short(t), uid(3), addr, Control); err == nil {
		t.Fatal("a normal session with a launch that is not the pinned one")
	}
	exchange(t, in, there)
	normal()

	// The end of either kind ends nothing of the other, nor does a new expectation.
	_, _ = in.Close(), out.Close()
	ended(t, "closed", there, there2)
	normal()
	mine, theirs := openTakeover(t, a, b)
	_ = c.Close()
	awaitNoSession(t, b)
	exchange(t, mine, theirs)
	if err := b.ExpectIncarnation(uid(2), uid(98)); err != nil {
		t.Fatal(err)
	}
	exchange(t, mine, theirs)
}

// A revocation, a new registry and Close end a takeover session, and also one being opened.
func TestTakeoverSessionEndsWithThePeersRight(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *Endpoint){
		"revoked": func(_ *testing.T, e *Endpoint) { e.Revoke(uid(2)); e.Revoke(uid(3)) },
		"registry": func(t *testing.T, e *Endpoint) {
			if err := e.InstallRegistry(registry(t, 2)); err != nil {
				t.Error(err)
			}
		},
		"closed": func(_ *testing.T, e *Endpoint) { _ = e.Close() },
	} {
		for _, side := range []string{"dialer", "acceptor"} {
			t.Run(name+"/"+side, func(t *testing.T) {
				a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, takeoverConfig(t, 3, 13))
				mine, theirs := openTakeover(t, a, b)
				e := a
				if side == "acceptor" {
					e = b
				}
				end(t, e)
				ended(t, name, mine, theirs)
				if s, err := tryTakeover(t, a, b); err == nil {
					t.Fatalf("opened again: %+v", s.Info())
				}
				awaitNoTakeover(t, e)
			})
		}
		t.Run(name+"/during the dial", func(t *testing.T) {
			cfg := takeoverConfig(t, 2, 12)
			n := &lateNet{}
			cfg.Network = n
			a, b := endpoint(t, cfg), endpoint(t, takeoverConfig(t, 3, 13))
			started := make(chan struct{})
			n.dialled = func() { close(started); time.Sleep(20 * time.Millisecond) }
			go func() { <-started; end(t, a) }()
			if _, err := tryTakeover(t, a, b); err == nil {
				t.Fatal("opened")
			}
		})
	}
}

// The checks that every session has: registry revision, admission and address.
func TestTakeoverSessionChecksThePeer(t *testing.T) {
	b := endpoint(t, takeoverConfig(t, 3, 13))
	other := takeoverConfig(t, 2, 12)
	other.Registry = registry(t, 2)
	if _, err := tryTakeover(t, endpoint(t, other), b); err == nil {
		t.Error("another registry revision")
	}
	a := endpoint(t, takeoverConfig(t, 2, 12))
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	own, err := a.Address()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		peer fsapi.UUID
		addr netip.AddrPort
	}{"an unknown node": {uid(9), addr}, "another node's address": {uid(3), netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), addr.Port())}, "itself": {uid(2), own}} {
		if _, err := a.DialTakeover(short(t), c.peer, c.addr); err == nil {
			t.Errorf("dialled %s", name)
		}
	}
	for name, edit := range map[string]func(*Frame){
		"an unknown node":              func(f *Frame) { f.Source = uid(9) },
		"a greeting with a session":    func(f *Frame) { f.Session = uid(70) },
		"one to another launch":        func(f *Frame) { f.DestinationIncarnation = uid(99) },
		"one to a node that is not it": func(f *Frame) { f.Destination = uid(9) },
	} {
		if got := greetAs(t, b, edit); len(got) != 0 {
			t.Errorf("%s was answered %x", name, got)
		}
	}
}

// greetAs is what e answers to a greeting of 18 from node 2's address, with the frame edited.
func greetAs(t *testing.T, e *Endpoint, edit func(*Frame)) []byte {
	t.Helper()
	body, err := EncodeNormalGreeting(NormalGreeting{Revision: 1, Limits: takeoverLimits, Cluster: uid(1), Capability: takeoverSession})
	if err != nil {
		t.Fatal(err)
	}
	f := Frame{Kind: Hello, Class: Control, Connection: uid(60), Source: uid(2), SourceIncarnation: uid(12), Destination: uid(3), Correlation: uid(61), Body: body}
	edit(&f)
	hello, err := EncodeNormalFrame(f, MaxMessage, takeoverSession)
	if err != nil {
		t.Fatal(err)
	}
	conn := rawDial(t, e)
	if _, err := conn.Write(hello); err != nil {
		t.Fatal(err)
	}
	b, _ := readRaw(conn, MaxMessage)
	return b
}

// rawDial is a bare connection from node 2's address.
func rawDial(t *testing.T, e *Endpoint) net.Conn {
	t.Helper()
	addr, err := e.Address()
	if err != nil {
		t.Fatal(err)
	}
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}, Timeout: 3 * time.Second}
	conn, err := d.DialContext(t.Context(), "tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	return conn
}

// Without the key on either side there is no session, and the normal one stays.
func TestTakeoverSessionNeedsTheKeyOnBothSides(t *testing.T) {
	off := takeoverConfig(t, 3, 13)
	off.Takeover = false
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, off)
	c, d := connect(t, a, b, Control)
	if _, err := tryTakeover(t, a, b); err == nil {
		t.Fatal("a node without the key took it")
	}
	if _, err := tryTakeover(t, b, a); err == nil {
		t.Fatal("a node without the key dialled it")
	}
	if !a.current(c) || !b.current(d) {
		t.Fatal("the normal session ended")
	}
	for _, edit := range []func(*Config){func(c *Config) { c.Normal = false }, func(c *Config) { c.Limits.Message-- }} {
		cfg := takeoverConfig(t, 2, 12)
		edit(&cfg)
		if _, err := New(cfg); err == nil {
			t.Error("a configuration that cannot carry it")
		}
	}
}

// A live or bulk connection cannot join a takeover session, and a greeting alone replaces none.
func TestNothingJoinsATakeoverSession(t *testing.T) {
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, takeoverConfig(t, 3, 13))
	mine, theirs := openTakeover(t, a, b)
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []Class{Live, Bulk} {
		if _, err := a.Dial(short(t), uid(3), addr, class); err == nil {
			t.Errorf("class %d without a normal session", class)
		}
		a.mu.Lock() // a dialler that takes it for a normal session
		a.sessions[uid(3)] = &session{mine.c.session, uid(13), mine.c, &takeoverSession}
		a.mu.Unlock()
		if _, err := a.Dial(short(t), uid(3), addr, class); err == nil {
			t.Errorf("class %d joined", class)
		}
		a.mu.Lock()
		delete(a.sessions, uid(3))
		a.mu.Unlock()
	}
	exchange(t, mine, theirs)
	if got := greetAs(t, b, func(*Frame) {}); len(got) == 0 {
		t.Fatal("the right greeting has no answer")
	}
	alive(t, "greetings that are no session", mine, theirs)
}

// The connection limit from both sides: when all normal places are taken a takeover session
// still opens, in both directions, and when both of those are there every normal place is.
func TestTakeoverPlacesAreItsOwn(t *testing.T) {
	const limit = 3
	configs := func() (Config, Config) {
		x, y := takeoverConfig(t, 2, 12), takeoverConfig(t, 3, 13)
		x.MaxConnections, y.MaxConnections = limit, limit
		return x, y
	}
	fill := func(a, b *Endpoint) {
		t.Helper()
		for _, class := range []Class{Control, Live, Bulk} {
			connect(t, a, b, class)
		}
		addr, err := b.Address()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Dial(short(t), uid(3), addr, Bulk); err == nil || !strings.Contains(err.Error(), "capacity") {
			t.Fatalf("over the limit of the dialler: %v", err)
		}
		a.cfg.MaxConnections++ // and now over that of b alone
		if _, err := a.Dial(short(t), uid(3), addr, Bulk); err == nil {
			t.Fatal("over the limit of the acceptor")
		}
		a.cfg.MaxConnections--
	}
	both := func(a, b *Endpoint) {
		t.Helper()
		x, there := openTakeover(t, a, b)
		y, there2 := openTakeover(t, b, a)
		exchange(t, x, there)
		exchange(t, y, there2)
	}
	x, y := configs()
	a, b := endpoint(t, x), endpoint(t, y)
	fill(a, b)
	both(a, b)
	x, y = configs()
	a, b = endpoint(t, x), endpoint(t, y)
	both(a, b)
	fill(a, b)
}

// A peer's bare connections, which say nothing, are at most four, and end at the timeout. They
// take no place of the normal limit.
func TestSilentConnectionsAreBounded(t *testing.T) {
	cfg := takeoverConfig(t, 3, 13)
	cfg.MaxConnections, cfg.Timeout = 1, 2*time.Second
	b := endpoint(t, cfg)
	var waiting atomic.Int32
	var all sync.WaitGroup
	for range 6 {
		c := rawDial(t, b)
		all.Go(func() {
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			_, err := c.Read(make([]byte, 1))
			if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
				waiting.Add(1)
			}
		})
	}
	all.Wait()
	if waiting.Load() != 4 {
		t.Fatalf("%d wait", waiting.Load())
	}
	awaitNoTakeover(t, b)
}

// One takeover dial to a peer is under way at a time, a normal one beside it. A new expectation
// of the peer's launch does not end it.
func TestOneTakeoverDialAtATime(t *testing.T) {
	cfg := takeoverConfig(t, 2, 12)
	n := &lateNet{}
	cfg.Network = n
	a, b := endpoint(t, cfg), endpoint(t, takeoverConfig(t, 3, 13))
	var second error
	n.dialled = func() {
		n.mu.Lock()
		n.dialled = nil
		n.mu.Unlock()
		_, second = tryTakeover(t, a, b)
		connect(t, a, b, Control)
		if err := a.ExpectIncarnation(uid(3), uid(98)); err != nil {
			t.Error(err)
		}
	}
	mine, theirs := openTakeover(t, a, b)
	if second == nil || !strings.Contains(second.Error(), "being opened") {
		t.Fatalf("two at once: %v", second)
	}
	exchange(t, mine, theirs)
}

// recordNet keeps what each connection wrote, in the order of the connections.
type recordNet struct {
	TCP
	mu  sync.Mutex
	out []*bytes.Buffer
}
type recordConn struct {
	net.Conn
	n *recordNet
	b *bytes.Buffer
}

func (n *recordNet) Dial(ctx context.Context, l, r netip.AddrPort) (net.Conn, error) {
	c, err := n.TCP.Dial(ctx, l, r)
	if err != nil {
		return nil, err
	}
	return n.wrap(c), nil
}
func (n *recordNet) wrap(c net.Conn) net.Conn {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.out = append(n.out, &bytes.Buffer{})
	return recordConn{c, n, n.out[len(n.out)-1]}
}
func (n *recordNet) Listen(ctx context.Context, a netip.AddrPort) (net.Listener, error) {
	l, err := n.TCP.Listen(ctx, a)
	return recordListener{l, n}, err
}

type recordListener struct {
	net.Listener
	n *recordNet
}

func (l recordListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.n.wrap(c), nil
}
func (c recordConn) Write(b []byte) (int, error) {
	c.n.mu.Lock()
	c.b.Write(b)
	c.n.mu.Unlock()
	return c.Conn.Write(b)
}

type countingRandom struct{ n uint64 }

func (r *countingRandom) Read(b []byte) (int, error) {
	r.n++
	for i := range b {
		b[i] = byte(i)
	}
	binary.BigEndian.PutUint64(b, r.n)
	return len(b), nil
}

// The bytes of a normal session, its handshakes and a message, are the same with the key on and
// off, on both sides.
func TestTakeoverKeyLeavesNormalBytes(t *testing.T) {
	run := func(takeover bool) (all [][]byte) {
		nets := []*recordNet{{}, {}}
		ends := make([]*Endpoint, 2)
		for i := range ends {
			cfg := takeoverConfig(t, byte(2+i), byte(12+i))
			cfg.Takeover, cfg.Network, cfg.Random = takeover, nets[i], &countingRandom{n: uint64(1000 * i)}
			ends[i] = endpoint(t, cfg)
		}
		c, d := connect(t, ends[0], ends[1], Control)
		connect(t, ends[0], ends[1], Live)
		connect(t, ends[0], ends[1], Bulk)
		if err := c.SendNormal(t.Context(), sessionControl(t, c, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}})); err != nil {
			t.Fatal(err)
		}
		receiveWire(t, d)
		for _, n := range nets {
			n.mu.Lock()
			for _, b := range n.out {
				all = append(all, bytes.Clone(b.Bytes()))
			}
			n.mu.Unlock()
		}
		return all
	}
	off, on := run(false), run(true)
	if len(off) != 6 || len(off[0]) < 3*HeaderSize || !reflect.DeepEqual(off, on) {
		t.Fatalf("%d connections; the bytes differ", len(off))
	}
}

// A message that was read and is none of a takeover session is told also if the session has ended meanwhile
// (C82). One that is, is told in no case.
func TestTakeoverTellsOfABadMessageAfterTheEnd(t *testing.T) {
	var ev events
	theirs := takeoverConfig(t, 3, 13)
	theirs.SecurityEvents = ev.hook
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, theirs)
	_, s := openTakeover(t, a, b)
	c := s.c
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	want := secevent.Event{Reason: secevent.TransportStreamDenied, Cluster: uid(1), Peer: uid(2), PeerIncarnation: uid(12), Kind: uint16(NormalControl), Direction: uint8(Incoming)}
	bad := Frame{Kind: NormalControl, Class: Control, Body: []byte("HFSNCTL")}
	if err := b.authorize(c, bad, Incoming); err == nil {
		t.Fatal("a session that has ended")
	}
	if got := ev.take(); len(got) != 1 || got[0] != want {
		t.Fatalf("%+v", got)
	}
	if err := b.authorize(c, bad, Outgoing); err == nil || len(ev.take()) != 0 {
		t.Fatal("what this end would have sent is told")
	}
}

// The other half: a good message that is read only after the end of its session is refused, but nobody did
// anything wrong. That holds for an ask at the node and for a reply at the asker.
func TestTakeoverTellsOfNoGoodMessageAfterTheEnd(t *testing.T) {
	var ev events
	ends := make([]*Endpoint, 2)
	for i := range ends {
		cfg := takeoverConfig(t, byte(2+i), byte(12+i))
		cfg.SecurityEvents = ev.hook
		ends[i] = endpoint(t, cfg)
	}
	mine, theirs := openTakeover(t, ends[0], ends[1])
	ask, _, refusal := stepsFor(mine)
	frame := func(from *TakeoverSession, payload any) Frame {
		body, err := record.EncodeControl(record.NormalControl{Header: header(from), Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		return Frame{Kind: NormalControl, Class: Control, Body: body}
	}
	late := map[string]struct {
		to *Conn
		f  Frame
	}{"an ask": {theirs.c, frame(mine, ask)}, "a reply": {mine.c, frame(theirs, refusal)}}
	for name, m := range late {
		if err := m.to.endpoint.authorize(m.to, m.f, Incoming); err != nil {
			t.Fatalf("%s is no good message: %v", name, err)
		}
	}
	if err := errors.Join(mine.Close(), theirs.Close()); err != nil {
		t.Fatal(err)
	}
	for name, m := range late {
		if err := m.to.endpoint.authorize(m.to, m.f, Incoming); !errors.Is(err, net.ErrClosed) {
			t.Errorf("%s after the end: %v", name, err)
		}
	}
	if got := ev.take(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Bytes that do not decode end a normal session with one event under the peer's name, with takeover sessions and
// without (SEC07, pr3; until then a normal session told nothing).
func TestANormalSessionTellsOfBadBytes(t *testing.T) {
	for _, takeover := range []bool{false, true} {
		var ev events
		mine, theirs := normalConfig(t, 2, 3), normalConfig(t, 3, 3)
		mine.Limits.Message, theirs.Limits.Message = minTakeoverMessage, minTakeoverMessage
		mine.Limits.Bytes, theirs.Limits.Bytes = 2*minTakeoverMessage, 2*minTakeoverMessage
		mine.Takeover, theirs.Takeover, theirs.SecurityEvents = takeover, takeover, ev.hook
		a, b := endpoint(t, mine), endpoint(t, theirs)
		c, d := connect(t, a, b, Control)
		if _, err := c.raw.Write(make([]byte, 2*HeaderSize)); err != nil { // of length 0
			t.Fatal(err)
		}
		<-d.done
		want := secevent.Event{Reason: secevent.TransportStreamDenied, Cluster: uid(1), Peer: uid(2), PeerIncarnation: uid(12), Direction: uint8(Incoming)}
		if got := ev.take(); len(got) != 1 || got[0] != want {
			t.Fatalf("takeover %v: %+v", takeover, got)
		}
	}
}
