package book

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Two things must hold whatever happened: a set has one outcome, and once the
// faults stop every pair serves again (healthy). Only the second one shows a
// set that ended once and then blocks every later service.

// restart ends node n's process and starts the next one.
func (w *endsWorld) restart(n int) {
	w.t.Helper()
	w.log("node %d restarts", n)
	w.nodes[n].crash()
	w.installed[n] = installed{}
}

// healthy ends all faults and has every pair serve, before and after every
// node restarted. Each service knows every reported outcome.
func (w *endsWorld) healthy() {
	w.t.Helper()
	w.settled()
	for n := range w.nodes {
		w.restart(n)
		w.settled()
	}
}

// B3 of the bb5 review: a set is requested at two sequencers. One request is
// decided, and the other one, which has a CUT, comes back with its node.
func TestDecisionOutranksAnotherCut(t *testing.T) {
	w := newEndsWorld(t)
	lone := w.install(2, 0, false)
	w.must(lone.open())
	w.must(lone.request(set)) // reaches nobody

	next := w.install(0, 1, false) // node 2 is away
	w.crash = func(p barrier.Point) bool { return p == barrier.PointCut }
	w.must(next.open())
	w.must(next.request(set))
	if _, err := next.m.Advance(t.Context()); !errors.Is(err, barrier.ErrCrash) {
		t.Fatalf("advance: %v", err)
	}
	w.crash = nil
	w.restart(0)

	w.must(w.install(2, 1, false).open()) // node 0 is away
	if w.ends[set] != "ABORTED" {
		t.Fatalf("ended %q", w.ends[set])
	}
	w.healthy()
}

// B4 of the bb5 review: the write of a record ends uncertain, but the record
// is in A's stream, or it is not. The next install of the same process knows
// which, whether the node is A or B then, for every kind of record.
func TestNextInstallSettlesAnUncertainWrite(t *testing.T) {
	for _, kind := range []string{"REQUESTED", "CUT", "hold-ack", "RELEASED", "ABORTED", "DISCARD"} {
		for _, durable := range []bool{true, false} {
			for _, nextA := range []int{0, 2} { // node 0 wrote it; then it is A or B
				t.Run(fmt.Sprintf("%s durable %v next A %d", kind, durable, nextA), func(t *testing.T) {
					w := newEndsWorld(t)
					first := w.install(0, 1, false)
					w.must(first.open())
					uncertain := func() { w.place = func() (bool, bool) { return durable, false } }
					if kind == "REQUESTED" {
						uncertain()
					}
					err := first.request(set)
					if kind != "REQUESTED" {
						w.must(err)
						if kind == "CUT" {
							uncertain()
						}
						_, err = first.m.Advance(t.Context())
					}
					if kind == "hold-ack" || kind == "RELEASED" {
						w.must(err)
						for range 8 {
							w.must(first.ack(set))
						}
						if kind == "hold-ack" {
							uncertain()
						} else { // the last hold-ack is certain
							calls := 0
							w.place = func() (bool, bool) { calls++; return calls == 1 || durable, calls == 1 }
						}
						err = first.ack(set)
					}
					if kind == "ABORTED" {
						w.must(err)
						uncertain()
						_, err = first.m.Abort(t.Context(), set, snapshot.ReasonOperator)
					}
					if kind == "DISCARD" { // B2 of the ab5 review
						w.must(err)
						_, err = first.m.Abort(t.Context(), set, snapshot.ReasonOperator)
						w.must(err)
						uncertain()
						err = first.release(set)
					}
					if err == nil {
						t.Fatal("an uncertain write succeeded")
					}
					w.place = nil
					w.observe()

					next := w.install(nextA, 2-nextA, false) // node 1 is away
					w.must(next.open())
					st, err := next.m.Status(set)
					want := "ABORTED"
					switch {
					case kind == "REQUESTED" && !durable:
						want = ""
					case kind == "RELEASED":
						want = kind
					}
					if (err == nil) != (want != "") || st.Phase != want {
						t.Fatalf("the next install says %q %v, want %q", st.Phase, err, want)
					}
					if kind == "DISCARD" && st.Pinned { // decided, so completed, with one record at most per node
						t.Fatal("the decided release was not completed")
					}
					w.healthy()
				})
			}
		}
	}
}

