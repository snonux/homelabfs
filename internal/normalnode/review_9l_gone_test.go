package normalnode

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Attacks on what A passes on of a node that is gone (run_gone.go), over real sockets, receivers and Senders.

type goneWorld9l struct {
	*catchUpWorld
	sessions map[[2]int]fsapi.UUID
}

func newGoneWorld9l(t *testing.T, seed uint64) *goneWorld9l {
	t.Helper()
	w := &goneWorld9l{newCatchUpWorld(t, seed), map[[2]int]fsapi.UUID{}}
	a := w.w.nodes[roleA].launch.Node
	w.svc[roleB].transport.passes = func(from record.UUID) bool { return from == a }
	for _, p := range pairs9l {
		w.link(p, true)
	}
	w.until("the rounds", func() bool {
		return !slices.ContainsFunc(w.svc[:], func(s *CatchUp) bool { return s.current() == nil || s.current().receiver == nil })
	})
	return w
}

var pairs9l = [][2]int{{roleA, roleB}, {roleC, roleA}, {roleC, roleB}}

func (w *goneWorld9l) link(p [2]int, up bool) {
	w.w.t.Helper()
	id, is := w.sessions[p]
	switch {
	case up && !is:
		w.sessions[p], _ = w.open(p[0], p[1])
	case !up && is:
		w.w.nodes[p[0]].r.CloseSession(id)
		w.w.nodes[p[1]].r.CloseSession(id)
		delete(w.sessions, p)
	}
}

// round is a tick with the part of the step that needs starts.
func (w *goneWorld9l) round() {
	w.tick()
	s := w.svc[roleA]
	a, _, _, ok := w.w.nodes[roleA].r.installedAt()
	if r := s.current(); ok && r != nil {
		s.roles.runs = &runsConfig{starts: &startsConfig{}}
		s.passGone(w.w.t.Context(), r, a)
		s.roles.runs = nil
	}
}

func (w *goneWorld9l) has(m, of int) uint64 {
	return w.svc[m].current().receiver.Status(w.own(of).Stream()).Through
}

func (w *goneWorld9l) rounds(what string, cond func() bool) {
	w.w.t.Helper()
	w.awaitWithin(40*time.Second, what, func() bool { w.round(); return cond() })
}

// same: each copy of the journal of a node has its bytes.
func (w *goneWorld9l) same() {
	t := w.w.t
	t.Helper()
	read := func(src *segment.OriginSource, last uint64) (all [][]byte) {
		if _, err := src.EachBackIn(t.Context(), 1, last, func(data []byte, _ record.NormalRef) (bool, error) {
			all = append(all, bytes.Clone(data))
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
		return all
	}
	for of := range w.svc {
		for m := range w.svc {
			if m == of || w.has(m, of) == 0 {
				continue
			}
			src, err := w.svc[m].current().receiver.Copy(w.own(of).Stream())
			if err != nil {
				t.Fatalf("the copy of %d at %d: %v", of, m, err)
			}
			if n := w.has(m, of); !slices.EqualFunc(read(src, n), read(w.own(of).OriginSource, n), bytes.Equal) {
				t.Fatalf("node %d has other bytes of %d up to %d", m, of, n)
			}
		}
	}
}

// C comes and goes, to A alone, to B alone and to both, sessions and connections of B end, all write. No copy ever has other bytes, B gets all
// that A has while C is gone, A's own journal arrives beside it, and all converges.
func TestReview9lCComesAndGoesWhileAPasses(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w, r := newGoneWorld9l(t, 960+seed), rand.New(rand.NewPCG(seed, 9))
			passed := 0
			for range 80 {
				switch n := r.IntN(12); {
				case n < 3:
					w.write(roleC, 1+r.IntN(6))
				case n < 5:
					w.write(roleA, 1+r.IntN(6))
				case n == 5:
					w.write(roleB, 1)
				case n < 8:
					w.link(pairs9l[1], r.IntN(2) == 0)
				case n < 10:
					w.link(pairs9l[2], r.IntN(2) == 0)
				case n == 10:
					if conn := w.bulkFrom(roleB, roleA); conn != nil {
						_ = conn.Close()
					}
				default:
					w.link(pairs9l[0], false)
					w.link(pairs9l[0], true)
				}
				before, hears := w.has(roleB, roleC), w.sessions[pairs9l[2]] != (fsapi.UUID{})
				for range r.IntN(12) {
					w.round()
				}
				if !hears && w.has(roleB, roleC) > before {
					passed++
				}
			}
			w.link(pairs9l[1], true)
			w.link(pairs9l[2], false)
			w.write(roleC, 5)
			w.rounds("C's frames at A", func() bool { return w.through(roleC, roleA) >= w.own(roleC).owedTail9l(t) })
			w.link(pairs9l[1], false)
			w.write(roleA, 3)
			w.rounds("C's and A's frames at B", func() bool {
				return w.has(roleB, roleC) >= w.own(roleC).owedTail9l(t) && w.through(roleA, roleB) >= w.own(roleA).owedTail9l(t)
			})
			w.same()
			for _, p := range pairs9l {
				w.link(p, true)
			}
			w.write(roleC, 3)
			w.rounds("all of all", func() bool {
				for of := range w.svc {
					for m := range w.svc {
						if m != of && w.through(of, m) < w.own(of).owedTail9l(t) {
							return false
						}
					}
				}
				return true
			})
			w.same()
			for m := range w.svc {
				for _, bad := range []string{"not taken after", "gap in journal", "only the creator's own", "conflict"} {
					if w.reported(m, bad) {
						t.Errorf("node %d reports %q: %q", m, bad, slices.DeleteFunc(slices.Clone(w.reports[m]), func(s string) bool { return !strings.Contains(s, bad) }))
					}
				}
			}
			t.Logf("in %d of 80 steps B got frames of C without a session with it", passed)
		})
	}
}

func (j *SharedJournal) owedTail9l(t *testing.T) uint64 {
	t.Helper()
	last, err := lastOwed(t.Context(), j.OriginSource, 1, j.Next()-1)
	if err != nil {
		t.Fatal(err)
	}
	return last
}

// B's copy of C's journal fails while A passes frames of it. A's own journal goes on over the same connection.
func TestReview9lAFailedCopyDoesNotHoldA(t *testing.T) {
	w := newGoneWorld9l(t, 971)
	w.write(roleC, 2)
	w.rounds("C's first frames", func() bool { return w.has(roleB, roleC) >= 2 && w.has(roleA, roleC) >= 2 })
	w.link(pairs9l[2], false)
	w.write(roleC, 5)
	w.rounds("C's frames at A", func() bool { return w.has(roleA, roleC) >= 7 })
	failing := fmt.Sprintf("/%s/", w.w.nodes[roleC].launch.Node)
	fail := func(op string) error {
		if strings.HasPrefix(op, "syncdir replica-v3/") && strings.Contains(op, failing) {
			return errInjected
		}
		return nil
	}
	w.disks[roleB].step.Store(&fail)
	w.link(pairs9l[1], false)
	w.rounds("the failure", func() bool { return w.reported(roleB, errInjected.Error()) })
	w.disks[roleB].step.Store(nil)
	conn := w.bulkFrom(roleB, roleA)
	for n := range 5 {
		w.write(roleA, 3)
		w.rounds("A's frames", func() bool { return w.through(roleA, roleB) >= w.own(roleA).owedTail9l(t) })
		if got := w.bulkFrom(roleB, roleA); n > 0 && got != conn {
			t.Fatal("the connection of A's delivery ended")
		}
		conn = w.bulkFrom(roleB, roleA)
	}
}
