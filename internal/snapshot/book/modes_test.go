package book

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// The model of the second ab5 review. The other random worlds release with
// DISCARD only; this one mixes REPLACE, DISCARD and RETIRE over three nodes
// with crashes, lost, late and repeated asks, uncertain writes, replaced
// sequencers and sets that are in use for a while. The oracle reads the records
// themselves: one payload per place, and what was reported is there at every
// later pair. It drives the book's steps, not Machine.BackupRelease, so it says
// nothing about seals and approvals.
type modesWorld struct {
	*endsWorld
	r        *rand.Rand
	inUse    bool
	reported map[place][]byte
	asked    map[*sequencer]map[place][]byte
	count    func(record.SnapshotReleaseMode)
}

func (w *modesWorld) open(s *sequencer) error {
	r, err := s.join()
	if err != nil {
		return err
	}
	m, err := barrier.Open(w.t.Context(), r, barrier.Config{Authority: s.auth, Creator: s.auth.Sequencer, Holder: "h", Gate: noGate{}, Capture: s, Pins: &barrier.MemPins{},
		Now: func() time.Duration { return w.now }, Current: s.current, Crash: w.crash, Referenced: func(record.UUID) error {
			if w.inUse {
				return errors.New("in use")
			}
			return nil
		}})
	if err != nil {
		return err
	}
	s.m, s.r = m, r
	w.check(s)
	return nil
}

// knownRecords is what the records of one sequencer say.
type knownRecords struct {
	ends  map[record.UUID]record.NormalRef
	cuts  map[record.UUID]record.SnapshotBarrier
	phase map[record.UUID]record.SnapshotPhase
	done  map[place][]byte
	refs  map[place]record.NormalRef
}

func (w *modesWorld) known(s *sequencer) knownRecords {
	w.t.Helper()
	k := knownRecords{map[record.UUID]record.NormalRef{}, map[record.UUID]record.SnapshotBarrier{}, map[record.UUID]record.SnapshotPhase{}, map[place][]byte{}, map[place]record.NormalRef{}}
	for _, e := range s.r.Entries() {
		v, err := record.DecodeSnapshotPayload(e.Kind, e.Body)
		if err != nil {
			w.fatal("%v", err)
		}
		switch p := v.(type) {
		case record.SnapshotBarrier:
			if p.Phase.Terminal() {
				k.ends[p.Set], k.phase[p.Set] = e.Ref, p.Phase
			} else if p.Checkpoint != nil {
				k.cuts[p.Set] = p
			}
		case record.BackupRelease:
			at := placeOf(p)
			if old := k.done[at]; old != nil && !bytes.Equal(old, e.Body) {
				w.fatal("two different records for place %v", at)
			}
			k.done[at], k.refs[at] = e.Body, e.Ref
		}
	}
	return k
}

func (w *modesWorld) mode(body []byte) record.SnapshotReleaseMode {
	w.t.Helper()
	v, err := record.DecodeSnapshotPayload(record.NormalBackupReleaseKind, body)
	r, ok := v.(record.BackupRelease)
	if err != nil || !ok {
		w.fatal("%T %v", v, err)
	}
	return r.Mode
}

func (w *modesWorld) check(s *sequencer) {
	w.t.Helper()
	k := w.known(s)
	for at, body := range w.reported {
		if !bytes.Equal(k.done[at], body) {
			w.fatal("install %d: the reported release of %v is gone or another", s.in.generation, at)
		}
		if st, err := s.m.Status(at.set); err != nil || w.mode(body) != record.ReleaseReplace && st.Pinned {
			w.fatal("install %d: %v still pinned: %+v %v", s.in.generation, at, st, err)
		}
	}
	for at := range k.done {
		if at.what == placeRetire && k.done[place{at.set, placeRelease}] == nil {
			w.fatal("a RETIRE without its REPLACE")
		}
	}
}

// choose picks a release that the records of set admit.
func (w *modesWorld) choose(k knownRecords, set record.UUID) (at place, v record.BackupRelease, ok bool) {
	end, ended := k.ends[set]
	cut, has := k.cuts[set]
	if !ended || !has {
		return at, v, false
	}
	at, v = place{set, placeRelease}, record.BackupRelease{Closure: closure, Set: set, Barrier: end, Released: cut.Floors}
	w.approvals++
	n := record.Hash{byte(w.approvals), byte(w.approvals >> 8), 1}
	switch {
	case k.done[at] != nil:
		if w.mode(k.done[at]) != record.ReleaseReplace || w.inUse {
			return at, v, false
		}
		ref := k.refs[at]
		at.what, v.Mode, v.Previous, v.Approval = placeRetire, record.ReleaseRetire, &ref, &n
	case k.phase[set] == record.SnapshotReleased && w.r.IntN(3) > 0:
		v.Mode, v.SetDigest, v.Inventory, v.Installed = record.ReleaseReplace, &n, &record.InventoryRef{Sequence: 1, Digest: n}, cut.Floors
	default:
		v.Mode, v.Approval = record.ReleaseDiscard, &n
	}
	return at, v, true
}

