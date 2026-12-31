package normalnode

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// startsWorld is a powerWorld whose nodes run the catch-up and make starts in it. The messages go over
// the memNet. The frames of the catch-up have no bulk connection: carry hands them to the receivers.
type startsWorld struct {
	*powerWorld
	takeovers *lockedTakeovers
	disks     [roles]*vfs.Simulator // of the stores of starts
	stores    [roles]*keepstore.Starts
	svc       [roles]*CatchUp
	uncarried func(from, to int) bool // if set, such frames wait
	awake     []int                   // whom until steps, nil for all
	edit      func(role int, c *startsConfig)
	options   func(role int, o *CatchUpOptions) // if set, changes what serve starts

	mu      sync.Mutex
	reports [roles][]string
}

// lockedTakeovers are takeoverDisks that several nodes ask at once.
type lockedTakeovers struct {
	mu sync.Mutex
	*takeoverDisks
}

func (d *lockedTakeovers) Load(ctx context.Context, a record.Hash) (origintxn.Takeover, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.takeoverDisks.Load(ctx, a)
}

func (d *lockedTakeovers) Keep(ctx context.Context, x origintxn.Takeover) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.takeoverDisks.Keep(ctx, x)
}

func newStartsWorld(t *testing.T, seed uint64, edit func(role int, c *startsConfig)) *startsWorld {
	t.Helper()
	return newStartsWorldOver(newPowerWorld(t, seed, vfs.Lose), seed, edit)
}

