// The fault model of the bb5 durability review, round 3 (REVIEW-bb5-3.md on
// branch bb5-review-3). It runs real books, streams and barrier machines on
// three nodes (endsWorld in ends_test.go) through 60 random steps each.
//
// Faults: lost, late and doubled asks, crashes at every barrier point,
// restarts, one node away at a time, replaced sequencers that do not know it,
// installs of the same authority, streams that cannot be read for a while, and
// failed writes that leave a whole, an unsynced, a torn, an empty or no frame.
// Each epoch has its own stream in one journal, as in the daemon.
//
// Checks:
//   - completeness (complete): after every successful open, A knows every
//     barrier record in the streams of A and B. Only this check finds a frame
//     in doubt that the book forgets (B4 of the review);
//   - pins (complete): B alone keeps every pin that A's service holds;
//   - one outcome (endsWorld.observe): no set is reported to end in two ways;
//   - liveness (serve): once the faults stop, the two nodes that are left serve
//     or report missing records, and then all six pairs serve and know every
//     reported end, also after a restart of each node.
//
// Run it (HFS_RUNS seeds from HFS_FIRST on; the default is 80 from 0):
//
//	go test -count=1 -v -run TestReviewModel ./internal/snapshot/book/
//	HFS_RUNS=12000 HFS_FIRST=1000 go test -count=1 -v -timeout 60m -run TestReviewModel ./internal/snapshot/book/
//
// HFS_BLIND=1 turns the completeness and pin checks off, to see what the other
// two find alone. A failure prints its seed and every step; to repeat it, set
// HFS_FIRST to that seed and HFS_RUNS=1.

package book

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// flaky is a node's streams, which cannot be read while fail says so.
type flaky struct {
	segment.Backend
	fail func() bool
}

func (f flaky) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if f.fail != nil && f.fail() {
		return nil, errors.New("EIO")
	}
	return f.Backend.OpenDir(ctx, name)
}

type rmodel struct {
	*endsWorld
	r     *rand.Rand
	away  int
	doubt int
	eio   int
	gated [3]uint64 // the epoch whose stream a failed write ended
	recs  map[*sequencer]*Records
	pins  map[*sequencer]*barrier.MemPins
	stats *rstats
	wrote map[string]int
	quiet bool // a healing round whose records were checked before
}

type rstats struct{ released, aborted, uncertain, opens, eio, twice, twoCuts atomic.Int64 }

func (m *rmodel) chance(p int) bool { return m.r.IntN(100) < p }

// rlink is s with the disk faults of its stream.
type rlink struct {
	*sequencer
	m *rmodel
}

func mkdirs(v *node) {
	dir, ctx := segment.OriginDirectory(v.stream), v.t.Context()
	for i := range dir + "/" {
		if i > 0 && (i == len(dir) || dir[i] == '/') {
			_ = v.sim.Mkdir(ctx, dir[:i], 0o700)
		}
	}
	for d := dir; d != "."; d = parent(d) {
		_ = v.sim.SyncDir(ctx, parent(d))
	}
}

func (l rlink) Place(ctx context.Context, set record.UUID, payload any) ([]byte, error) {
	if err := l.current(); err != nil {
		return nil, err
	}
	m, v := l.m, l.w.nodes[l.a]
	if m.gated[l.a] == l.in.epoch {
		return nil, errors.New("gated")
	}
	if e := l.in.epoch + 1000; v.stream.Epoch != e {
		v.stream.Epoch, v.source, v.next = e, nil, 1
	}
	if !m.chance(m.doubt) {
		return v.place(ctx, set, payload)
	}
	m.gated[l.a] = l.in.epoch
	m.stats.uncertain.Add(1)
	frame, err := v.frame(set, payload)
	if err != nil {
		return nil, err
	}
	kind := m.r.IntN(5)
	m.log("  node %d: uncertain write %d of %T", l.a, kind, payload)
	mkdirs(v)
	if kind == 0 {
		_, err := v.place(ctx, set, payload)
		return frame, errors.Join(err, errors.New("whole and durable"))
	}
	if kind == 1 {
		return frame, errors.New("nothing written")
	}
	f, err := v.sim.Open(ctx, fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(v.stream), v.next), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		m.fatal("model: %v", err)
	}
	switch kind {
	case 2: // whole, not synced: a crash loses it
		_, _ = f.WriteAt(ctx, frame, 0)
	case 3: // torn
		_, _ = f.WriteAt(ctx, frame[:1+m.r.IntN(len(frame)-1)], 0)
		if m.chance(50) {
			_ = f.Sync(ctx)
			_ = v.sim.SyncDir(ctx, segment.OriginDirectory(v.stream))
		}
	}
	_ = f.Close()
	return frame, errors.New("uncertain")
}