// While the stream cannot be read, the fate of an uncertain record is unknown:
// the book neither lists nor answers, and it does not forget the question.
func TestUnreadableStreamKeepsTheDoubt(t *testing.T) {
	w := newEndsWorld(t)
	first := w.install(0, 1, false)
	w.must(first.open())
	w.place = func() (bool, bool) { return true, false }
	if first.request(set) == nil {
		t.Fatal("an uncertain write succeeded")
	}
	w.place = nil
	b := w.nodes[0].book
	unreadable, cancel := context.WithCancel(t.Context())
	cancel()
	for range 2 {
		if _, err := b.Entries(unreadable); err == nil {
			t.Fatal("listed without the uncertain record")
		}
		a, err := b.Answer(unreadable, record.SnapshotAsk{Op: record.SnapshotStore, Item: 0}, nil)
		if err == nil || a.State != record.SnapshotBusy {
			t.Fatalf("answered %+v %v", a, err)
		}
	}
	if es, err := b.Entries(t.Context()); err != nil || len(es) != 1 {
		t.Fatalf("%d records, %v", len(es), err)
	}
}

// gapFS lacks one name for a while, as when a trim removes files during a
// lookup, and counts the files that are opened.
type gapFS struct {
	segment.Backend
	gone  string
	opens int
}

func (g *gapFS) Open(ctx context.Context, name string, flags int, mode os.FileMode) (vfs.File, error) {
	g.opens++
	if g.gone != "" && strings.HasSuffix(name, g.gone) {
		return nil, fs.ErrNotExist
	}
	return g.Backend.Open(ctx, name, flags, mode)
}

// N2 and N3 of the third bb5 review: only a missing stream directory says that
// a record was not written. Any other missing file keeps it in doubt. The
// lookup reads the record's own file and no other.
func TestMissingFileKeepsTheDoubt(t *testing.T) {
	w := newEndsWorld(t)
	first := w.install(0, 1, false)
	w.must(first.open())
	n := w.nodes[0]
	for range 3 { // earlier records of other work
		if _, err := n.place(t.Context(), id(0x51), requested()); err != nil {
			t.Fatal(err)
		}
	}
	w.place = func() (bool, bool) { return true, false }
	if first.request(set) == nil {
		t.Fatal("an uncertain write succeeded")
	}
	g := &gapFS{Backend: n.sim, gone: "s00000000000000000004.hfsn"}
	n.book.streams = g
	if _, err := n.book.Entries(t.Context()); err == nil || len(n.book.doubt) != 1 {
		t.Fatalf("with its file missing: listed with %d in doubt, %v", len(n.book.doubt), err)
	}
	g.gone, g.opens = "", 0
	if es, err := n.book.Entries(t.Context()); err != nil || len(es) != 1 {
		t.Fatalf("%d records, %v", len(es), err)
	}
	if g.opens != 1 {
		t.Fatalf("the lookup opened %d files", g.opens)
	}
}