func (w *modesWorld) release(s *sequencer, set record.UUID) error {
	k, ctx := w.known(s), w.t.Context()
	at, v, ok := w.choose(k, set)
	if !ok {
		return nil
	}
	body, err := record.EncodeSnapshotPayload(v)
	if err != nil {
		w.fatal("%v", err)
	}
	if w.asked[s] == nil {
		w.asked[s] = map[place][]byte{}
	}
	if old := w.asked[s][at]; old != nil {
		body = old
	} else if old := s.r.DecidedRelease(set, at.what == placeRetire); old != nil {
		body = old
	}
	if err := s.r.Settle(ctx); err != nil {
		return err
	}
	if k.done[at] == nil {
		w.asked[s][at] = body
		if err := s.r.DecideRelease(ctx, body); err != nil {
			return err
		}
		if _, err := s.r.Append(ctx, s.auth.Sequencer, record.NormalBackupReleaseKind, body); err != nil {
			return err
		}
		if err := s.r.Settle(ctx); err != nil {
			return err
		}
	} else {
		body = k.done[at]
	}
	if old := w.reported[at]; old != nil && !bytes.Equal(old, body) {
		w.fatal("reported two releases for %v", at)
	}
	if w.reported[at] == nil {
		w.reported[at] = body
		w.count(w.mode(body))
	}
	return nil
}

func TestReleaseModesUnderFaults(t *testing.T) {
	const shards = 8
	runs := 800
	if testing.Short() {
		runs = 160
	}
	var mu sync.Mutex
	counts := map[record.SnapshotReleaseMode]int{}
	t.Run("seeds", func(t *testing.T) {
		for shard := range shards {
			t.Run(fmt.Sprint(shard), func(t *testing.T) {
				t.Parallel()
				for seed := shard; seed < runs; seed += shards {
					w := &modesWorld{endsWorld: newEndsWorld(t), r: rand.New(rand.NewPCG(uint64(seed), 0xab5)), reported: map[place][]byte{}, asked: map[*sequencer]map[place][]byte{},
						count: func(m record.SnapshotReleaseMode) {
							mu.Lock()
							defer mu.Unlock()
							counts[m]++
						}}
					w.log("seed %d", seed)
					w.run()
				}
			})
		}
	})
	t.Logf("%d runs: %d REPLACE, %d DISCARD, %d RETIRE reported", runs, counts[record.ReleaseReplace], counts[record.ReleaseDiscard], counts[record.ReleaseRetire])
	for _, m := range []record.SnapshotReleaseMode{record.ReleaseReplace, record.ReleaseDiscard, record.ReleaseRetire} {
		if !t.Failed() && counts[m] < runs/10 {
			t.Fatalf("the runs prove little: %v", counts)
		}
	}
}

func (w *modesWorld) run() {
	chance := func(p int) bool { return w.r.IntN(100) < p }
	s := w.install(0, 1, false)
	w.must(w.open(s))
	sets := []record.UUID{id(0x51), id(0x52)}
	for i, set := range sets { // one CAPTURED, one INCOMPLETE
		w.must(s.request(set))
		_, err := s.m.Advance(w.t.Context())
		w.must(err)
		if i == 0 {
			for range 9 {
				w.must(s.ack(set))
			}
			continue
		}
		_, err = s.m.Abort(w.t.Context(), set, snapshot.ReasonOperator)
		w.must(err)
	}
	loss := 5 + w.r.IntN(35)
	w.fault = func(_ *sequencer, ask record.SnapshotAsk) fault {
		if ask.Op >= record.SnapshotDecide && chance(loss) || ask.Op == record.SnapshotStore && chance(loss/2) || chance(2) {
			return fault(1 + w.r.IntN(3))
		}
		return delivered
	}
	w.place = func() (bool, bool) {
		if chance(92) {
			return true, true
		}
		return chance(50), false
	}
	w.crash = func(barrier.Point) bool { return chance(5) }
	for range 30 {
		w.step(sets)
	}
	w.fault, w.place, w.crash, w.late, w.inUse = nil, nil, nil, nil, false
	w.healed(sets)
}

func (w *modesWorld) lose(n int) {
	w.log("node %d crashes", n)
	w.nodes[n].crash()
	w.installed[n] = installed{}
}

func (w *modesWorld) step(sets []record.UUID) {
	s := w.seqs[len(w.seqs)-1-min(w.r.IntN(6)/4, len(w.seqs)-1)]
	switch n := w.r.IntN(100); {
	case n < 25:
		a := w.r.IntN(3)
		s = w.install(a, (a+1+w.r.IntN(2))%3, false)
	case n < 32:
		w.lose(w.r.IntN(3))
		return
	case n < 40 && len(w.late) > 0:
		w.late[0]()
		w.late = w.late[1:]
		return
	case n < 45:
		w.inUse = !w.inUse
		return
	}
	if !s.alive() || s.m == nil && s.current() != nil {
		return
	}
	var err error
	if s.m == nil {
		err = w.open(s)
		w.log("install %d open: %v", s.in.generation, err)
	} else {
		err = w.release(s, sets[w.r.IntN(2)])
		w.log("install %d release: %v", s.in.generation, err)
	}
	if errors.Is(err, barrier.ErrCrash) {
		w.lose(s.a)
	}
}

// healed lets every pair serve twice; none may leave a decided release open.
func (w *modesWorld) healed(sets []record.UUID) {
	w.t.Helper()
	for round := range 2 {
		for _, p := range [][2]int{{0, 1}, {1, 2}, {2, 0}, {1, 0}, {2, 1}, {0, 2}} {
			s := w.install(p[0], p[1], false)
			if err := w.open(s); err != nil {
				if round > 0 || !errors.Is(err, ErrMissing) {
					w.fatal("healed pair %v does not serve: %v", p, err)
				}
				continue
			}
			done := w.known(s).done
			for _, set := range sets {
				if s.r.DecidedRelease(set, false) != nil && done[place{set, placeRelease}] == nil || s.r.DecidedRelease(set, true) != nil && done[place{set, placeRetire}] == nil {
					w.fatal("pair %v leaves a decided release open", p)
				}
			}
		}
	}
}