func (m *rmodel) open(s *sequencer) error {
	r, err := s.w.nodes[s.a].book.Join(m.t.Context(), rlink{s, m}, s.auth)
	if err != nil {
		return err
	}
	pins := &barrier.MemPins{}
	mm, err := barrier.Open(m.t.Context(), r, barrier.Config{Authority: s.auth, Creator: s.auth.Sequencer, Holder: "h", Gate: noGate{}, Capture: s, Pins: pins,
		Now: func() time.Duration { return m.now }, Current: s.current, Crash: m.crash})
	if err != nil {
		return err
	}
	s.m = mm
	m.recs[s], m.pins[s] = r, pins
	m.stats.opens.Add(1)
	if !m.quiet && os.Getenv("HFS_BLIND") == "" {
		m.complete(s)
	}
	return nil
}

// complete: no barrier record in the streams of A or B is unknown to A.
func (m *rmodel) complete(s *sequencer) {
	known, cuts := map[record.NormalRef]bool{}, map[record.UUID]int{}
	for _, e := range m.recs[s].Entries() {
		known[e.Ref] = true
		if b, err := snapshot.DecodeBarrier(e.Body); e.Kind == snapshot.BarrierKind && err == nil && b.Phase == snapshot.PhaseCut {
			if cuts[b.Set]++; cuts[b.Set] == 2 {
				m.stats.twoCuts.Add(1)
			}
		}
	}
	ctx := m.t.Context()
	for _, n := range []int{s.a, s.b} {
		v := m.nodes[n]
		streams, err := segment.OriginStreams(ctx, v.sim, cluster, volume, id(v.n))
		if err != nil {
			m.fatal("model: %v", err)
		}
		for _, st := range streams {
			err := segment.ScanOriginSource(ctx, v.sim, st, segment.OriginLimits{}, func(ref record.NormalRef, _ []byte) error {
				if ref.Kind >= record.NormalSnapshotBarrierKind && ref.Kind <= record.NormalBackupReleaseKind && !known[ref] {
					m.fatal("INCOMPLETE: install %d does not know kind %d at %d in the stream of node %d", s.in.generation, ref.Kind, ref.Sequence, n)
				}
				return nil
			})
			if err != nil {
				m.fatal("model: %v", err)
			}
		}
	}
	// B, if A dies now, keeps every pin that A's service holds.
	es, err := m.nodes[s.b].book.Entries(ctx)
	if err != nil {
		if m.eio == 0 {
			m.fatal("B's records after an open: %v", err)
		}
		return
	}
	theirs := &barrier.MemPins{}
	if err := barrier.ReinstallPins(es, theirs); err != nil {
		m.fatal("B's pins: %v", err)
	}
	for _, p := range m.pins[s].Pins() {
		if !slices.Contains(theirs.Pins(), p) {
			m.fatal("PINS: B lacks a pin of install %d: %+v", s.in.generation, p)
		}
	}
}

func (m *rmodel) reboot(n int) {
	m.log("node %d restarts", n)
	m.nodes[n].crash()
	m.installed[n], m.gated[n] = installed{}, 0
	m.wire(n)
}

func (m *rmodel) wire(n int) {
	m.nodes[n].book.streams = flaky{m.nodes[n].sim, func() bool {
		if m.eio > 0 && m.chance(m.eio) {
			m.stats.eio.Add(1)
			return true
		}
		return false
	}}
}