func newStartsWorldOver(p *powerWorld, seed uint64, edit func(role int, c *startsConfig)) *startsWorld {
	t := p.t
	t.Helper()
	w := &startsWorld{powerWorld: p, edit: edit}
	w.takeovers = &lockedTakeovers{takeoverDisks: newTakeoverDisks(w.powerWorld)}
	w.hide = func(e *runEvidence) { e.Takeovers = w.takeovers }
	for i := range w.disks {
		var err error
		if w.disks[i], err = vfs.NewSimulator(vfs.Config{Seed: seed + uint64(i), DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { w.stop() })
	return w
}

// serve installs the present authority and starts the catch-up of each node.
func (w *startsWorld) serve() {
	w.t.Helper()
	look5cOn(w.powerWorld)
	limits := w.images()
	for m, n := range w.nodes {
		var err error
		if w.stores[m], err = keepstore.OpenStarts(w.t.Context(), w.disks[m], "starts", keepstore.StartLimits{Images: limits}); err != nil {
			w.t.Fatal(err)
		}
		c := &startsConfig{store: w.stores[m], takeovers: w.takeovers, frames: 1, pause: time.Millisecond}
		w.edit(m, c)
		n.r.roles.cfg.runs.starts = c
		o := CatchUpOptions{Interval: 10 * time.Millisecond, Report: w.report(m), Dial: func(context.Context, fsapi.UUID) (*transport.Conn, error) {
			return nil, ErrNotReady
		}}
		if w.options != nil {
			w.options(m, &o)
		}
		if w.svc[m], err = newCatchUp(n.r, w.net.carriers[m], o); err != nil {
			w.t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w.svc[m].cancel = cancel
		w.svc[m].run(ctx) // one step, then done: Close waits for it
	}
	if !w.begin() {
		w.t.Fatal("dark")
	}
	w.net.open(roleB, roleC)
}

// images are the limits of the images of a start.
func (w *startsWorld) images() storage.Limits {
	w.t.Helper()
	_, limits, _, err := w.nodes[roleA].r.roles.captured(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	return limits
}

// rounds waits until each node has its copies.
func (w *startsWorld) rounds() {
	w.t.Helper()
	w.until("round of each node", func() bool {
		return !slices.ContainsFunc(w.svc[:], func(c *CatchUp) bool { return c.current() == nil })
	})
}

// carry hands each node what the others have in their own journals.
func (w *startsWorld) carry() {
	w.t.Helper()
	for x, from := range w.svc {
		r := from.current()
		if r == nil {
			continue
		}
		for _, j := range append([]*SharedJournal{r.own}, r.earlier...) {
			for y, to := range w.svc {
				if t := to.current(); y != x && t != nil && (w.uncarried == nil || !w.uncarried(x, y)) {
					w.hand(to, from.self.Node, CheckpointStream{Stream: j.Stream(), Source: j}, t.receiver.Status(j.Stream()).Through)
				}
			}
		}
	}
}

func (w *startsWorld) hand(to *CatchUp, from record.UUID, s CheckpointStream, through uint64) {
	w.t.Helper()
	if err := eachFrame(w.t.Context(), s, func(raw []byte, ref record.NormalRef) (bool, error) {
		if ref.Sequence <= through {
			return true, nil
		}
		_, err := to.ingest(w.t.Context(), from, raw)
		return true, err
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *startsWorld) report(m int) func(string, record.UUID, error) {
	return func(op string, peer record.UUID, err error) {
		if err != nil {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.reports[m] = append(w.reports[m], fmt.Sprintf("%s (%s): %v", op, peer, err))
		}
	}
}

func (w *startsWorld) reported(m int, parts ...string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.reports[m], func(r string) bool {
		return !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(r, p) })
	})
}

// stop ends the services and closes the stores. The nodes stay.
func (w *startsWorld) stop() {
	for i, svc := range w.svc {
		if svc != nil {
			_ = svc.Close()
			_ = w.stores[i].Close()
		}
		w.svc[i] = nil
	}
}

// until steps the catch-up of the given nodes, all if there is none, until done.
func (w *startsWorld) until(what string, done func() bool, of ...int) {
	w.t.Helper()
	if len(of) == 0 {
		of = w.awake
	}
	if len(of) == 0 {
		of = []int{roleA, roleB, roleC}
	}
	// The work on a start runs beside these steps. On a machine with too few free processors the steps would take all its time
	// (a start of 5 s took 102 s then), so they pause for as long as they took.
	var pause time.Duration
	for end := time.Now().Add(gcWait); !done(); time.Sleep(pause) {
		began := time.Now()
		for _, i := range of {
			w.svc[i].step(w.t.Context())
		}
		w.carry()
		pause = max(time.Millisecond, time.Since(began))
		if time.Now().After(end) {
			w.mu.Lock()
			defer w.mu.Unlock()
			for i, r := range w.reports {
				if r := w.svc[i].current(); r != nil {
					o, _ := w.svc[i].DeliveryObservation()
					w.t.Logf("node %d: own %d, delivery %+v", i, lastOf(r.own.OriginSource), o)
					for _, s := range r.receiver.Copies() {
						w.t.Logf("node %d: copy of %s: %+v", i, s.Origin, r.receiver.Status(s))
					}
				}
				w.t.Logf("node %d: carrier %v; %s", i, w.net.carriers[i].LastError(), strings.Join(slices.Compact(r), "\n"))
			}
			w.t.Fatalf("no %s", what)
		}
	}
}

// write is an answered write of C and one of A's own.
func (w *startsWorld) write(theirs, own string) {
	w.t.Helper()
	if s, effect := w.toldC(w.asksOfC(theirs)); !effect {
		w.t.Fatalf("C's client was not answered: %+v", s)
	}
	if s := w.asks(own).status(); s.State != origin.Replied || s.NoEffect || s.Denied != nil {
		w.t.Fatalf("A's write: %+v", s)
	}
}

// agreed waits until A knows that all nodes keep a start behind the slot after.
func (w *startsWorld) agreed(after uint64) (at keepstore.KeptStart) {
	w.t.Helper()
	hash := review6bHash(w.t, w.authority)
	w.until("start on which all agree", func() bool {
		at, _ = w.stores[roleA].Agreed()
		return at.Authority == hash && at.Serial > after
	})
	for i, s := range w.stores {
		if d, ok := s.Digest(at.Authority, at.Serial); !ok || d != at.Digest {
			w.t.Fatalf("A says that node %d keeps %x, and it has %v %x", i, at.Digest[:4], ok, d[:4])
		}
	}
	return at
}

// The nodes find the same starts over their own disks while A runs, one behind the other, and the next A goes on
// from the last one on which all agreed. A recovery from the last one has what was answered.
func TestTheNodesOfARunningAuthorityAgreeOnStarts(t *testing.T) {
	w := newStartsWorld(t, 680, func(int, *startsConfig) {})
	w.serve()
	w.write("five", "own")
	if !w.work(1) {
		t.Fatal("dark")
	}
	one := w.agreed(0)
	if one.Predecessor != (record.Hash{}) {
		t.Fatalf("the first start names %x", one.Predecessor[:4])
	}
	w.write("four", "last")
	two := w.agreed(one.Serial)
	if two.Predecessor == (record.Hash{}) {
		t.Fatal("the second start names none")
	}
	w.until("word at B and C that all agree on the first one", func() bool {
		b, okB := w.stores[roleB].Agreed()
		c, okC := w.stores[roleC].Agreed()
		return okB && okC && b.Serial >= one.Serial && c.Serial >= one.Serial
	})
	w.stop()
	w.cut(true)
	w.serve()
	w.write("six", "more")
	if !w.work(2) {
		t.Fatal("dark")
	}
	three := w.agreed(0)
	if last, _ := w.stores[roleA].Agreed(); three.Authority == two.Authority || three.Predecessor == (record.Hash{}) || last.Digest != three.Digest {
		t.Fatalf("%+v behind %+v", three, two)
	}
	w.quiet()
	last, _ := w.stores[roleA].Last()
	p, err := w.svc[roleA].startProver(t.Context(), w.svc[roleA].current(), w.authority)
	if err != nil {
		t.Fatal(err)
	}
	all := make([]*startProver, roles)
	for i := range all {
		all[i] = &startProver{starts: w.stores[i]}
	}
	for i := range w.svc {
		_ = w.svc[i].Close()
	}
	w.cut(true)
	w.recoversFrom(p.first, all, last.Digest)
}

// quiet waits until A has made no start for a while, and all agree on the last one.
func (w *startsWorld) quiet() {
	w.t.Helper()
	since, last := time.Now(), record.Hash{}
	w.until("quiet A", func() bool {
		k, _ := w.stores[roleA].Last()
		if agreed, _ := w.stores[roleA].Agreed(); k.Digest != last || agreed.Digest != k.Digest {
			since, last = time.Now(), k.Digest
		}
		return time.Since(since) > 200*time.Millisecond
	})
}

// A node that does not answer holds A at one start, and is reported. It goes on once the node is there again, also
// if the first words of each kind are lost.
func TestANodeThatDoesNotAnswerHoldsAAtOneStart(t *testing.T) {
	for role, name := range map[int]string{roleB: "B", roleC: "C"} {
		t.Run(name, func(t *testing.T) { testANodeThatDoesNotAnswer(t, role) })
	}
}

func testANodeThatDoesNotAnswer(t *testing.T, silent int) {
	w := newStartsWorld(t, 682, func(int, *startsConfig) {})
	w.serve()
	w.write("five", "own")
	w.rounds()
	others := []int{roleA, roleB + roleC - silent}
	w.until("start of A", func() bool { _, ok := w.stores[roleA].Last(); return ok }, others...)
	one, _ := w.stores[roleA].Last()
	w.write("four", "last")
	w.until("word of who is missing", func() bool {
		return w.reported(roleA, w.nodes[silent].launch.Node.String(), "WAITING(start)")
	}, others...)
	if silent == roleC { // B keeps them too, which is all that A's memory needs
		w.until("next start of A", func() bool { last, _ := w.stores[roleA].Last(); return last.Serial > one.Serial }, others...)
	} else if last, _ := w.stores[roleA].Last(); last.Digest != one.Digest {
		t.Fatalf("A went on from slot %d to %d without B", one.Serial, last.Serial)
	}
	if at, ok := w.stores[roleA].Agreed(); ok {
		t.Fatalf("all agree on %+v without node %d", at, silent)
	}
	var mu sync.Mutex
	lost := map[string]int{}
	w.net.lose.set(func(f transport.Frame) bool {
		if f.Kind != transport.NormalControl {
			return false
		}
		c, err := record.DecodeControl(f.Body)
		if err != nil {
			return false
		}
		switch c.Payload.(type) {
		case record.OrderStart, record.OrderStartProven:
			mu.Lock()
			defer mu.Unlock()
			kind := fmt.Sprintf("%T", c.Payload)
			lost[kind]++
			return lost[kind] < 4
		}
		return false
	})
	w.agreed(one.Serial)
	mu.Lock() // a run beside the steps may still send
	defer mu.Unlock()
	if len(lost) != 2 {
		t.Fatalf("lost %v", lost)
	}
}

// A node that finds another start says so, and keeps nothing for it. A makes no more then, whatever else it hears.
func TestAnotherDigestEndsTheStartsOfAnAuthority(t *testing.T) {
	w := newStartsWorld(t, 683, func(int, *startsConfig) {})
	w.serve()
	w.write("five", "own")
	w.rounds()
	w.until("start of A", func() bool { _, ok := w.stores[roleA].Last(); return ok }, roleA)
	one, _ := w.stores[roleA].Last()
	hash := review6bHash(t, w.authority)
	c := w.nodes[roleC].launch.Node

	heard := func() (word record.Hash, ok bool) {
		s := w.svc[roleA].starts.Load()
		s.mu.Lock()
		defer s.mu.Unlock()
		if v := s.voices[c]; v != nil && v.said != nil {
			return *v.said, true
		}
		return word, false
	}
	w.until("question of A", func() bool { return w.svc[roleC].starts.Load().peek() != nil }, roleA)
	w.svc[roleC].heardStart(w.nodes[roleA].launch.Node, hash, record.OrderStart{Serial: one.Serial, Digest: record.Hash{1}})
	w.until("answer of C", func() bool { _, ok := heard(); return ok }, roleC)
	if word, _ := heard(); word != one.Digest {
		t.Fatalf("C said %x and not its own %x", word[:4], one.Digest[:4])
	}
	if _, ok := w.stores[roleC].Digest(hash, one.Serial); ok || !w.reported(roleC, "nothing may be trimmed") {
		t.Fatal("C keeps a start that A does not have, or is silent about it")
	}

	s := w.svc[roleA].starts.Load()
	s.mu.Lock()
	s.voices[c].said = &record.Hash{1}
	s.voices[c].at, s.voices[c].noted = 0, record.Hash{}
	s.mu.Unlock()
	w.svc[roleA].heardStart(c, hash, record.OrderStartProven{Serial: one.Serial, Digest: one.Digest}) // too late
	w.write("four", "last")
	w.until("word of A", func() bool { return w.reported(roleA, c.String(), "nothing may be trimmed") })
	for range 50 {
		for _, i := range []int{roleA, roleB, roleC} {
			w.svc[i].step(t.Context())
		}
		w.carry()
		w.net.settle()
	}
	if last, _ := w.stores[roleA].Last(); last.Digest != one.Digest {
		t.Fatalf("A went on to slot %d", last.Serial)
	}
	if _, ok := w.stores[roleA].Agreed(); ok {
		t.Fatal("A notes that all agree")
	}
}

// peek is what A asked for last, if nothing took it yet.
func (s *startRound) peek() *record.OrderStart {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

// A node reads a bounded part of each stream, and all stop at the same slot. More starts bring them on.
func TestStartsOverABoundedPartOfTheStreams(t *testing.T) {
	const bound = 24 << 10
	w := newStartsWorld(t, 684, func(_ int, c *startsConfig) { c.bytes = bound })
	w.serve()
	for i := range 6 {
		w.write(fmt.Sprint("theirs", i), fmt.Sprint("own", i))
	}
	own := w.svc[roleA]
	w.until("round of A", func() bool { return own.current() != nil }, roleA)
	size := 0
	s := CheckpointStream{Stream: own.current().own.Stream(), Source: own.current().own}
	if err := eachFrame(t.Context(), s, func(raw []byte, _ record.NormalRef) (bool, error) { size += len(raw); return true, nil }); err != nil {
		t.Fatal(err)
	}
	if size < 3*bound {
		t.Fatalf("A's stream has %d bytes, too few for this test", size)
	}
	first := w.agreed(0)
	last := first
	for n := 1; n < 3; n++ {
		last = w.agreed(last.Serial)
	}
	if last.Serial <= first.Serial+1 {
		t.Fatalf("from slot %d to %d", first.Serial, last.Serial)
	}
}
