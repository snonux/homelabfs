package book

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// The tests here run real books, streams and barrier machines on three nodes
// and lose what a network and a crash can lose. A set must end one way: what
// any sequencer reported, every later one reports.

// fault is what happens to one ask.
type fault int

const (
	delivered  fault = iota
	lostAsk          // B never sees it
	lostAnswer       // B answers, A does not hear it
	lateAsk          // B sees it at some later time, A does not wait
)

type installed struct{ epoch, generation uint64 }

// endsWorld is three nodes, what each has installed and every sequencer that
// still runs, those that do not know that they were replaced included.
type endsWorld struct {
	t         *testing.T
	nodes     [3]*node
	installed [3]installed
	seqs      []*sequencer
	now       time.Duration
	epoch     uint64
	installs  uint64
	fault     func(*sequencer, record.SnapshotAsk) fault
	place     func() (write, report bool)
	crash     func(barrier.Point) bool
	between   func() // runs after B answered and before A hears it
	late      []func()
	sets      []record.UUID
	ends      map[record.UUID]string
	trace     []string
}

// sequencer is A of one install.
type sequencer struct {
	w            *endsWorld
	a, b         int
	aLife, bLife byte
	in           installed
	auth         record.NormalAuthority
	m            *barrier.Machine
	r            *Records // of m
	acks         int
}

func newEndsWorld(t *testing.T) *endsWorld {
	w := &endsWorld{t: t, ends: map[record.UUID]string{}}
	for i := range w.nodes {
		w.nodes[i] = newNode(t, byte(i+1))
	}
	return w
}

func (w *endsWorld) log(format string, args ...any) {
	w.trace = append(w.trace, fmt.Sprintf(format, args...))
}

func (w *endsWorld) fatal(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\n%s", fmt.Sprintf(format, args...), strings.Join(w.trace, "\n"))
}

func (w *endsWorld) authority(a, b int, epoch uint64) record.NormalAuthority {
	all := []record.UUID{id(1), id(2), id(3)}
	return record.NormalAuthority{Cluster: cluster, Registry: id(0xc3), RegistryRevision: 1, RecoveryGeneration: id(0xc4), Closure: closure, ManifestVersion: 1, Admitted: all,
		Volumes:   []record.NormalVolume{{Volume: volume, Generation: id(0x22), Configuration: id(0x33), Epoch: epoch, Replicas: all}},
		Sequencer: w.nodes[a].launch(), OwnerPartner: w.nodes[b].launch(), FenceLineage: []record.Hash{{0xfe}}}
}

// install makes a and b the pair of a new authority, or installs their
// current one again. The third node hears nothing.
func (w *endsWorld) install(a, b int, again bool) *sequencer {
	if !again {
		w.epoch++
	}
	w.installs++
	in := installed{w.epoch, w.installs}
	w.installed[a], w.installed[b] = in, in
	s := &sequencer{w: w, a: a, b: b, aLife: w.nodes[a].life, bLife: w.nodes[b].life, in: in, auth: w.authority(a, b, w.epoch)}
	w.seqs = append(w.seqs, s)
	w.log("install %d: A=%d B=%d epoch %d", in.generation, a, b, in.epoch)
	return s
}

func (s *sequencer) alive() bool {
	return s.w.nodes[s.a].life == s.aLife
}

func (s *sequencer) current() error {
	if !s.alive() || s.w.installed[s.a] != s.in {
		return errClosed
	}
	return nil
}

// atB is what B's node says about the authority of s.
func (s *sequencer) atB() error {
	if s.w.nodes[s.b].life != s.bLife || s.w.installed[s.b].epoch != s.in.epoch {
		return errClosed
	}
	return nil
}

func (s *sequencer) Ask(ctx context.Context, ask record.SnapshotAsk) (record.SnapshotAnswer, error) {
	w := s.w
	if s.current() != nil {
		return record.SnapshotAnswer{}, errClosed
	}
	ask.Nonce = id(1)
	deliver := func() (record.SnapshotAnswer, error) {
		if s.atB() != nil {
			return record.SnapshotAnswer{}, errLost
		}
		a, err := s.answer(ctx, ask)
		if ask.Op == record.SnapshotDecide || err != nil {
			w.log("  B=%d answers op %d of install %d: state %d %v", s.b, ask.Op, s.in.generation, a.State, err)
		}
		return a, nil
	}
	f := delivered
	if w.fault != nil {
		f = w.fault(s, ask)
	}
	switch f {
	case lostAsk:
		return record.SnapshotAnswer{}, errLost
	case lateAsk:
		w.late = append(w.late, func() { _, _ = deliver() })
		return record.SnapshotAnswer{}, errLost
	case lostAnswer:
		_, _ = deliver()
		return record.SnapshotAnswer{}, errLost
	}
	a, err := deliver()
	if err == nil && w.between != nil {
		w.between()
	}
	return a, err
}

