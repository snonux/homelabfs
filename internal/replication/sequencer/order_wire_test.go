package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// wired is the pair whose nodes speak over connections: every phase message between two
// of them, B's word and A's certificates go as exact envelopes of features 15, which the
// Authorizer of either side checks.
type wired struct {
	*pair
	ends map[record.Launch]*orderwire.End
	auth map[record.Launch]*authz.Authorizer
	open map[[2]record.Launch]*session // both directions
	id   byte
	log  []string // what arrived between A and B
	said int
	errs []error // that end a session
	inB  func()  // runs under B's lock, behind each step
	step bool    // that step is one of B's phase role
}

// session is one live connection; it loses everything after left messages (-1: nothing).
type session struct {
	id    record.UUID
	left  int
	queue []envelope
}

type envelope struct {
	from, to record.Launch
	wire     []byte
}

var orderCapability = transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 15}

func newWired(t *testing.T) *wired {
	t.Helper()
	w := &wired{pair: newPair(t), ends: map[record.Launch]*orderwire.End{}, auth: map[record.Launch]*authz.Authorizer{}, open: map[[2]record.Launch]*session{}}
	nodes := []record.Launch{launchA, launchB, launchO1, launchO2}
	for _, l := range nodes {
		c := orderwire.Config{Self: l, Authority: w.authority, Deliver: func(_ context.Context, m origintxn.Message) error { return w.handle(m) }}
		switch l {
		case launchA:
			c.Machine, c.Said = w.machine, func(_ context.Context, err error) {
				w.said++
				if err != nil {
					t.Errorf("read back: %v", err)
				}
			}
		case launchB:
			c.Partner = w.b
		}
		if l == launchA || l == launchB {
			c.Locked = func(_ context.Context, step func() error) error {
				err := step()
				if l == launchB && w.inB != nil {
					w.inB()
				}
				return err
			}
		}
		var err error
		if w.ends[l], err = orderwire.New(c); err != nil {
			t.Fatal(err)
		}
		a, err := authz.New(l)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Install(w.authority); err != nil {
			t.Fatal(err)
		}
		for _, o := range nodes[2:] {
			if o != l {
				if err := a.ExpectIncarnation(o); err != nil {
					t.Fatal(err)
				}
			}
		}
		a.AdmitOneOrder()
		w.auth[l] = a
	}
	w.intercept = func(m origintxn.Message) bool {
		if m.From == m.To || m.Kind == origintxn.MsgDomain || m.Kind == origintxn.MsgReply {
			return false
		}
		w.send(m)
		w.run()
		return true
	}
	return w
}

func (w *wired) send(m origintxn.Message) {
	w.t.Helper()
	if err := w.ends[m.From].Send(w.t.Context(), m, sender{w, m.From, m.To}); err != nil {
		w.t.Fatalf("send %+v: %v", m.Kind, err)
	}
}

func (w *wired) identity(l record.Launch) cluster.Identity {
	return cluster.Identity{Cluster: w.authority.Cluster, Node: l.Node, Incarnation: l.Incarnation}
}

func between(a, b record.Launch) [2]record.Launch {
	if a.Node[15] > b.Node[15] {
		a, b = b, a
	}
	return [2]record.Launch{a, b}
}

// connect opens a new session between a and b, which loses all after left messages, and
// runs what READY starts.
func (w *wired) connect(a, b record.Launch, left int) {
	w.t.Helper()
	w.id++
	s := &session{id: uid(200), left: left}
	s.id[1] = w.id
	w.open[between(a, b)] = s
	for _, p := range [][2]record.Launch{{a, b}, {b, a}} {
		self, peer := w.auth[p[0]], p[1]
		d, err := self.Advertise()
		if err != nil {
			w.t.Fatal(err)
		}
		if err := errors.Join(self.Negotiate(w.identity(peer), s.id, d), self.Declare(s.id, self.Permitted(p[0]), self.Permitted(peer)), self.MarkReady(s.id)); err != nil {
			w.t.Fatal(err)
		}
	}
	for _, p := range [][2]record.Launch{{a, b}, {b, a}} {
		if err := w.ends[p[0]].Ready(w.t.Context(), p[1], sender{w, p[0], p[1]}); err != nil {
			w.t.Fatal(err)
		}
	}
	w.run()
}

