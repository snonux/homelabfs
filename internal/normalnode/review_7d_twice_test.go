package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Two takeovers in a row. The first sequencer comes back, only keeps copies, and has the evidence of the first takeover, as 7e brings it.
// Then the second one loses its power at any sync, and the pair is the old partner and the node that came back. Each answer that a client
// ever had comes again, and each write that it was told of is there once.
func TestReview7dTheNextTakeoverBehindV1(t *testing.T) {
	ran, cut := 0, 0
	for seed := range uint64(6) {
		rng := rand.New(rand.NewPCG(seed, 77))
		x := takenMix(t, 10100+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2], 40+rng.IntN(120), rng)
		if x == nil {
			continue
		}
		if err := errors.Join(x.toS5(), x.toM4()); err != nil {
			t.Fatal(err)
		}
		asks, err := x.toI3()
		if err != nil {
			t.Fatal(err)
		}
		first, _, err := x.node[0].seals.readEvidence(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := x.serves(asks); err != nil {
			t.Fatal(err)
		}
		m := x.pairMix
		hash := ptHash(t, m.authority)
		if asks[0].Hash != hash {
			t.Fatal("another authority")
		}
		m.boot(roleC) // the first sequencer
		back := m.nodes[roleC].r
		back.copies.Store(&hash)
		if err := back.Install(m.authority); err != nil {
			t.Fatal(err)
		}
		for _, role := range []int{roleB, roleC} {
			m.nodes[role].r.roles.cfg.runs.takeovers = oneTakeover{first}
		}
		m.power[roleA].at = m.power[roleA].syncs + rng.IntN(150)
		told := map[string]record.UUID{}
		var own []ownAsk
		if m.work(1 + rng.IntN(3)) {
			for i := range 3 {
				if !m.dark() {
					own = append(own, m.asks(fmt.Sprintf("second%d", i)))
				}
				if !m.dark() {
					name := fmt.Sprintf("partner%d", i)
					told[name] = m.asksOf(roleB, name)
				}
			}
		} else {
			cut++
		}
		m.power[roleA].cut()
		m.net.settle()
		var must []string
		for i, w := range own {
			if s := w.status(); s.State == origin.Replied && !s.NoEffect && s.Denied == nil {
				must = append(must, fmt.Sprintf("second%d", i))
			}
		}
		for name, op := range told {
			if _, effect := m.toldAt(roleB, op); effect {
				must = append(must, name)
			}
		}
		m.over(t)
		m.before = &first
		if _, err := m.journalsOf(roleC).Journal(t.Context(), originStream(m.old, m.nodes[roleC].launch.Node, back.roles.cfg.Journal)); err != nil { // as catch-up has it
			t.Fatal(err)
		}
		stream, frames := m.ofA7b()
		last := selectionsIn(t, frames)
		if len(last) == 0 {
			continue // the first write of the successor is what 7e needs here
		}
		n := last[rng.IntN(len(last))]
		p := m.promise
		p.Exclusions = []record.NormalRef{refOf7c(t, frames[n])}
		again := m.stepsOf(p, [2]int{n + 1 + rng.IntN(len(frames)-n), rng.IntN(len(frames) + 1)}, stream, frames)
		if err := again.toS5(); !errors.Is(err, resolved.ErrSuccessor) { // it is made for one takeover, and gives each the same configuration
			t.Fatalf("seed %d: %v", seed, err)
		}
		digest, err := again.way.agrees(again.stands[0], again.stands[1])
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		next, err := resolved.Successor(m.old, m.promise, id(223), [2]record.Launch{again.node[0].self, again.node[1].self}, []record.Hash{{8}})
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		again.q = record.ReportChoice{Survey: digest, Successor: next}
		if err := again.toM4(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if asks, err = again.toI3(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		second, _, err := again.node[1].seals.readEvidence(t.Context())
		if err != nil || len(second.Predecessors) != 2 {
			t.Fatal(len(second.Predecessors), err)
		}
		if err := (oneLine7d{first}).takes(second); err != nil {
			t.Fatalf("seed %d: the store does not take the second one behind the first: %v", seed, err)
		}
		if _, err := again.serves(asks); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if !m.work(3) {
			t.Fatal("dark")
		}
		m.after(3)
		for _, name := range must {
			if !m.shows(name) {
				t.Fatalf("seed %d: %s was told and is lost", seed, name)
			}
		}
		if w := m.asks("third"); w.status().State != origin.Replied || !m.shows("third") {
			t.Fatalf("seed %d: %v", seed, w.err)
		}
		ran++
	}
	t.Logf("%d pairs of takeovers, %d with the end inside a transaction", ran, cut)
	if ran < 3 {
		t.Error("too few")
	}
}

type oneLine7d struct{ first origintxn.Takeover }

func (o oneLine7d) takes(t origintxn.Takeover) error {
	a, of, err := o.first.Lineage()
	if err != nil {
		return err
	}
	b, _, err := t.Lineage()
	if err != nil || len(b) != len(a)+1 || b[len(a)] != of {
		return fmt.Errorf("lines %x and %x: %w", a, b, err)
	}
	return nil
}