func (s *sequencer) answer(ctx context.Context, ask record.SnapshotAsk) (record.SnapshotAnswer, error) {
	return s.w.nodes[s.b].book.Answer(ctx, ask, func() (record.NormalAuthority, error) { return s.auth, s.atB() })
}

func (s *sequencer) join() (*Records, error) {
	return s.w.nodes[s.a].book.Join(s.w.t.Context(), s, s.auth)
}

func (s *sequencer) Place(ctx context.Context, set record.UUID, payload any) ([]byte, error) {
	if err := s.current(); err != nil {
		return nil, err
	}
	write, report := true, true
	if s.w.place != nil {
		write, report = s.w.place()
	}
	n := s.w.nodes[s.a]
	if !write {
		frame, err := n.frame(set, payload)
		return frame, errors.Join(err, errors.New("failed write"))
	}
	frame, err := n.place(ctx, set, payload)
	if !report {
		return frame, errors.Join(err, errors.New("uncertain sync"))
	}
	return frame, err
}

type noGate struct{}

func (noGate) Close(context.Context, record.UUID) error { return nil }
func (noGate) Open(context.Context, record.UUID) error  { return nil }

func (s *sequencer) Capture(context.Context, record.UUID) (barrier.Capture, error) {
	h, err := record.NormalAuthorityHash(s.auth)
	st := s.w.nodes[s.a].stream
	cert := record.NormalRef{Stream: st, Sequence: 900, Creator: s.auth.Sequencer, Kind: record.NormalSelectionKind}
	return barrier.Capture{Authority: h, Checkpoint: record.Hash{2},
		Cuts:   []record.NormalCut{{Volume: volume, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: h, Sequencer: s.auth.Sequencer, Serial: 1}, Certificate: cert}}},
		Floors: []snapshot.Floor{{Stream: st, Floor: 1}}}, err
}

// open starts the barrier service of s: the exchange, then the end of every
// open set.
func (s *sequencer) open() error {
	r, err := s.join()
	if err != nil {
		return err
	}
	m, err := barrier.Open(s.w.t.Context(), r, barrier.Config{Authority: s.auth, Creator: s.auth.Sequencer, Holder: "h", Gate: noGate{}, Capture: s, Pins: &barrier.MemPins{},
		Now: func() time.Duration { return s.w.now }, Current: s.current, Crash: s.w.crash})
	if err != nil {
		return err
	}
	s.m, s.r = m, r
	s.complete()
	return nil
}

func (s *sequencer) allowlist() admin.SnapshotAllowlist {
	vol := volume.String()
	a := admin.SnapshotAllowlist{Schema: admin.SnapshotAllowlistSchema, Run: id(0x77).String(), RunK: "7", PlanSHA256: strings.Repeat("03", 32), Cluster: cluster.String(), Closure: closure.String(), HoldPrefix: "hfs_canary_7_"}
	for i := range s.w.nodes {
		for j, role := range []string{"control", "data", "journal"} {
			e := admin.SnapshotAllowlistEntry{Node: id(byte(i + 1)).String(), Host: fmt.Sprintf("hfs-test%d", i), Dataset: fmt.Sprintf("hfs%d/%s/hfs-run-7/x", i, role),
				DatasetGUID: fmt.Sprint(100 + 3*i + j), Role: role, Children: []string{}, EncryptionRoot: "root", KeyID: "k"}
			if role != "control" {
				e.Volume = &vol
			}
			a.Entries = append(a.Entries, e)
		}
	}
	return a
}

func (s *sequencer) request(set record.UUID) error {
	allow, err := admin.EncodeSnapshotAllowlist(s.allowlist())
	if err != nil {
		return err
	}
	h, _ := record.NormalAuthorityHash(s.auth)
	d := sha256.Sum256(allow)
	raw, err := admin.EncodeSnapshotBarrierRequest(admin.SnapshotBarrierRequest{Schema: admin.SnapshotBarrierRequestSchema, Closure: closure.String(), Set: set.String(),
		AllowlistSHA256: hex.EncodeToString(d[:]), PlanSHA256: strings.Repeat("03", 32), ExpectedAuthoritySHA256: hex.EncodeToString(h[:]), Kind: "clean",
		Deadlines: admin.SnapshotDeadlines{GateMS: 1000, CutMS: 1000, HoldMS: 1000}})
	if err != nil {
		return err
	}
	_, err = s.m.Request(s.w.t.Context(), raw, allow)
	if err == nil {
		s.acks = 0
		if !slices.Contains(s.w.sets, set) {
			s.w.sets = append(s.w.sets, set)
		}
	}
	return err
}