func (w *wired) connectAll() {
	w.t.Helper()
	for _, p := range [][2]record.Launch{{launchA, launchB}, {launchA, launchO1}, {launchA, launchO2}} {
		w.connect(p[0], p[1], -1)
	}
}

// sender is the live connection from one node to another.
type sender struct {
	w        *wired
	from, to record.Launch
}

func (s sender) envelope(kind transport.Kind, body []byte) error {
	open := s.w.open[between(s.from, s.to)]
	f := transport.Frame{Kind: kind, Class: transport.Live, Session: open.id, Connection: uid(201), Source: s.from.Node, SourceIncarnation: s.from.Incarnation,
		Destination: s.to.Node, DestinationIncarnation: s.to.Incarnation, Correlation: uid(202), Binding: s.w.authority.Closure, Body: body}
	if err := s.w.auth[s.from].Check(s.w.identity(s.to), f, transport.Outgoing); err != nil {
		return err
	}
	wire, err := transport.EncodeNormalFrame(f, 1<<20, orderCapability)
	if err != nil {
		return err
	}
	open.queue = append(open.queue, envelope{s.from, s.to, wire})
	return nil
}

func (s sender) Control(_ context.Context, payload any) error {
	hash, err := record.NormalAuthorityHash(s.w.authority)
	if err != nil {
		return err
	}
	raw, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: hash, Closure: s.w.authority.Closure, Sender: s.from, Receiver: s.to, Session: s.w.open[between(s.from, s.to)].id}, Payload: payload})
	if err != nil {
		return err
	}
	return s.envelope(transport.NormalControl, raw)
}

func (s sender) Data(_ context.Context, frame []byte) error { return s.envelope(transport.Data, frame) }

// run delivers what the connections hold, in order.
func (w *wired) run() {
	w.t.Helper()
	for moved := true; moved; {
		moved = false
		for _, s := range w.open {
			if len(s.queue) == 0 {
				continue
			}
			moved = true
			e := s.queue[0]
			s.queue = s.queue[1:]
			if s.left == 0 {
				continue
			}
			s.left--
			if err := w.arrive(e); err != nil {
				w.errs = append(w.errs, err)
			}
		}
	}
}

func (w *wired) arrive(e envelope) error {
	f, err := transport.DecodeNormalFrame(e.wire, 1<<20, orderCapability)
	if err != nil {
		return err
	}
	if err := w.auth[e.to].Check(w.identity(e.from), f, transport.Incoming); err != nil {
		return err
	}
	end, back, ctx := w.ends[e.to], sender{w, e.to, e.from}, w.t.Context()
	note := func(what string) {
		if between(e.from, e.to) == between(launchA, launchB) {
			w.log = append(w.log, what)
		}
	}
	if f.Kind == transport.NormalControl {
		c, err := record.DecodeControl(f.Body)
		if err != nil {
			return err
		}
		switch p := c.Payload.(type) {
		case record.OrderKnown:
			if p.Lost {
				note("lost")
			} else {
				note("word")
			}
		case record.OrderCertificates:
			note(fmt.Sprintf("certificates %d", len(p.Certificates)))
		}
		return end.Control(ctx, e.from, c.Payload, back)
	}
	if orderwire.Phase(f.Body) {
		ref, err := record.NormalReference(f.Body)
		if err != nil {
			return err
		}
		note(fmt.Sprintf("phase %d", ref.Kind))
		w.step = e.to == launchB
		return end.Frame(ctx, e.from, f.Body, back)
	}
	if e.to == launchA {
		note("acceptance")
		return nil
	}
	note("fragment") // of an ordinary grant: B's ordinary role
	a, err := w.b.Writes().Prepare(memory.Prepare{Fragment: f.Body})
	if err != nil {
		return err
	}
	return back.Data(ctx, a.Frame)
}

func (w *wired) ok() {
	w.t.Helper()
	if len(w.errs) != 0 || w.seq.Err() != nil {
		w.t.Fatalf("sessions ended %v, engine %v\n%q", w.errs, w.seq.Err(), w.log)
	}
}

