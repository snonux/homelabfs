package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// works7b is pairMix.works with own writes that A declines, and with frames that get lost on the way. It gives the operations of which
// a client was told that they have no effect.
func (m *pairMix) works7b(rng *rand.Rand, n int, lossy bool) (none []record.UUID) {
	var own []ownAsk
	var declined []ownWrite
	renames := 0
	for i := range n {
		if m.dark() {
			break
		}
		kind := rng.IntN(4)
		if renames == len(script) && kind == 0 {
			kind = 1
		}
		if kind != 0 && lossy && i > n/2 { // from here on B or C may miss something
			lost := rng.IntN(6)
			m.net.lose.set(func(f transport.Frame) bool {
				if f.Kind != transport.Data {
					return false
				}
				lost--
				return lost == 0
			})
		}
		switch kind {
		case 0:
			renames++
			if m.net.lose.set(nil); !m.work(renames) {
				break
			}
		case 1:
			own = append(own, m.asks(fmt.Sprintf("own%d", i)))
		case 2:
			m.ofC[m.asksOfC(fmt.Sprintf("ofc%d", i))] = false
		default:
			m.a.handsOver.Store(false)
			m.beforeGrant = func(x ownWrite) { _, _ = x.origin.Cancel(m.t.Context(), x.operation) }
			x, granted := m.powerWorld.own(fmt.Sprintf("declined%d", i))
			m.beforeGrant = nil
			m.net.settle()
			m.a.handsOver.Store(true)
			if granted {
				declined = append(declined, x)
			}
		}
		if lossy && i > n/2 {
			if cl := m.closure(); cl != nil && cl.machine.Stuck() != nil {
				break
			}
		}
	}
	m.power[roleA].cut()
	m.net.settle()
	m.net.lose.set(nil)
	for _, w := range own {
		s := w.status()
		m.own[w.operation] = s.State == origin.Replied && !s.NoEffect && s.Denied == nil
		if s.State == origin.Replied && s.NoEffect {
			none = append(none, w.operation)
		}
	}
	for _, x := range declined {
		if x.origin == nil {
			continue
		}
		if s, _ := x.origin.Status(x.operation); s.State == origin.Replied && s.NoEffect {
			none = append(none, x.operation)
		}
	}
	for op := range m.ofC {
		_, m.ofC[op] = m.toldC(op)
	}
	return none
}

// A mix with declined writes, over cuts of A with a copy of its journal at C that is behind. What a client was told of is so in the
// history of the pair, also if it was that nothing happened.
func TestReview7bAMixWithDeclinedWrites(t *testing.T) {
	step := 17
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		step = 1
	}
	for seed := range uint64(6) { // 4 and 5 lose frames on the way
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			n, less, nothing, early := 0, 0, 0, 0
			for at := 25 + int(seed)*3; ; at += step {
				m := mix7b(t, 9900+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2])
				m.power[roleA].at = at
				var none []record.UUID
				ended := false
				if m.begin() {
					none = m.works7b(rand.New(rand.NewPCG(seed, 77)), 9, seed >= 4)
					ended = m.power[roleA].syncs < at
				}
				m.over(t)
				stream, frames := m.ofA7b()
				rng := rand.New(rand.NewPCG(seed, uint64(at)))
				if seed%2 == 0 && len(frames) > 0 {
					m.puts7b(roleC, stream, frames[:max(0, len(frames)-rng.IntN(5))])
				}
				b, err := m.both()
				if err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				e, err := m.evidenceOf(b)
				if errors.Is(err, errNoKept) && b.Basis.Own == selection.OwnUnaccepted {
					early++
					continue
				}
				if err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				start, err := m.begins(roleB, e)
				if err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				if err := m.answered(start); err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				for _, op := range none {
					nothing++
					if slices.ContainsFunc(start.history.OwnWrites(), func(w origintxn.OwnWrite) bool { return w.Operation == op && w.Commit }) {
						t.Fatalf("sync %d: a write of which the client was told that it has no effect has one", at)
					}
				}
				full, err := m.withA()
				if err != nil {
					t.Fatalf("sync %d: all three: %v", at, err)
				}
				if n++; full.history.Baseline() != start.history.Baseline() {
					less++
					if err := m.onlyLastOfA(e, full); err != nil {
						t.Errorf("sync %d: %v", at, err)
					}
				}
				if ended {
					break
				}
			}
			t.Logf("%d histories, %d without a last slot, %d words that nothing happened, %d too early", n, less, nothing, early)
		})
	}
}

// The disk of a node that has a copy of A's journal with a transaction makes a report, which is what S1 begins with.
func TestReview7bAReportOverACopyWithATransaction(t *testing.T) {
	for _, renames := range []int{0, 1} {
		m := mix7b(t, 9950, vfs.Lose)
		if !m.begin() || renames > 0 && !m.work(renames) {
			t.Fatal("dark")
		}
		m.asks("own")
		m.power[roleA].cut()
		m.net.settle()
		m.over(t)
		stream, frames := m.ofA7b()
		m.puts7b(roleC, stream, frames)
		if _, err := m.both(); err != nil {
			t.Errorf("%d transactions in the copy of %d frames at C: %v", renames, len(frames), err)
		}
	}
}

// Three takeovers in a row, each without the disk that A had, with copies of A's journal at B and C up to places of their own. What
// a client was told of under each of them is in the last history. Needs a cure of slotOf, see TestReview7bAReportOverACopyWithATransaction.
func TestReview7bTakeoversInARowWithCopies(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 23))
			m := mix7b(t, 9960+seed, vfs.LossMode(seed%2))
			m.hide = func(e *runEvidence) {
				if m.before != nil {
					e.Takeovers = oneTakeover{*m.before}
				}
			}
			for round := range 3 {
				if !m.begin() {
					t.Fatal("dark")
				}
				if round < 2 {
					m.power[roleA].at = m.power[roleA].syncs + 1 + rng.IntN(150)
				}
				m.works(rng, 6)
				m.over(t)
				stream, frames := m.ofA7b()
				b, c := rng.IntN(len(frames)+1), rng.IntN(len(frames)+1)
				m.puts7b(roleB, stream, frames[:b])
				m.puts7b(roleC, stream, frames[:c])
				both, err := m.both()
				if err != nil {
					t.Fatalf("round %d, copies %d and %d of %d: %v", round, b, c, len(frames), err)
				}
				e, err := m.evidenceOf(both)
				if err != nil {
					t.Fatalf("round %d, copies %d and %d of %d: %v", round, b, c, len(frames), err)
				}
				start, err := m.begins(roleB, e)
				if err != nil {
					t.Fatalf("round %d, copies %d and %d of %d: %v", round, b, c, len(frames), err)
				}
				if err := m.answered(start); err != nil {
					t.Fatalf("round %d, copies %d and %d of %d: %v", round, b, c, len(frames), err)
				}
				m.cut(false)
				look5cOn(m.powerWorld)
				e.Successor = m.authority
				m.before = &e
			}
		})
	}
}
