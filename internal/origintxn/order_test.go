package origintxn

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// line is an Order that serves runs in the order of their submission. The real one
// is sequencer.Machine, whose package tests both together.
type line struct {
	hash    record.Hash
	self    record.Launch
	streams *Streams
	base    uint64
	head    *record.SelectedRef
	turns   []*lineTurn
	refuse  error
	broken  error // of each certificate
	failed  error
	ended   int
	waits   bool // no run gets its turn
	taken   bool // every run is taken back
}

type lineTurn struct {
	line    *line
	request RunRequest
	last    *record.SelectedRef
	kinds   []uint16
}

func (l *line) SubmitRun(r RunRequest) (Turn, error) {
	if l.refuse != nil {
		return nil, l.refuse
	}
	t := &lineTurn{line: l, request: r}
	l.turns = append(l.turns, t)
	return t, nil
}

func (l *line) Head() *record.SelectedRef { return l.head }
func (l *line) Base() uint64              { return l.base }

func (l *line) place(volume record.UUID, encode Encode) error {
	stream := l.streams.journals(l.self.Node, volume)
	if _, _, err := encode(l.streams.next[stream] + 1); err != nil {
		return err
	}
	l.streams.next[stream]++
	return nil
}

func (t *lineTurn) State() TurnState {
	switch {
	case t.line.failed != nil:
		return TurnFailed
	case t.line.taken:
		return TurnRefused
	case t.line.waits:
		return TurnQueued
	case t.line.turns[t.line.ended] == t:
		return TurnHeld
	}
	return TurnQueued
}

func (t *lineTurn) Err() error { return t.line.failed }

func (t *lineTurn) Next() (record.OrderedSlot, *record.SelectedRef) {
	last, serial := t.last, uint64(1)
	if last == nil {
		last = t.line.head
	}
	if last != nil {
		serial = last.Slot.Serial + 1
	}
	return record.OrderedSlot{Authority: t.line.hash, Sequencer: t.line.self, Serial: serial}, last
}

func (t *lineTurn) Grant(_ record.OrderedSlot, volume record.UUID, encode Encode) error {
	return t.line.place(volume, func(n uint64) ([]byte, record.NormalRef, error) {
		raw, ref, err := encode(n)
		t.kinds = append(t.kinds, ref.Kind)
		return raw, ref, err
	})
}

func (t *lineTurn) Select(slot record.OrderedSlot, volume record.UUID, encode Encode) error {
	if t.line.broken != nil {
		return t.line.broken
	}
	return t.line.place(volume, func(n uint64) ([]byte, record.NormalRef, error) {
		raw, ref, err := encode(n)
		t.last = &record.SelectedRef{Slot: slot, Certificate: ref}
		return raw, ref, err
	})
}

func (t *lineTurn) End(last *record.SelectedRef, _ []record.SourceCoverage) error {
	if last != nil {
		t.line.head = last
	}
	t.line.ended++
	return nil
}

func (*lineTurn) Unseen() [][]byte { return nil }

func (t *lineTurn) Fail(err error) { t.line.failed = err }

type openGate struct{ inside int }

func (g *openGate) Enter(RunRequest) (bool, error) { g.inside++; return true, nil }
func (g *openGate) Leave(RunRequest)               { g.inside-- }

// orders makes the configuration one with an Order whose generations go on from base.
func orders(t testing.TB, base uint64) (*line, func(*Config)) {
	l := &line{base: base}
	return l, func(c *Config) {
		hash, err := record.NormalAuthorityHash(c.Authority)
		if err != nil {
			t.Fatal(err)
		}
		l.hash, l.self, l.streams = hash, c.Authority.Sequencer, c.Streams
		c.Streams.place = l.place
		c.Order, c.Gate = l, &openGate{}
	}
}

func orderedWorld(t testing.TB) (*world, *line) {
	t.Helper()
	w := newWorld(newRig(t, BugNone))
	l, configure := orders(t, 0)
	cfg := w.seq.cfg
	configure(&cfg)
	var err error
	if w.seq, err = NewSequencer(cfg); err != nil {
		t.Fatal(err)
	}
	return w, l
}

// Whatever a crash leaves open is one run and the first turn of the successor: its
// sessions, then the affinity, then the open transactions, and no other run before
// it ends. Outcomes, answers and generations are those of the engine's own order.
func TestASuccessorProtectsEverythingAgainInItsFirstRun(t *testing.T) {
	t.Parallel()
	c := scenarios[0]
	points := c.begin(t)
	open := 0
	for _, n := range points.states(points.known) {
		w := c.begin(t)
		for range n {
			w.move()
		}
		w.crash(w.la)
		next := w.next(w.lb, w.lc)
		r, err := Recover(w.input(next))
		if err != nil {
			t.Fatalf("crash after message %d: %v", n, err)
		}
		l, configure := orders(t, r.generation)
		w.configure = configure
		if err := w.install(next, r); err != nil {
			t.Fatalf("crash after message %d: %v", n, err)
		}
		again := len(r.sessions) + len(r.affinity) + len(w.seq.resuming)
		if len(w.seq.resuming) > 0 {
			open++
		}
		if again > 0 && (len(l.turns) != 1 || !l.turns[0].request.First || len(l.turns[0].request.Operations) != again) {
			t.Fatalf("crash after message %d: %d records in %d runs", n, again, len(l.turns))
		}
		w.finish(t)
		for i, turn := range l.turns {
			if turn.request.First != (i == 0 && again > 0) {
				t.Fatalf("crash after message %d: run %d of %d is first: %v", n, i, len(l.turns), turn.request.First)
			}
		}
		if again > 0 {
			requireSetupFirst(t, l.turns[0].kinds)
		}
		if l.failed != nil || l.ended != len(l.turns) {
			t.Fatalf("crash after message %d: %d of %d runs ended, %v", n, l.ended, len(l.turns), l.failed)
		}
	}
	if open == 0 {
		t.Fatal("no crash left a transaction open")
	}
}