// All phases of runs of A's (M is B) and of another node (M is A), between ordinary
// writes, go over connections, with the certificates that B lacks before each grant.
func TestPhasesOverConnections(t *testing.T) {
	w := newWired(t)
	w.connectAll()
	w.writes(3)
	w.setup(launchA) // B lacks three slots
	w.settleStrict()
	w.ok()
	want := []string{"word", "certificates 3", fmt.Sprint("phase ", record.TxnSessionKind), "word"}
	if len(w.log) < 4 || fmt.Sprint(w.log[:4]) != fmt.Sprint(want) {
		t.Fatalf("%q, want first %q", w.log, want)
	}
	for _, what := range w.log[4:] { // B knows the slots whose memory it was
		if strings.HasPrefix(what, "certificates") {
			t.Fatalf("again: %q", w.log)
		}
	}
	for number, o := range []record.Launch{launchO1, launchA, launchO2, launchA} {
		w.writes(2)
		w.rename(o, uint64(number+1))
		w.settleStrict()
		w.ok()
	}
	states := w.states()
	for _, s := range states[len(states)-4:] {
		if s != origintxn.Committed {
			t.Fatalf("states %v", states)
		}
	}
	if w.said == 0 {
		t.Fatal("nobody told A's caller of a word")
	}
}

// C5: the session ends before 48, between it and the grant, after both, or later while B's
// answers are on their way. A sends both again on the next one; B takes what it knows, and
// the slot goes to its end. For a phase grant and for the fragment of a write.
func TestBothAreSentAgainOverTwoSessions(t *testing.T) {
	for _, phase := range []bool{true, false} {
		for left := range 7 {
			if !phase && left > 3 {
				break // the acceptance is the third and last one
			}
			t.Run(fmt.Sprintf("phase %v, %d messages come through", phase, left), func(t *testing.T) {
				w := newWired(t)
				w.connectAll()
				w.writes(3)
				w.connect(launchA, launchB, 1+left) // the word of READY, and left more
				w.log = nil
				var again func()
				var o *origin
				if phase {
					over := w.intercept
					var last origintxn.Message
					w.intercept = func(m origintxn.Message) bool {
						if m.From == launchA && m.To == launchB {
							last = m
						}
						return over(m)
					}
					w.setup(launchA)
					for range 3 {
						if _, err := w.advance(); err != nil {
							t.Fatal(err)
						}
					}
					again = func() { w.send(last) }
				} else {
					w.write(launchA)
					if e, err := w.advance(); err != nil || e.Kind != sequencer.Granted {
						t.Fatalf("%+v, %v", e, err)
					}
					o = w.origin(launchA)
					o.stage()
					again = func() {
						if err := w.ends[launchA].Data(t.Context(), launchB, o.whole, sender{w, launchA, launchB}); err != nil {
							t.Fatal(err)
						}
					}
					if err := w.ends[launchA].Data(t.Context(), launchB, o.whole, sender{w, launchA, launchB}); !errors.Is(err, orderwire.ErrNotOpened) {
						t.Fatalf("a fragment whose row nobody noted: %v", err)
					}
					w.ends[launchA].Opened(o.grant)
					again()
					w.run()
				}
				w.ok()
				first := len(w.log)
				if first != left {
					t.Fatalf("%d messages came through, want %d: %q", first, left, w.log)
				}
				w.connect(launchA, launchB, -1)
				again()
				w.run()
				if o != nil {
					if _, held := w.b.Writes().Holding(o.grant); !held {
						t.Fatalf("B does not hold the slot: %q", w.log)
					}
					if err := errors.Join(w.machine.Choose(t.Context(), o.choose(true)), w.machine.Protect(t.Context(), o.protect())); err != nil {
						t.Fatal(err)
					}
				}
				w.settleStrict()
				w.ok()
				if phase && left == 1 { // B took them, and says so before the grant goes again
					if want := fmt.Sprint("[word phase ", record.TxnSessionKind, " "); !strings.HasPrefix(fmt.Sprint(w.log[first:]), want) {
						t.Fatalf("over the second session: %q", w.log[first:])
					}
				} else if left < 3 { // B did not answer yet, so both go again
					if !strings.HasPrefix(fmt.Sprint(w.log[first:]), "[word certificates 3 ") {
						t.Fatalf("over the second session: %q", w.log[first:])
					}
				}
				// B is well: the next slot of A's goes through as well.
				w.writes(1)
				if code := w.own(); code != fsapi.OK {
					t.Fatalf("the next write of A's: %v", code)
				}
				w.ok()
			})
		}
	}
}