func (m *rmodel) try(s *sequencer, what string, do func() error) {
	err := do()
	m.log("install %d %s: %v", s.in.generation, what, err)
	if errors.Is(err, barrier.ErrCrash) {
		s.m = nil
		m.reboot(s.a)
		if m.chance(60) {
			m.away = s.a
			m.log("node %d stays away", s.a)
		}
	}
}

func (m *rmodel) install1() {
	again := false
	var a, b int
	if n := len(m.seqs); n > 0 && m.chance(15) {
		if last := m.seqs[n-1]; last.current() == nil && last.atB() == nil {
			a, b, again = last.a, last.b, true
		}
	}
	if !again {
		p := slices.DeleteFunc(m.r.Perm(3), func(n int) bool { return n == m.away })
		a, b = p[0], p[1]
	}
	s := m.install(a, b, again)
	m.try(s, "open", func() error { return m.open(s) })
}

func (m *rmodel) step() {
	switch n := m.r.IntN(100); {
	case n < 8:
		if m.away >= 0 {
			m.away = -1
		} else {
			m.away = m.r.IntN(3)
		}
		m.log("away: %d", m.away)
	case n < 22 || len(m.seqs) == 0:
		m.install1()
	case n < 26:
		m.reboot(m.r.IntN(3))
	case n < 31 && len(m.late) > 0:
		i := m.r.IntN(len(m.late))
		f := m.late[i]
		m.late = slices.Delete(m.late, i, i+1)
		f()
	case n < 34:
		m.now += time.Second + time.Millisecond
	default:
		s := m.seqs[len(m.seqs)-1-min(m.r.IntN(6)/4, len(m.seqs)-1)]
		if s.alive() {
			m.work(s)
		}
	}
	m.observe()
}

func (m *rmodel) work(s *sequencer) {
	if s.m == nil {
		if s.current() == nil {
			m.try(s, "open", func() error { return m.open(s) })
		}
		return
	}
	var running *record.UUID
	for _, set := range m.sets {
		if st, err := s.m.Status(set); err == nil && st.Outcome == nil {
			running = &set
		}
	}
	ctx := m.t.Context()
	switch {
	case running == nil:
		set := id(byte(0x51 + m.r.IntN(3)))
		if _, err := s.m.Status(set); err == nil {
			return
		}
		m.try(s, "request "+set.String()[:2], func() error {
			err := s.request(set)
			if err == nil {
				if m.wrote[set.String()]++; m.wrote[set.String()] == 2 {
					m.stats.twice.Add(1)
				}
			}
			return err
		})
		if m.chance(25) {
			m.away = s.a
			m.log("node %d goes away", s.a)
		}
	case m.chance(35): // drive it to its end
		m.try(s, "drive", func() error {
			if _, err := s.m.Advance(ctx); err != nil {
				return err
			}
			for range 9 {
				if st, err := s.m.Status(*running); err != nil || st.Outcome != nil {
					return err
				}
				if err := s.ack(*running); err != nil {
					return err
				}
			}
			return nil
		})
	case m.chance(5):
		m.try(s, "abort", func() error { _, err := s.m.Abort(ctx, *running, snapshot.ReasonOperator); return err })
	case m.chance(40):
		m.try(s, "advance", func() error { _, err := s.m.Advance(ctx); return err })
	default:
		m.try(s, "acks", func() error {
			for range 3 + m.r.IntN(7) {
				if err := s.ack(*running); err != nil {
					return err
				}
			}
			return nil
		})
	}
}

// serve: without faults the pairs of nodes all serve and know every end.
func (m *rmodel) serve(pairs [][2]int, missingOK bool) {
	for round := range 2 {
		for _, p := range pairs {
			s := m.install(p[0], p[1], false)
			err := m.open(s)
			m.observe()
			if errors.Is(err, ErrMissing) && (missingOK || round == 0) {
				continue
			}
			if err != nil {
				m.fatal("LIVENESS: pair %v does not serve: %v", p, err)
			}
			for _, set := range m.sets {
				st, err := s.m.Status(set)
				if err == nil && st.Outcome == nil {
					m.fatal("pair %v left %s open", p, set)
				}
				if err != nil && m.ends[set] != "" && !missingOK {
					m.fatal("pair %v does not know %s, reported %s", p, set, m.ends[set])
				}
			}
		}
	}
}

