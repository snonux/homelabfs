package origintxn

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// scenario is what is in flight around the crash. Request 1 is done, request
// 2 is the one under test, request 3 (in the first one) waits behind it.
type scenario struct {
	name   string
	last   uint64
	code   fsapi.TransactionCode // preflight refusal
	cancel bool
	owner  bool // through A itself, so that B holds the memory copy
}

var scenarios = []scenario{{name: "commit", last: 3}, {name: "commit-owner", last: 2, owner: true}, {name: "cancel", last: 2, cancel: true},
	{name: "reject-owner", last: 2, code: fsapi.MissingObject, owner: true}}

func (c scenario) origin(w *world) record.Launch {
	if c.owner && !w.gone[w.la.Node] {
		return w.la
	}
	return w.lw
}

// repeats: the set-up and request 1 are the same in every scenario, so only
// the first one crashes in them.
func (c scenario) repeats(w *world) bool { return c.last < 3 && len(w.told) == 0 }

// begin queues the whole scenario; nothing is delivered yet. The requests
// follow once the session is open, before or after the crash.
func (c scenario) begin(t testing.TB) *world {
	w := newWorld(newRig(t, BugNone))
	c.script(t, w)
	w.ready(c.origin(w))
	return w
}

func (c scenario) script(t testing.TB, w *world) {
	w.planner.code = c.code
	w.then = func() {
		for n := uint64(1); n <= c.last; n++ {
			rid := w.submit(c.origin(w), n)
			if c.cancel && n == 2 && !w.seq.Cancel(rid) {
				t.Fatal("cancel refused")
			}
		}
	}
}

// finish drives the successor to the end, retries every request through
// another node and checks the whole history.
func (w *world) finish(t testing.TB) {
	t.Helper()
	w.settle()
	if w.seq.Resuming() {
		t.Fatal("the successor did not finish what it adopted")
	}
	w.ready(w.lc)
	w.settle()
	w.check()
	for n := range w.requests {
		w.submit(w.lc, n)
	}
	w.settle()
	w.check()
	if err := w.seq.Verify(); err != nil {
		t.Fatalf("graph: %v", err)
	}
	for n := range w.requests {
		if n > w.seq.Session(w.session).Floor && w.told[record.RequestID{Session: w.session, Number: n}].Outcome == nil {
			t.Fatalf("request %d got no answer", n)
		}
	}
}

// expect compares the recovered outcomes with what the journals proved before.
func (w *world) expect(t testing.TB, number uint64, code fsapi.TransactionCode) func() {
	rid := record.RequestID{Session: w.session, Number: number}
	claimed, bound, commit := w.proved(rid)
	abortCode, abort := w.decision(rid, record.TxnAbort)
	return func() {
		t.Helper()
		if !claimed {
			return // unknown to the successor unless the client sends it again
		}
		p, _ := w.seq.Progress(rid)
		o := p.Reply.Outcome
		switch {
		case o == nil:
			t.Fatalf("request %d has no outcome", number)
		case commit && o.Outcome != record.TxnCommitted:
			t.Fatalf("request %d: a durable COMMIT became %+v", number, *o)
		case abort && (o.Outcome != record.TxnAborted || o.Code != abortCode):
			t.Fatalf("request %d: a durable ABORT became %+v", number, *o)
		case bound && !commit && !abort && (o.Outcome != record.TxnAborted || o.Code != uint16(fsapi.AuthorityUnavailable)):
			t.Fatalf("request %d: bound and undecided became %+v", number, *o)
		case !bound && code == 0 && o.Outcome != record.TxnCommitted:
			t.Fatalf("request %d: only claimed became %+v", number, *o)
		}
	}
}

// known is everything a crash can leave behind: the durable frames, and what
// clients and readers have already learnt.
func (w *world) known() (n int) {
	for _, l := range w.logs {
		n += len(l.durable)
	}
	return n + len(w.told) + len(w.seen)
}

// states lists the message counts at which what changes, from 0. One crash in
// each covers every message in between.
func (w *world) states(what func() int) []int {
	out, last := []int{0}, what()
	for n := 1; w.move(); n++ {
		if now := what(); now != last {
			out, last = append(out, n), now
		}
	}
	return out
}