// A run of A's own ended, and a write of A's own is open when the session with B breaks.
// Nothing of the ended run goes again, and the row of the write stays the noted one.
func TestAnEndedRunIsNotSentAgain(t *testing.T) {
	w := newWired(t)
	w.connectAll()
	w.setup(launchA)
	w.settleStrict()
	w.writes(3)
	w.write(launchA)
	if e, err := w.advance(); err != nil || e.Kind != sequencer.Granted {
		t.Fatalf("%+v, %v", e, err)
	}
	o := w.origin(launchA)
	o.stage()
	w.ends[launchA].Opened(o.grant)
	w.log = nil
	w.connect(launchA, launchB, -1)
	w.ok()
	if len(w.log) != 1 || w.log[0] != "word" {
		t.Fatalf("over the new session: %q", w.log)
	}
	if err := w.ends[launchA].Data(t.Context(), launchB, o.whole, sender{w, launchA, launchB}); err != nil {
		t.Fatal(err)
	}
	w.run()
	w.ok()
	if _, held := w.b.Writes().Holding(o.grant); !held {
		t.Fatalf("B does not hold the slot: %q", w.log)
	}
}

// L2: B is lost right after its n-th acceptance, which still lies in its outbox. The
// acceptance goes first and the word behind it, on the same connection, so A uses the
// proof, and after the word it writes nothing more. A transaction is never answered twice.
func TestTheLostWordGoesBehindTheAcceptances(t *testing.T) {
	for _, seal := range []bool{false, true} {
		committed := false
		for n := 1; ; n++ {
			w := newWired(t)
			w.connectAll()
			w.setup(launchA)
			w.settleStrict()
			w.ok()
			w.log, w.mixed.replies = nil, nil
			accepted, lost := 0, false
			w.inB = func() {
				if lost || !w.step {
					return
				}
				w.step = false
				if accepted++; accepted < n {
					return
				}
				lost = true
				if seal {
					if _, err := w.b.Phases().Seal(); err != nil {
						t.Fatal(err)
					}
				} else {
					w.b.Phases().Lose()
				}
			}
			w.rename(launchA, 1)
			for range 40 {
				if _, err := w.advance(); err != nil {
					t.Fatal(err)
				}
			}
			if !lost {
				if n < 10 {
					t.Fatalf("a rename has only %d steps of B", n)
				}
				break
			}
			name := fmt.Sprintf("sealed %v, after step %d", seal, n)
			at := slices.Index(w.log, "lost")
			if at < 1 || w.log[at-1] != fmt.Sprint("phase ", record.NormalAcceptanceKind) {
				t.Errorf("%s: %q", name, w.log)
			}
			if len(w.errs) != 0 {
				t.Errorf("%s: sessions ended: %v", name, w.errs)
			}
			terminal := 0
			for _, s := range w.states() {
				switch s {
				case origintxn.Committed:
					committed = true
					terminal++
				case origintxn.Aborted, origintxn.Rejected:
					terminal++
				}
			}
			if terminal > 1 {
				t.Errorf("%s: answered %v", name, w.states())
			}
			if err := w.machine.RunsBlocked(); !errors.Is(err, sequencer.ErrLost) {
				t.Errorf("%s: runs are blocked by %v", name, err)
			}
			frames := w.written()
			w.write(launchO1)
			if _, err := w.advance(); err != nil {
				t.Fatal(err)
			}
			if w.machine.Stuck() != nil && w.written() != frames {
				t.Errorf("%s: a frame behind a stuck run", name)
			}
		}
		if !committed {
			t.Error("the proof of the last acceptance was never used")
		}
	}
}

