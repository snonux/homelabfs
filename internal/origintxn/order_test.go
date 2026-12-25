package origintxn

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// line is Alone with faults. The real order is sequencer.Machine, whose package tests both
// together. An engine under it takes no ordinary operation, as under a Machine.
type line struct {
	*Alone
	turns  []*lineTurn
	refuse error
	broken error // of each certificate
	ended  int
	waits  bool // no run gets its turn
	taken  bool // every run is taken back
}

type lineTurn struct {
	*aloneTurn
	line    *line
	request RunRequest
	kinds   []uint16
}

func (l *line) SubmitRun(r RunRequest) (Turn, error) {
	if l.refuse != nil {
		return nil, l.refuse
	}
	turn, err := l.Alone.SubmitRun(r)
	if err != nil {
		return nil, err
	}
	t := &lineTurn{aloneTurn: turn.(*aloneTurn), line: l, request: r}
	l.turns = append(l.turns, t)
	return t, nil
}

func (t *lineTurn) State() TurnState {
	switch {
	case t.line.err != nil:
		return TurnFailed
	case t.line.taken:
		return TurnRefused
	case t.line.waits:
		return TurnQueued
	}
	return t.aloneTurn.State()
}

func (t *lineTurn) Grant(slot record.OrderedSlot, volume record.UUID, encode Encode) error {
	return t.aloneTurn.Grant(slot, volume, func(n uint64) ([]byte, record.NormalRef, error) {
		raw, ref, err := encode(n)
		t.kinds = append(t.kinds, ref.Kind)
		return raw, ref, err
	})
}

func (t *lineTurn) Select(slot record.OrderedSlot, volume record.UUID, encode Encode) error {
	if t.line.broken != nil {
		return t.line.broken
	}
	return t.aloneTurn.Select(slot, volume, encode)
}

func (t *lineTurn) End(last *record.SelectedRef, sources []record.SourceCoverage) error {
	t.line.ended++
	return t.aloneTurn.End(last, sources)
}

// orders makes the configuration one with a line whose generations go on from base.
func orders(t testing.TB, base uint64) (*line, func(*Config)) {
	l := &line{}
	return l, func(c *Config) {
		var err error
		if l.Alone, err = NewAlone(c.Authority, base); err != nil {
			t.Fatal(err)
		}
		c.Streams.place, c.Order, c.Gate = l.Place, l, l
	}
}

func orderedWorld(t testing.TB) (*world, *line) {
	t.Helper()
	w := newWorld(newRig(t, BugNone))
	l, configure := orders(t, 0)
	cfg := w.seq.cfg
	configure(&cfg)
	w.mem = map[record.Launch]*Memory{w.la: NewMemory(cfg.Streams, w.a), w.lb: NewMemory(w.org[w.lb].streams, w.a)}
	w.order = l.Alone
	w.share(cfg.Baseline)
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
		if l.err != nil || l.ended != len(l.turns) {
			t.Fatalf("crash after message %d: %d of %d runs ended, %v", n, l.ended, len(l.turns), l.err)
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
	if !errors.Is(w.seq.Err(), broken) || !errors.Is(l.err, broken) || l.ended != 1 {
		t.Fatalf("engine %v, order %v, %d runs ended", w.seq.Err(), l.err, l.ended)
	}
}