// choices counts the durable choices. Recover selects from nothing else: a
// result frame changes no outcome.
func (w *world) choices() (n int) {
	for _, l := range w.logs {
		for _, raw := range l.durable {
			d, err := decode(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			if _, ok := d.rec.Payload.(record.OriginChoice); ok {
				n++
			}
		}
	}
	return n
}

func (w *world) advance(n int) {
	for range n {
		w.move()
	}
}

// Restart of A in every state, with its own journal, and takeover by B with A's
// journal readable.
func TestResumeAfterACrashInEveryState(t *testing.T) {
	for _, c := range scenarios {
		for _, takeover := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/takeover=%v", c.name, takeover), func(t *testing.T) {
				t.Parallel()
				probe := c.begin(t)
				states := probe.states(probe.known)
				if len(states) < 15 {
					t.Fatalf("only %d states", len(states))
				}
				for _, at := range states {
					w := c.begin(t)
					w.advance(at)
					if c.repeats(w) {
						continue
					}
					w.crash(w.la)
					var after []func()
					for n := uint64(1); n <= c.last; n++ {
						after = append(after, w.expect(t, n, c.code))
					}
					a, b := w.la, w.lb
					if takeover {
						a, b = w.lb, w.lc
					}
					if err := w.recover(a, b); err != nil {
						t.Fatalf("message %d: %v", at, err)
					}
					w.settle()
					for _, f := range after {
						f()
					}
					w.finish(t)
				}
			})
		}
	}
}

// crashLog stops its node inside a durable step: before the sync, or after it
// and before anyone hears of it.
type crashLog struct {
	*memLog
	left  *int
	after bool
	hit   func()
}

var errCrash = errors.New("crash in the journal")

func (l *crashLog) Sync() error {
	if *l.left--; *l.left != 0 {
		return l.memLog.Sync()
	}
	if l.after {
		_ = l.memLog.Sync()
	}
	l.hit()
	return errCrash
}

// The origin's node dies before and after each single sync. Both the requester
// and A are on that node in the owner case.
func TestResumeAfterACrashAroundEverySync(t *testing.T) {
	for _, c := range scenarios {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/after=%v", c.name, after), func(t *testing.T) {
				t.Parallel()
				reached := 0
				for n := 1; ; n++ {
					w := newWorld(newRig(t, BugNone))
					o := c.origin(w)
					left, hit := n, false
					w.org[o].log = &crashLog{memLog: w.logs[o], left: &left, after: after, hit: func() { hit = true }}
					c.script(t, w)
					w.ready(o)
					for !hit {
						w.poll()
						if len(w.queue) == 0 {
							break
						}
						m := w.queue[0]
						w.queue = w.queue[1:]
						if m.Kind == MsgGrant && !m.Memory || m.Kind == MsgPrepared || m.Kind == MsgSelection {
							if err := w.org[m.To].Handle(m); err != nil && !hit {
								t.Fatal(err)
							}
							continue
						}
						w.pass(m)
					}
					if !hit {
						break
					}
					if c.repeats(w) {
						continue
					}
					reached++
					w.crash(o)
					if !c.owner {
						w.crash(w.la)
					}
					var want []func()
					for k := uint64(1); k <= c.last; k++ {
						want = append(want, w.expect(t, k, c.code))
					}
					if err := w.recover(w.la, w.lb); err != nil {
						t.Fatalf("sync %d: %v", n, err)
					}
					w.settle()
					for _, f := range want {
						f()
					}
					w.finish(t)
				}
				if reached < 4 {
					t.Fatalf("only %d syncs", reached)
				}
			})
		}
	}
}