// B is lost with nothing under way: Say tells A at once, also what B learns afterwards.
func TestALostWordGoesOutAtOnce(t *testing.T) {
	w := newWired(t)
	w.connectAll()
	w.writes(2)
	w.b.Phases().Lose()
	if err := w.ends[launchB].Say(t.Context(), sender{w, launchB, launchA}); err != nil {
		t.Fatal(err)
	}
	w.run()
	w.ok()
	if err := w.machine.RunsBlocked(); !errors.Is(err, sequencer.ErrLost) || w.log[len(w.log)-1] != "lost" {
		t.Fatalf("%v, %q", err, w.log)
	}
	if err := w.ends[launchA].Data(t.Context(), launchB, []byte("no frame"), sender{w, launchA, launchB}); err == nil {
		t.Fatal("no frame at all was sent")
	}
}

// wordOnly keeps the last word that is sent.
type wordOnly struct{ record.OrderKnown }

func (*wordOnly) Data(context.Context, []byte) error { return errors.New("a frame") }

func (w *wordOnly) Control(_ context.Context, p any) error {
	w.OrderKnown = p.(record.OrderKnown)
	return nil
}

// A takeover stops the right of B, at each time that B takes it in turn. B answers that with its
// lost word, ends no session, gives back what it took, and accepts nothing more.
func TestAStoppedRightLosesTheWord(t *testing.T) {
	for at := 1; ; at++ {
		w := newWired(t)
		asked, inside := 0, 0
		c := orderwire.Config{Self: launchB, Authority: w.authority, Partner: w.b,
			Locked:  func(_ context.Context, step func() error) error { return step() },
			Deliver: func(_ context.Context, m origintxn.Message) error { return w.handle(m) },
			Right: func() (func(), error) {
				if asked++; asked >= at {
					return nil, errors.New("stopped")
				}
				inside++
				return func() { inside-- }, nil
			}}
		var err error
		if w.ends[launchB], err = orderwire.New(c); err != nil {
			t.Fatal(err)
		}
		advance := func() {
			for range 40 {
				if _, err := w.advance(); err != nil {
					t.Fatal(err)
				}
			}
		}
		if at == 1 { // a word alone says it too, with no message of A before it
			var said wordOnly
			if err := w.ends[launchB].Say(t.Context(), &said); err != nil || !said.Lost {
				t.Fatalf("B says %+v without its right: %v", said.OrderKnown, err)
			}
		}
		w.connectAll()
		if !w.b.Known().Lost { // else A opens no session
			w.setup(launchA)
			advance()
			w.rename(launchA, 1)
			advance()
		}
		if len(w.errs) != 0 || inside != 0 {
			t.Fatalf("stopped at %d: sessions ended: %v, %d rights are kept", at, w.errs, inside)
		}
		if asked < at {
			if at < 10 {
				t.Fatalf("B asked for its right %d times", asked)
			}
			return
		}
		if !w.b.Known().Lost || !errors.Is(w.machine.RunsBlocked(), sequencer.ErrLost) {
			t.Fatalf("stopped at %d: B says %+v, A %v", at, w.b.Known(), w.machine.RunsBlocked())
		}
		if i := slices.Index(w.log, "lost"); i < 0 || slices.Contains(w.log[i:], fmt.Sprint("phase ", record.NormalAcceptanceKind)) {
			t.Fatalf("stopped at %d: an acceptance behind the word: %q", at, w.log)
		}
		if at == 1 && w.b.Holds() {
			t.Fatal("B kept a slot without its right")
		}
	}
}