// requireSetupFirst: sessions, affinity, transactions, each as a block.
func requireSetupFirst(t *testing.T, kinds []uint16) {
	t.Helper()
	rank := func(kind uint16) int {
		switch kind {
		case record.TxnSessionKind, record.TxnFloorKind:
			return 0
		case record.TxnAffinityKind:
			return 1
		}
		return 2
	}
	if !slices.IsSortedFunc(kinds, func(a, b uint16) int { return rank(a) - rank(b) }) {
		t.Fatalf("the successor's first run is %v", kinds)
	}
}

// A successor whose order would repeat generations is refused, before the history
// is used up.
func TestASuccessorNeedsTheRecoveredGenerations(t *testing.T) {
	w := scenarios[0].begin(t)
	w.settle()
	w.crash(w.la)
	next := w.next(w.lb, w.lc)
	r, err := Recover(w.input(next))
	if err != nil || r.generation == 0 {
		t.Fatalf("generation %d, %v", r.generation, err)
	}
	_, low := orders(t, r.generation-1)
	cfg := Config{Authority: next, Streams: w.org[next.Sequencer].streams, Journals: w.journals, Planner: w.planner, Domains: w.domains}
	low(&cfg)
	if _, err := NewSuccessor(cfg, r); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("a base below the recovered generation: %v", err)
	}
	_, w.configure = orders(t, r.generation)
	if err := w.install(next, r); err != nil {
		t.Fatal(err)
	}
}

// Setup records that need their order are never two runs, which could change places.
func TestSetupRecordsKeepTheirOrder(t *testing.T) {
	w, l := orderedWorld(t)
	if err := w.seq.PublishAffinity(w.lw, []record.UUID{w.op(), w.op()}); err == nil {
		t.Fatal("affinity copies without a slot before them were submitted")
	}
	w.ready(w.lw)
	w.settle()
	if len(l.turns) != 1 || len(l.turns[0].request.Operations) != 3 {
		t.Fatalf("session and affinity are %d runs", len(l.turns))
	}
	w.submit(w.lw, 1)
	w.settle()
	if err := w.retire(w.lw, 1); err != nil {
		t.Fatal(err)
	}
	if err := w.closeSession(w.lw); !errors.Is(err, ErrSessionState) {
		t.Fatalf("a close beside a floor under way: %v", err)
	}
	w.settle()
	if err := w.closeSession(w.lw); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if s := w.seq.Session(w.session); !s.Closed || s.Floor != 1 || w.seq.Verify() != nil {
		t.Fatalf("session %+v, graph %v", s, w.seq.Verify())
	}
}

// A run that the order does not take leaves the engine as it was.
func TestARefusedSubmissionLeavesNothing(t *testing.T) {
	w, l := orderedWorld(t)
	w.ready(w.lw)
	w.settle()
	w.submit(w.lw, 1)
	w.settle()
	l.refuse = fsapi.Busy
	before := w.seq.Session(w.session)
	if err := w.retire(w.lw, 1); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("floor: %v", err)
	}
	if err := w.closeSession(w.lw); !errors.Is(err, fsapi.Busy) && !errors.Is(err, ErrUnresolved) {
		t.Fatalf("close: %v", err)
	}
	if now := w.seq.Session(w.session); now != before {
		t.Fatalf("session %+v, was %+v", now, before)
	}
	if got := w.answer(t, 2); got != Unknown {
		t.Fatalf("a request that got no turn is answered %d", got)
	}
	l.refuse = nil
	w.settle()
	if got := w.answer(t, 2); got != Pending {
		t.Fatalf("the same request again is answered %d", got)
	}
	w.settle()
	if err := w.retire(w.lw, 2); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if s := w.seq.Session(w.session); s.Floor != 2 || w.seq.Verify() != nil {
		t.Fatalf("session %+v, graph %v", s, w.seq.Verify())
	}
}

// An error of the engine itself poisons the order; the turn is not given back.
func TestAnEngineErrorPoisonsTheOrder(t *testing.T) {
	broken := errors.New("broken")
	for name, fail := range map[string]func(*world, *line){
		"protected slot": func(w *world, _ *line) { w.seq.cur.done = func(protected, bool) error { return broken } },
		"certificate":    func(_ *world, l *line) { l.broken = broken },
	} {
		t.Run(name, func(t *testing.T) { requirePoison(t, broken, fail) })
	}
}

func requirePoison(t *testing.T, broken error, fail func(*world, *line)) {
	t.Helper()
	w, l := orderedWorld(t)
	w.ready(w.lw)
	w.settle()
	w.submit(w.lw, 1)
	fail(w, l)
	for range 100 {
		w.poll()
		if len(w.queue) == 0 || w.seq.Err() != nil {
			break
		}
		m := w.queue[0]
		w.queue = w.queue[1:]
		w.deliver(m)
	}
	if !errors.Is(w.seq.Err(), broken) || !errors.Is(l.failed, broken) || l.ended != 1 {
		t.Fatalf("engine %v, order %v, %d runs ended", w.seq.Err(), l.failed, l.ended)
	}
}