// The successor dies as well, in every state of its own resumption.
// The newest chain alone then says less than the older one: reading only it
// would abort a committed transaction.
func TestResumeAfterASecondCrashInEveryState(t *testing.T) {
	c := scenarios[0]
	c.last = 1
	first := func(t testing.TB, at int) *world {
		w := c.begin(t)
		w.advance(at)
		w.crash(w.la)
		return w
	}
	whole := c.begin(t)
	points := whole.states(whole.choices)
	if len(points) < 16 { // 3 set-up slots, 12 of one commit, the start
		t.Fatalf("only %d first crash points", len(points))
	}
	for i, at := range points {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			t.Parallel()
			probe := first(t, at)
			if err := probe.recover(probe.la, probe.lb); err != nil {
				t.Fatal(err)
			}
			seconds := probe.states(probe.choices)
			if i > 4 && len(seconds) < 4 { // nothing to resume before that
				t.Fatalf("only %d second crash points", len(seconds))
			}
			for _, second := range seconds {
				w := first(t, at)
				if err := w.recover(w.la, w.lb); err != nil {
					t.Fatal(err)
				}
				w.advance(second)
				w.crash(w.la)
				want := w.expect(t, 1, 0) // over both chains
				if err := w.recover(w.lb, w.lc); err != nil {
					t.Fatalf("second crash at %d: %v", second, err)
				}
				w.settle()
				want()
				w.finish(t)
			}
		})
	}
}

// Random schedules: reordered and repeated messages, clients that retry
// through any node, and up to five crashes of any nodes in any phase, the
// successor's own resumption included.
func TestResumeRandomSchedules(t *testing.T) {
	seeds := 120 // 400 passed as well; the package must stay far below the 10 minute default
	if testing.Short() {
		seeds = 60
	}
	for shard := range 4 {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			randomSchedules(t, shard, seeds)
		})
	}
}

func randomSchedules(t *testing.T, first, seeds int) {
	recoveries, retired := 0, 0
	for seed := first; seed < seeds; seed += 4 {
		rng := rand.New(rand.NewPCG(uint64(seed), 15))
		w := newWorld(newRig(t, BugNone))
		w.ready(w.nodes()[rng.IntN(4)])
		faults := 1 + rng.IntN(5)
		number := uint64(0)
		for step := 0; step < 1500 && (faults > 0 || step < 300); step++ {
			w.drain()
			w.floor = w.seq.Session(w.session).Floor
			switch k := rng.IntN(100); {
			case k < 4 && number < 6 && w.seq.SessionOpen(w.session) && w.seq.AffinityOpen():
				number++
				w.submit(w.nodes()[rng.IntN(4)], number)
			case k < 6 && number > 0:
				w.submit(w.nodes()[rng.IntN(4)], 1+rng.Uint64N(number))
			case k < 7 && number > 0:
				w.seq.Cancel(record.RequestID{Session: w.session, Number: 1 + rng.Uint64N(number)})
			case k < 12 && number > 0:
				through := w.seq.Session(w.session).Floor // up to the first open request
				for through < number {
					p, ok := w.seq.Progress(record.RequestID{Session: w.session, Number: through + 1})
					if ok && p.Reply.Outcome == nil {
						break
					}
					through++
				}
				if err := w.retire(w.nodes()[rng.IntN(4)], through); err == nil {
					retired++
				} else if !errors.Is(err, ErrUnresolved) && !errors.Is(err, ErrSessionState) {
					t.Fatalf("seed %d step %d: %v", seed, step, err)
				}
			case k < 14 && faults > 0:
				faults--
				for i, l := range w.nodes() {
					if i == 0 || rng.IntN(3) == 0 {
						w.crash(l)
					}
				}
				members := []record.Launch{w.la, w.lb, w.lc}
				rng.Shuffle(3, func(i, j int) { members[i], members[j] = members[j], members[i] })
				if err := w.recover(members[0], members[1]); err != nil {
					t.Fatalf("seed %d step %d: %v", seed, step, err)
				}
				recoveries++
				if s := w.seq.Session(w.session); s.Floor < w.floor {
					t.Fatalf("seed %d step %d: floor %d became %+v", seed, step, w.floor, s)
				}
			case len(w.queue) > 0:
				i := rng.IntN(len(w.queue))
				m := w.queue[i]
				if rng.IntN(5) != 0 {
					w.queue = slices.Delete(w.queue, i, i+1)
				}
				w.pass(m)
			default:
				w.ready(w.nodes()[rng.IntN(4)])
			}
		}
		w.settle()
		if number > 0 {
			w.finish(t)
		}
	}
	if recoveries < seeds/4 || retired < seeds/32 {
		t.Fatalf("only %d recoveries, %d floors", recoveries, retired)
	}
}