// complete checks that s, whose service is open, knows every barrier record in
// the streams of its pair, unless it was replaced while it opened. A forgotten
// one would neither block a later service nor end a set twice, so nothing else
// here finds it.
func (s *sequencer) complete() {
	s.w.t.Helper()
	if s.current() != nil || s.atB() != nil {
		return
	}
	known := map[record.NormalRef]bool{}
	for _, e := range s.r.Entries() {
		known[e.Ref] = true
	}
	for set := range s.w.releases {
		if st, err := s.m.Status(set); err == nil && st.Pinned {
			s.w.fatal("install %d undoes the reported release of set %s", s.in.generation, set)
		}
	}
	for _, n := range []int{s.a, s.b} {
		v := s.w.nodes[n]
		streams, err := segment.OriginStreams(s.w.t.Context(), v.sim, cluster, volume, id(v.n))
		for _, stream := range streams {
			err = errors.Join(err, segment.ScanOriginSource(s.w.t.Context(), v.sim, stream, segment.OriginLimits{}, func(ref record.NormalRef, _ []byte) error {
				if !known[ref] {
					return fmt.Errorf("record %d of kind %d, journal %s, is not known", ref.Sequence, ref.Kind, stream.Journal)
				}
				return nil
			}))
		}
		if err != nil {
			s.w.fatal("install %d opened over the streams of node %d: %v", s.in.generation, n, err)
		}
	}
}

// Whole lifetimes: few sets that are requested again and again at every
// sequencer, uncertain writes of every kind, restarts, lost and late messages,
// sequencers that do not know that they were replaced, and one node away at a
// time. A set never has two outcomes, every service knows all records in the
// streams of its pair, the two nodes that are left serve or lack records of the
// third one, and in the end every pair serves.
func TestLifetimes(t *testing.T) {
	const shards = 8
	runs := 400
	if testing.Short() {
		runs = 240
	}
	var released, aborted, uncertain, again, discarded atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for shard := range shards {
			t.Run(fmt.Sprint(shard), func(t *testing.T) {
				t.Parallel()
				for seed := shard; seed < runs; seed += shards {
					l := lifetime{endsWorld: newEndsWorld(t), r: rand.New(rand.NewPCG(uint64(seed), 0xb3b4)), away: -1, asked: map[record.UUID]int{}}
					l.log("seed %d", seed)
					l.run()
					for _, e := range l.ends {
						if e == "RELEASED" {
							released.Add(1)
						} else {
							aborted.Add(1)
						}
					}
					uncertain.Add(int64(l.uncertain))
					discarded.Add(int64(len(l.releases)))
					for _, n := range l.asked {
						if n > 1 {
							again.Add(1)
						}
					}
				}
			})
		}
	})
	t.Logf("%d runs: %d sets RELEASED, %d ABORTED, %d discarded, %d requested more than once, %d uncertain writes", runs, released.Load(), aborted.Load(), discarded.Load(), again.Load(), uncertain.Load())
	low := int64(runs / 20)
	for _, n := range []int64{released.Load(), aborted.Load(), uncertain.Load(), again.Load(), discarded.Load()} {
		if n < low {
			t.Fatal("the runs prove little")
		}
	}
}

type lifetime struct {
	*endsWorld
	r         *rand.Rand
	away      int // the node that nobody reaches, or -1
	turns     int // the more, the sooner the next install comes: 10 to 25
	uncertain int
	asked     map[record.UUID]int // accepted requests of each set
}

func (l *lifetime) chance(percent int) bool { return l.r.IntN(100) < percent }

func (l *lifetime) run() {
	loss, doubt, crash := []int{0, 10, 30}[l.r.IntN(3)], []int{0, 5, 15}[l.r.IntN(3)], []int{0, 3, 15}[l.r.IntN(3)]
	l.turns = []int{12, 18, 25}[l.r.IntN(3)]
	l.fault = func(s *sequencer, ask record.SnapshotAsk) fault {
		switch {
		case s.a == l.away || s.b == l.away:
			return []fault{lostAsk, lateAsk}[l.r.IntN(2)]
		case ask.Op >= record.SnapshotDecide && l.chance(loss) || l.chance(loss/5):
			return fault(1 + l.r.IntN(3))
		}
		return delivered
	}
	l.place = func() (bool, bool) {
		if !l.chance(doubt) {
			return true, true
		}
		l.uncertain++
		return l.chance(70), false
	}
	l.crash = func(barrier.Point) bool { return l.chance(crash) }
	for range 60 {
		l.step()
	}
	l.fault, l.place, l.crash, l.late = nil, nil, nil, nil
	if l.away >= 0 { // the other two go on without it
		l.log("the faults stop, node %d stays away", l.away)
		pair := slices.DeleteFunc([]int{0, 1, 2}, func(n int) bool { return n == l.away })
		for range 2 {
			slices.Reverse(pair)
			err := l.install(pair[0], pair[1], false).open()
			if l.observe(); err != nil && !errors.Is(err, ErrMissing) {
				l.fatal("pair %v does not serve: %v", pair, err)
			}
		}
	}
	l.healthy()
}