// ack sends the next hold-ack of set.
func (s *sequencer) ack(set record.UUID) error {
	es := s.allowlist().Entries
	e := es[min(s.acks, len(es)-1)]
	tag := "hfs_canary_7_" + set.String()
	d := sha256.Sum256([]byte(e.Dataset))
	raw, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: set.String(), Node: e.Node, Dataset: e.Dataset, DatasetGUID: e.DatasetGUID,
		Snapshot: e.Dataset + "@" + tag, SnapshotGUID: "5", CreateTXG: "6", HoldTag: tag, Holder: "h", Children: []admin.SnapshotAckChild{}, EntrySHA256: hex.EncodeToString(d[:])})
	if err != nil {
		return err
	}
	if _, err = s.m.HoldAck(s.w.t.Context(), raw); err == nil {
		s.acks++
	}
	return err
}

// observe compares what every running sequencer reports with what was
// reported before.
func (w *endsWorld) observe() {
	w.t.Helper()
	for _, s := range w.seqs {
		if s.m == nil || !s.alive() {
			continue
		}
		for _, set := range w.sets {
			st, err := s.m.Status(set)
			if err != nil || st.Outcome == nil {
				continue
			}
			if old := w.ends[set]; old != "" && old != st.Phase {
				w.fatal("set %s was reported %s, install %d reports %s", set, old, s.in.generation, st.Phase)
			}
			if w.ends[set] == "" {
				w.log("  install %d reports %s %s", s.in.generation, set, st.Phase)
			}
			w.ends[set] = st.Phase
		}
	}
}

func (w *endsWorld) must(err error) {
	w.t.Helper()
	if err != nil {
		w.fatal("%v", err)
	}
	w.observe()
}

// settled heals everything and has every ordered pair serve, twice: the
// first round may still need a node that holds what the others were told of.
func (w *endsWorld) settled() {
	w.t.Helper()
	w.fault, w.place, w.crash, w.between, w.late = nil, nil, nil, nil, nil
	for round := range 2 {
		for _, p := range [][2]int{{0, 1}, {1, 2}, {2, 0}, {1, 0}, {2, 1}, {0, 2}} {
			s := w.install(p[0], p[1], false)
			err := s.open()
			w.observe()
			if err != nil && (round > 0 || !errors.Is(err, ErrMissing)) {
				w.fatal("healed pair %v does not serve: %v", p, err)
			}
			if err != nil {
				continue
			}
			for _, set := range w.sets {
				st, err := s.m.Status(set)
				if err == nil && st.Outcome == nil {
					w.fatal("healed pair %v left set %s open", p, set)
				}
				if err != nil && w.ends[set] != "" {
					w.fatal("healed pair %v does not know set %s, which was reported %s: %v", p, set, w.ends[set], err)
				}
			}
		}
	}
}

// B1 of the bb5 review: B records the end of a set, A does not hear it, the
// next pair without B ends the set, and then B comes back.
func TestSetEndsOneWay(t *testing.T) {
	for _, end := range []string{"RELEASED", "ABORTED"} {
		t.Run(end, func(t *testing.T) {
			w := newEndsWorld(t)
			first := w.install(0, 1, false)
			w.must(first.open())
			w.must(first.request(set))
			_, err := first.m.Advance(t.Context())
			w.must(err)
			for range 8 {
				w.must(first.ack(set))
			}
			w.fault = func(_ *sequencer, ask record.SnapshotAsk) fault { // only the end is lost
				if ask.Op == record.SnapshotDecide {
					return lostAnswer
				}
				return delivered
			}
			if end == "RELEASED" {
				_ = first.ack(set)
			} else {
				_, _ = first.m.Abort(t.Context(), set, snapshot.ReasonOperator)
			}
			w.observe()
			w.fault = nil
			w.must(w.install(0, 2, false).open()) // B is away
			w.must(w.install(2, 1, false).open()) // the first A is away
			w.must(w.install(2, 0, false).open())
			w.settled()
		})
	}
}

// A request that only a dead A knew gives way to the later one of the same
// set, and once that one is decided, every pair takes it for the set.
func TestDecidedRequestCounts(t *testing.T) {
	w := newEndsWorld(t)
	lone := w.install(2, 0, false)
	w.must(lone.open())
	w.must(lone.request(set)) // reaches nobody
	next := w.install(0, 1, false)
	w.must(next.open())
	w.must(next.request(set))
	w.fault = func(_ *sequencer, ask record.SnapshotAsk) fault {
		if ask.Op == record.SnapshotDecide {
			return lostAnswer
		}
		return delivered
	}
	_, _ = next.m.Abort(t.Context(), set, snapshot.ReasonOperator) // B=1 decided, 0 does not know
	w.settled()
	if w.ends[set] != "ABORTED" {
		t.Fatalf("ended %q", w.ends[set])
	}
}