// A gives B certificates ahead of a grant: from half of the room on, one part at a time,
// each answer brings the next; none beside a slot that B has open.
func TestCertificatesGoAhead(t *testing.T) {
	w := newWired(t)
	w.connectAll()
	ahead := func() {
		t.Helper()
		if err := w.ends[launchA].Ahead(t.Context(), sender{w, launchA, launchB}); err != nil {
			t.Fatal(err)
		}
	}
	w.log = nil
	w.writes(127)
	ahead()
	w.run()
	if len(w.log) != 0 {
		t.Fatalf("%q for 127 slots", w.log)
	}
	w.writes(1)
	ahead()
	ahead() // one part is on its way
	w.run()
	if fmt.Sprint(w.log) != "[certificates 128 word]" {
		t.Fatalf("%q for 128 slots", w.log)
	}
	w.writes(600)
	w.log = nil
	ahead()
	w.run()
	w.ok()
	parts, slots := 0, 0
	for i, what := range w.log {
		var n int
		if _, err := fmt.Sscanf(what, "certificates %d", &n); err == nil {
			parts, slots = parts+1, slots+n
			if i+1 == len(w.log) || w.log[i+1] != "word" {
				t.Fatalf("no answer behind each part: %q", w.log)
			}
		}
	}
	if parts < 3 || slots <= 600-128 || w.machine.Due() {
		t.Fatalf("%d parts with %d slots, due %v", parts, slots, w.machine.Due())
	}
	// A part, or only its answer, is lost with its session: the next word brings what is due.
	for left := 1; left <= 2; left++ { // the word of READY, and the part
		w.writes(130)
		w.connect(launchA, launchB, left)
		ahead()
		w.run()
		w.connect(launchA, launchB, -1)
		w.ok()
		if w.machine.Due() {
			t.Fatalf("%d came through, still due: %q", left, w.log[len(w.log)-6:])
		}
	}
	// B has a slot open.
	w.writes(200)
	w.connect(launchA, launchB, 3) // the word, the certificates and the grant
	w.setup(launchA)
	if _, err := w.advance(); err != nil {
		t.Fatal(err)
	}
	n := len(w.log)
	w.connect(launchA, launchB, -1)
	ahead()
	w.run()
	if got := fmt.Sprint(w.log[n:]); got != fmt.Sprintf("[word phase %d phase %d]", record.TxnSessionKind, record.NormalAcceptanceKind) { // the grant comes again
		t.Fatalf("beside an open slot: %q", w.log[n:])
	}
}

// Who has no part in the order takes nothing about it, and an End is made only for a node
// that has what its role needs.
func TestOrderWireRefusals(t *testing.T) {
	w := newWired(t)
	w.connectAll()
	ctx := t.Context()
	for name, err := range map[string]error{
		"a word at B":                w.ends[launchB].Control(ctx, launchA, record.OrderKnown{}, sender{w, launchB, launchA}),
		"a word of another node":     w.ends[launchA].Control(ctx, launchO1, record.OrderKnown{}, sender{w, launchA, launchO1}),
		"certificates at A":          w.ends[launchA].Control(ctx, launchB, record.OrderCertificates{}, sender{w, launchA, launchB}),
		"certificates of another":    w.ends[launchB].Control(ctx, launchO1, record.OrderCertificates{}, sender{w, launchB, launchA}),
		"ahead from B":               w.ends[launchB].Ahead(ctx, sender{w, launchB, launchA}),
		"a word from another node":   w.ends[launchO1].Say(ctx, sender{w, launchO1, launchA}),
		"a reply on the phase wire":  w.ends[launchA].Send(ctx, origintxn.Message{From: launchA, To: launchO1, Kind: origintxn.MsgReply}, sender{w, launchA, launchO1}),
		"a grant of too many frames": w.ends[launchA].Send(ctx, origintxn.Message{From: launchA, To: launchB, Kind: origintxn.MsgGrant, Frames: make([][]byte, 2)}, sender{w, launchA, launchB}),
	} {
		if !errors.Is(err, orderwire.ErrRole) {
			t.Errorf("%s: %v", name, err)
		}
	}
	deliver := func(context.Context, origintxn.Message) error { return nil }
	locked := func(_ context.Context, step func() error) error { return step() }
	for name, c := range map[string]orderwire.Config{
		"A without its Machine": {Self: launchA, Authority: w.authority, Locked: locked, Deliver: deliver},
		"A without a lock":      {Self: launchA, Authority: w.authority, Machine: w.machine, Deliver: deliver},
		"B without its partner": {Self: launchB, Authority: w.authority, Locked: locked, Deliver: deliver},
		"an origin with one":    {Self: launchO1, Authority: w.authority, Partner: w.b, Locked: locked, Deliver: deliver},
		"A with B's right":      {Self: launchA, Authority: w.authority, Machine: w.machine, Locked: locked, Deliver: deliver, Right: func() (func(), error) { return func() {}, nil }},
		"no engine":             {Self: launchO1, Authority: w.authority},
	} {
		if _, err := orderwire.New(c); !errors.Is(err, orderwire.ErrRole) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