func (l *lifetime) step() {
	switch n := l.r.IntN(100); {
	case n < 10:
		if l.away >= 0 {
			l.log("node %d is back", l.away)
			l.away = -1
		} else {
			l.away = l.r.IntN(3)
			l.log("node %d is away", l.away)
		}
	case n < l.turns || len(l.seqs) == 0:
		l.next()
	case n >= 25 && n < 29:
		l.restart(l.r.IntN(3))
	case n >= 29 && n < 33 && len(l.late) > 0:
		i := l.r.IntN(len(l.late))
		late := l.late[i]
		l.late = slices.Delete(l.late, i, i+1)
		late()
	case n >= 33 && n < 36:
		l.now += time.Second + time.Millisecond
	default:
		// Now and then a sequencer that may not know that it was replaced.
		s := l.seqs[len(l.seqs)-1-min(l.r.IntN(6)/4, len(l.seqs)-1)]
		if s.alive() {
			l.work(s)
		}
	}
	l.observe()
}

// next installs another pair, or the same one again, of the nodes that are
// reachable.
func (l *lifetime) next() {
	pair := slices.DeleteFunc(l.r.Perm(3), func(n int) bool { return n == l.away })
	l.try(l.install(pair[0], pair[1], false), "open", nil)
}

// try runs do, or opens s; a crash point restarts A.
func (l *lifetime) try(s *sequencer, what string, do func() error) {
	if do == nil {
		do = s.open
	}
	err := do()
	l.log("install %d %s: %v", s.in.generation, what, err)
	if errors.Is(err, barrier.ErrCrash) {
		s.m = nil
		l.restart(s.a)
		if l.chance(60) {
			l.leave(s.a)
		}
	}
}

// leave has node n go away right after it wrote something that perhaps nobody
// else has; whoever was away is back.
func (l *lifetime) leave(n int) {
	l.away = n
	l.log("node %d goes away with what it wrote", n)
}

func (l *lifetime) work(s *sequencer) {
	if s.m == nil {
		if s.current() == nil {
			l.try(s, "open", nil)
		}
		return
	}
	var running *record.UUID
	for _, set := range l.sets {
		if st, err := s.m.Status(set); err == nil && st.Outcome == nil {
			running = &set
		}
	}
	switch {
	case running == nil:
		set := id(byte(0x51 + l.r.IntN(3)))
		if _, err := s.m.Status(set); err == nil {
			l.try(s, "discard "+set.String()[:2], func() error { return s.release(set) }) // known: a repeat of the request starts nothing
			if l.chance(25) {
				l.leave(s.a)
			}
			return
		}
		l.try(s, "request "+set.String()[:2], func() error {
			err := s.request(set)
			if err == nil {
				l.asked[set]++
			}
			return err
		})
		if l.chance(25) {
			l.leave(s.a)
		}
	case l.chance(5):
		l.try(s, "abort", func() error {
			_, err := s.m.Abort(l.t.Context(), *running, snapshot.ReasonOperator)
			return err
		})
	case l.chance(40):
		l.try(s, "advance", func() error { _, err := s.m.Advance(l.t.Context()); return err })
	default:
		l.try(s, "acks", func() error {
			for range 3 + l.r.IntN(7) {
				if err := s.ack(*running); err != nil {
					return err
				}
			}
			return nil
		})
	}
}