func (m *rmodel) run() {
	loss, crash := []int{0, 10, 30}[m.r.IntN(3)], []int{0, 3, 12}[m.r.IntN(3)]
	m.doubt, m.eio = []int{0, 6, 18}[m.r.IntN(3)], []int{0, 0, 40}[m.r.IntN(3)]
	m.fault = func(s *sequencer, ask record.SnapshotAsk) fault {
		switch {
		case s.a == m.away || s.b == m.away:
			return []fault{lostAsk, lateAsk}[m.r.IntN(2)]
		case ask.Op == record.SnapshotDecide && m.chance(loss) || m.chance(loss/5):
			return fault(1 + m.r.IntN(3))
		}
		return delivered
	}
	m.crash = func(barrier.Point) bool { return m.chance(crash) }
	for n := range m.nodes {
		m.wire(n)
	}
	for range 60 {
		m.step()
	}
	m.fault, m.crash, m.late, m.doubt, m.eio = nil, nil, nil, 0, 0
	m.log("the faults stop, away %d", m.away)
	if m.away >= 0 {
		p := slices.DeleteFunc([]int{0, 1, 2}, func(n int) bool { return n == m.away })
		m.serve([][2]int{{p[0], p[1]}, {p[1], p[0]}}, true)
	}
	all := [][2]int{{0, 1}, {1, 2}, {2, 0}, {1, 0}, {2, 1}, {0, 2}}
	m.serve(all, false)
	for n := range m.nodes {
		m.reboot(n)
		m.quiet = n < 2
		m.serve(all, false)
	}
}

func TestReviewModel(t *testing.T) {
	runs, first := 80, 0
	if n, err := strconv.Atoi(os.Getenv("HFS_RUNS")); err == nil {
		runs = n
	}
	if n, err := strconv.Atoi(os.Getenv("HFS_FIRST")); err == nil {
		first = n
	}
	var st rstats
	const shards = 8
	t.Run("seeds", func(t *testing.T) {
		for shard := range shards {
			t.Run(fmt.Sprint(shard), func(t *testing.T) {
				t.Parallel()
				for seed := first + shard; seed < first+runs; seed += shards {
					m := &rmodel{endsWorld: newEndsWorld(t), r: rand.New(rand.NewPCG(uint64(seed), 0x3333)), away: -1, stats: &st,
						recs: map[*sequencer]*Records{}, pins: map[*sequencer]*barrier.MemPins{}, wrote: map[string]int{}}
					m.log("seed %d", seed)
					m.run()
					for _, e := range m.ends {
						if e == "RELEASED" {
							st.released.Add(1)
						} else {
							st.aborted.Add(1)
						}
					}
				}
			})
		}
	})
	t.Logf("%d runs: %d RELEASED, %d ABORTED, %d opens, %d uncertain writes, %d unreadable, %d sets requested twice, %d opens saw two CUTs of a set",
		runs, st.released.Load(), st.aborted.Load(), st.opens.Load(), st.uncertain.Load(), st.eio.Load(), st.twice.Load(), st.twoCuts.Load())
}

// The book after its Close: an ask that the carrier's goroutine runs late.
func TestReviewAnswerAfterClose(t *testing.T) {
	w := newEndsWorld(t)
	s := w.install(0, 1, false)
	w.must(s.open())
	w.must(s.request(set))
	body := w.nodes[0].book.items[0]
	b := w.nodes[1].book
	w.must(b.Close())
	a, err := s.answer(t.Context(), record.SnapshotAsk{Op: record.SnapshotStore, Item: body.kind, Body: body.body, Index: 1})
	t.Logf("store after Close: state %d %v", a.State, err)
	if a.State != record.SnapshotBusy {
		t.Error("stored after Close")
	}
}