// Any order of installs, crashes, lost, late and repeated messages, uncertain
// writes and sequencers that do not know that they were replaced: no set is
// ever reported to have ended in two ways, and every pair serves in the end.
func TestSetsEndOneWayUnderFaults(t *testing.T) {
	const shards = 8
	runs := 1600
	if testing.Short() {
		runs = 160
	}
	var released, aborted atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for shard := range shards {
			t.Run(fmt.Sprint(shard), func(t *testing.T) {
				t.Parallel()
				for seed := shard; seed < runs; seed += shards {
					w := newEndsWorld(t)
					w.log("seed %d", seed)
					w.random(rand.New(rand.NewPCG(uint64(seed), 0xbb5)))
					w.settled()
					for _, e := range w.ends {
						if e == "RELEASED" {
							released.Add(1)
						} else {
							aborted.Add(1)
						}
					}
				}
			})
		}
	})
	if low := int64(runs / 20); released.Load() < low || aborted.Load() < low {
		t.Fatalf("the runs prove little: %d sets RELEASED, %d ABORTED", released.Load(), aborted.Load())
	}
	t.Logf("%d sets RELEASED, %d ABORTED in %d runs", released.Load(), aborted.Load(), runs)
}

func (w *endsWorld) random(r *rand.Rand) {
	chance := func(percent int) bool { return r.IntN(100) < percent }
	loss := []int{0, 10, 30}[r.IntN(3)]
	crashes, nested := 0, false
	w.fault = func(_ *sequencer, ask record.SnapshotAsk) fault {
		if ask.Op == record.SnapshotDecide && chance(loss) || chance(loss/5) {
			return fault(1 + r.IntN(3))
		}
		return delivered
	}
	w.place = func() (bool, bool) {
		if chance(98) {
			return true, true
		}
		return chance(50), false
	}
	w.crash = func(barrier.Point) bool { return crashes < 4 && chance(2) }
	crash := func(n int) {
		if crashes < 4 {
			crashes++
			w.log("node %d crashes", n)
			w.nodes[n].crash()
			w.installed[n] = installed{}
		}
	}
	try := func(s *sequencer, what string, do func() error) {
		err := do()
		w.log("install %d %s: %v", s.in.generation, what, err)
		if errors.Is(err, barrier.ErrCrash) {
			crash(s.a)
			s.m = nil
		}
		w.observe()
	}
	install := func() {
		a := r.IntN(3)
		b := (a + 1 + r.IntN(2)) % 3
		again := false
		if n := len(w.seqs); n > 0 && chance(20) {
			if last := w.seqs[n-1]; last.current() == nil && last.atB() == nil {
				a, b, again = last.a, last.b, true
			}
		}
		s := w.install(a, b, again)
		try(s, "open", s.open)
	}
	w.between = func() { // another install while an answer is on its way
		if !nested && chance(1) {
			nested = true
			install()
			nested = false
		}
	}
	install()
	next := byte(0x51)
	for range 40 {
		s := w.seqs[len(w.seqs)-1-min(r.IntN(6)/4, len(w.seqs)-1)] // now and then the one before
		switch n := r.IntN(100); {
		case n < 8:
			install()
			continue
		case n < 11:
			crash(r.IntN(3))
			continue
		case n < 14 && len(w.late) > 0:
			w.late[0]()
			w.late = w.late[1:]
			w.observe()
			continue
		case n < 17:
			w.now += time.Second + time.Millisecond
			continue
		}
		if !s.alive() || s.in.epoch == 0 {
			continue
		}
		if s.m == nil {
			if s.current() == nil {
				try(s, "open", s.open)
			}
			continue
		}
		running := record.UUID{byte(0)}
		for _, set := range w.sets {
			if st, err := s.m.Status(set); err == nil && st.Outcome == nil {
				running = set
			}
		}
		switch {
		case running == record.UUID{}:
			if chance(80) {
				next++
			}
			try(s, "request", func() error { return s.request(id(next)) })
		case chance(3):
			try(s, "abort", func() error {
				_, err := s.m.Abort(w.t.Context(), running, snapshot.ReasonOperator)
				return err
			})
		case chance(30):
			try(s, "advance", func() error { _, err := s.m.Advance(w.t.Context()); return err })
		default:
			try(s, "acks", func() error {
				for range 1 + r.IntN(9) {
					if err := s.ack(running); err != nil {
						return err
					}
				}
				return nil
			})
		}
	}
}
