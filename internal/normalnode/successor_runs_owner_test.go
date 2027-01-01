package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A new partner beside an A that lives, under an authority with transactions (task n15; docs/spec/Takeover/23-a-new-partner.md, "With
// transactions"): S1 to V1 at A and C, and never with the disk of B.

// staying is a mix in which B is the one that is lost, with what its clients were told of.
type staying struct {
	*pairMix
	ofB     map[record.UUID]bool
	reached atomic.Bool // the message of cutB
}

func newStaying(t *testing.T, seed uint64) *staying {
	t.Helper()
	m := &staying{pairMix: newMix(t, seed, vfs.Lose), ofB: map[record.UUID]bool{}}
	m.stays, m.watched = true, roleB
	return m
}

// cutB ends B at the message number at between it and anybody else, before that arrives.
func (m *staying) cutB(at int) {
	seen, mu, p, b := 0, sync.Mutex{}, m.power[roleB], m.nodes[roleB].launch.Node
	m.net.lose.set(func(f transport.Frame) bool {
		if f.Source != b && f.Destination != b {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if seen++; seen == at {
			p.cut()
			m.reached.Store(true)
		}
		return seen >= at
	})
}

// worksOn is pairMix.works with writes of B's clients. Behind the end of B one more of each kind is asked for, as its end is not known at once.
func (m *staying) worksOn(rng *rand.Rand, n int) {
	var own []ownAsk
	renames, round, over := 0, len(m.lineage), 0
	for _, q := range m.asked {
		renames = max(renames, q.step+1)
	}
	for i := 0; i < n && over < 3; i++ {
		kind := rng.IntN(4)
		if m.dark() {
			over++
			kind = 1 + rng.IntN(3)
		}
		if kind == 0 && renames == len(script) {
			kind = 1 + rng.IntN(3)
		}
		switch kind {
		case 0:
			renames++
			m.work(renames)
		case 1:
			own = append(own, m.asks(fmt.Sprintf("own%d-%d", round, i)))
		case 2:
			if !m.dark() {
				m.ofB[m.asksOf(roleB, fmt.Sprintf("ofb%d-%d", round, i))] = false
			}
		default:
			m.ofC[m.asksOfC(fmt.Sprintf("ofc%d-%d", round, i))] = false
		}
	}
	m.power[roleB].cut()
	m.net.settle()
	for _, w := range own {
		s := w.status()
		m.own[w.operation] = s.State == origin.Replied && !s.NoEffect && s.Denied == nil
	}
	for role, asked := range map[int]map[record.UUID]bool{roleB: m.ofB, roleC: m.ofC} {
		for op, told := range asked {
			_, now := m.toldAt(role, op)
			asked[op] = told || now
		}
	}
}

// answers is pairMix.answered, also for the clients of B.
func (m *staying) answers(h *runStart) error {
	for op, told := range m.ofB {
		n := 0
		for _, w := range h.history.OthersWrites() {
			if w.Operation == op && w.Commit {
				n++
			}
		}
		if told && n != 1 {
			return fmt.Errorf("a write that a client of B was told of is there %d times", n)
		}
	}
	return m.answered(h)
}

// journalOf are the frames of role's own journal under the authority that ends, in their order. A power cut of B comes first.
func (m *staying) journalOf(role int) (stream record.OriginStream, out [][]byte) {
	m.t.Helper()
	disk := m.disks[role]
	if role == roleB {
		disk.Crash()
	}
	streams, err := EarlierStreams(m.t.Context(), segment.ReadOnly(disk), m.old, m.nodes[role].launch.Node, record.UUID{})
	if err != nil || len(streams) > 1 {
		m.t.Fatalf("%d journals of node %d: %v", len(streams), role, err)
	}
	if len(streams) == 0 {
		return stream, nil
	}
	for raw := range filesOfNode(m.powerWorld, role) {
		if refOf7c(m.t, []byte(raw)).Stream == streams[0] {
			out = append(out, []byte(raw))
		}
	}
	slices.SortFunc(out, func(x, y []byte) int { return int(refOf7c(m.t, x).Sequence) - int(refOf7c(m.t, y).Sequence) })
	return streams[0], out
}

// attempt is the pair A and C before S1. C has random copies of both journals, and A one of B's that goes at least as far as the choices that it
// selected, which is what it makes sure of before its promise (fillsPartner). Nil: A selected nothing.
func (m *staying) attempt(rng *rand.Rand, short bool) *choosingRuns {
	m.t.Helper()
	m.over(m.t)
	ofA, frames := m.journalOf(roleA)
	at := selectionsIn(m.t, frames)
	if len(at) == 0 {
		return nil
	}
	ofB, others := m.journalOf(roleB)
	need := 0 // of B's frames, for what A selected
	for _, i := range at {
		rec, err := record.DecodeNormal(frames[i])
		if err != nil {
			m.t.Fatal(err)
		}
		choice := rec.Payload.(record.SlotSelection).Choice
		for n, raw := range others {
			if refOf7c(m.t, raw) == choice {
				need = max(need, n+1)
			}
		}
	}
	if short && need == 0 {
		return nil
	}
	m.promise.Exclusions = []record.NormalRef{refOf7c(m.t, frames[at[len(at)-1]])}
	m.puts7b(roleC, ofA, frames[:rng.IntN(len(frames)+1)])
	if len(others) > 0 {
		atA, atC := need+rng.IntN(len(others)-need+1), rng.IntN(len(others)+1)
		if short {
			atA, atC = need-1, rng.IntN(need)
		}
		m.puts7b(roleA, ofB, others[:atA])
		m.puts7b(roleC, ofB, others[:atC])
	}
	return m.asks7c()
}

// replaced makes C the second node of the world and B the last. A stays the first, in its launch and with its memory.
func (m *pairMix) replaced() {
	m.net.lose.set(nil)
	m.watched = roleA
	swap(&m.nodes)
	swap(&m.power)
	swap(&m.disks)
	swap(&m.configs)
	swap(&m.launches)
	swap(&m.net.carriers)
}

func swap[T any](x *[roles]T) { x[1], x[2] = x[2], x[1] }

// Whatever message B ends at, A and C choose the same, and A serves on with C in the process that it has: each answer that a client had comes
// again, each write that it was told of is there once, and transactions and ordinary writes go on.
func TestAnOwnerWithTransactionsGetsANewPartner(t *testing.T) {
	step := 29
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		step = 1
	}
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng, ran, early, reserved, holds := rand.New(rand.NewPCG(seed, 51)), 0, 0, 0, 0
			for at := 7 + int(seed)*5; ; at += step {
				m := newStaying(t, 9860+seed)
				m.cutB(at)
				if m.begin() {
					m.worksOn(rng, 8)
				}
				x := m.attempt(rng, false)
				if x == nil {
					early++
					continue
				}
				if err := x.toS5(); err != nil {
					t.Fatalf("message %d: %v", at, err)
				}
				if !x.way.basis.GaveUpPartner(m.old) || x.way.basis.Own != selection.OwnUnknown {
					t.Fatalf("message %d: S4 rests on %+v", at, x.way.basis)
				}
				if err := x.toM4(); err != nil {
					t.Fatalf("message %d: %v", at, err)
				}
				asks, err := x.toI3()
				if err != nil {
					t.Fatalf("message %d: %v", at, err)
				}
				e, err := x.node[0].seals.evidenceOf(t.Context(), x.q.Agreed.Ledger)
				if err != nil || len(e.LostPartners) != 1 || len(e.Lost) != 0 {
					t.Fatalf("message %d: %d and %d: %v", at, len(e.LostPartners), len(e.Lost), err)
				}
				start, err := m.begins(roleA, e)
				if err != nil {
					t.Fatalf("message %d: %v", at, err)
				}
				if err := m.answers(start); err != nil {
					t.Fatalf("message %d: %v", at, err)
				}
				old := m.closure()
				if _, _, ok := old.runs.service.Reserved(); ok {
					reserved++
				}
				if _, ok := old.machine.Holder(); ok {
					holds++
				}
				if _, err := x.serves(asks); err != nil {
					t.Fatalf("message %d: %v", at, err)
				}
				if m.closure() == old || !m.work(3) {
					t.Fatalf("message %d: A does not go on", at)
				}
				m.after(3)
				w := m.asks("behind")
				if s := w.status(); s.State != origin.Replied || s.NoEffect || s.Denied != nil || !m.shows("behind") {
					t.Fatalf("message %d: an ordinary write behind it: %+v, %v", at, s, w.err)
				}
				op := m.asksOf(roleB, "of the partner")
				if s, effect := m.toldAt(roleB, op); !effect || !m.shows("of the partner") {
					t.Fatalf("message %d: a write of the new partner: %+v, carriers %v, %v", at, s, m.net.carriers[roleA].LastError(), m.net.carriers[roleB].LastError())
				}
				if ran++; !m.reached.Load() {
					break
				}
			}
			t.Logf("%d new partners, %d cuts before the first slot; %d with a transaction that had the view, %d with an open slot", ran, early, reserved, holds)
			if ran < 2 {
				t.Errorf("only %d", ran)
			}
		})
	}
}

// A selected a write of B's, and no disk that is left has its choice: a client was told of it, so the attempt waits and nobody decides it away.
func TestASelectedChoiceOfALostPartnerIsMissed(t *testing.T) {
	ran := 0
	for seed := range uint64(12) {
		rng := rand.New(rand.NewPCG(seed, 52))
		m := newStaying(t, 9880+seed)
		if !m.begin() {
			t.Fatal("dark")
		}
		m.worksOn(rng, 8)
		x := m.attempt(rng, true)
		if x == nil {
			continue
		}
		if err := x.toS5(); err != nil {
			t.Fatal(err)
		}
		_, err := x.says(record.ReportSelect, 0)
		if err == nil || !strings.Contains(err.Error(), "that no journal and no copy has") {
			t.Fatalf("seed %d: %v", seed, err)
		}
		ran++
	}
	if ran == 0 {
		t.Error("no write of B was selected")
	}
}

// The evidence without one of the things that it stands on is refused by name.
func TestAStayingOwnerNeedsItsEvidence(t *testing.T) {
	m := newStaying(t, 9895)
	if !m.begin() {
		t.Fatal("dark")
	}
	rng := rand.New(rand.NewPCG(3, 53))
	m.worksOn(rng, 10)
	x := m.attempt(rng, false)
	if x == nil {
		t.Fatal("A selected nothing")
	}
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	e, err := x.node[0].seals.evidenceOf(t.Context(), x.q.Agreed.Ledger)
	if err != nil {
		t.Fatal(err)
	}
	base, err := e.Evidence(nil)
	if err != nil {
		t.Fatal(err)
	}
	base.OwnWrites, base.OthersWrites = true, true
	if _, err := origintxn.Recover(base); err != nil {
		t.Fatal(err)
	}
	a, b, c, hash := m.old.Sequencer, m.old.OwnerPartner, m.nodes[roleC].launch.Node, e.LostPartners[0]
	_, ofB := m.journalOf(roleB)
	if len(ofB) == 0 {
		t.Fatal("B has no journal")
	}
	without := func(in *origintxn.RecoverInput, n record.UUID) {
		in.Witnesses = slices.DeleteFunc(in.Witnesses, func(w origintxn.Witness) bool { return w.Disk.Node == n })
	}
	for name, x := range map[string]struct {
		change func(*origintxn.RecoverInput)
		want   error
	}{
		"B's journal is there": {func(in *origintxn.RecoverInput) {
			in.Journals = append(in.Journals, origintxn.Journal{Node: b.Node, Frames: ofB[:1]})
		}, origintxn.ErrContradiction},
		"B's disk is there": {func(in *origintxn.RecoverInput) {
			in.Witnesses = append(in.Witnesses, origintxn.Witness{Authority: hash, Disk: selection.Disk{Node: b.Node}})
		}, origintxn.ErrContradiction},
		"no word of B's journal":    {func(in *origintxn.RecoverInput) { in.Equivalents = nil }, origintxn.ErrWaiting},
		"B may live":                {func(in *origintxn.RecoverInput) { in.Gone = nil }, origintxn.ErrWaiting},
		"no disk of A":              {func(in *origintxn.RecoverInput) { without(in, a.Node) }, origintxn.ErrWaiting},
		"no disk of C":              {func(in *origintxn.RecoverInput) { without(in, c) }, origintxn.ErrWaiting},
		"not said to be lost":       {func(in *origintxn.RecoverInput) { in.LostPartners = nil }, origintxn.ErrWaiting},
		"A is said to be lost":      {func(in *origintxn.RecoverInput) { in.Lost, in.LostPartners = in.LostPartners, nil }, origintxn.ErrWaiting},
		"both are said to be lost":  {func(in *origintxn.RecoverInput) { in.Lost = in.LostPartners }, origintxn.ErrContradiction},
		"another authority":         {func(in *origintxn.RecoverInput) { in.LostPartners = append(in.LostPartners, record.Hash{1}) }, origintxn.ErrContradiction},
		"a grant that A's disk has": {func(in *origintxn.RecoverInput) { withoutLastGrant(t, in, a) }, origintxn.ErrWaiting},
	} {
		in := base
		in.Journals, in.Equivalents, in.Witnesses, in.Gone, in.LostPartners = slices.Clone(in.Journals), slices.Clone(in.Equivalents), slices.Clone(in.Witnesses), slices.Clone(in.Gone), slices.Clone(in.LostPartners)
		x.change(&in)
		if _, err := origintxn.Recover(in); !errors.Is(err, x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	back := base // B's node came back, and has a journal of a later authority alone
	back.Journals = append(slices.Clone(base.Journals), origintxn.Journal{Node: b.Node})
	if _, err := origintxn.Recover(back); err != nil {
		t.Error(err)
	}
}

// withoutLastGrant takes the last grant out of A's journal, as a journal that lost a frame has it.
func withoutLastGrant(t *testing.T, in *origintxn.RecoverInput, a record.Launch) {
	t.Helper()
	i := slices.IndexFunc(in.Journals, func(j origintxn.Journal) bool { return j.Node == a.Node })
	frames := in.Journals[i].Frames
	for n := len(frames) - 1; n >= 0; n-- {
		if kind := refOf7c(t, frames[n]).Kind; kind == record.NormalGrantKind || kind >= record.TxnSessionKind && kind <= record.TxnResultKind {
			in.Journals[i].Frames = slices.Delete(slices.Clone(frames), n, n+1)
			return
		}
	}
	t.Fatal("A has no grant")
}

// Takeovers behind each other, in which A stays and B is lost, or A is. Each begins from the evidence of the one before, which has both kinds.
func TestTakeoversBehindAnOwnerThatStayed(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			m, rng := newStaying(t, 9900+seed), rand.New(rand.NewPCG(seed, 54))
			m.hide = func(e *runEvidence) {
				if m.before != nil {
					e.Takeovers = oneTakeover{*m.before}
				}
			}
			for round := range 4 {
				if m.stays = (round+int(seed))%3 != 1; m.stays {
					m.watched = roleB
				} else {
					m.watched = roleA
				}
				if !m.begin() {
					t.Fatalf("round %d: dark", round)
				}
				var x *choosingRuns
				if m.stays {
					m.worksOn(rng, 6)
					x = m.attempt(rng, false)
				} else {
					m.works(rng, 6)
					m.over(t)
					stream, frames := m.ofA7b()
					last := selectionsIn(t, frames)
					m.promise.Exclusions = []record.NormalRef{refOf7c(t, frames[last[len(last)-1]])}
					x = m.asks7c()
					m.puts7b(roleB, stream, frames)
				}
				if x == nil {
					t.Fatalf("round %d: A selected nothing", round)
				}
				for _, r := range x.node {
					if m.before != nil {
						r.roles.cfg.runs.takeovers = oneTakeover{*m.before}
					}
				}
				if err := errors.Join(x.toS5(), x.toM4()); err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				e, err := x.node[1].seals.evidenceOf(t.Context(), x.q.Agreed.Ledger)
				if err != nil || len(e.Predecessors) != round+1 || len(e.Lost)+len(e.LostPartners) != round+1 {
					t.Fatalf("round %d: %d authorities, %d and %d: %v", round, len(e.Predecessors), len(e.Lost), len(e.LostPartners), err)
				}
				start, err := m.begins(roleC, e)
				if err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				if err := m.answers(start); err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				m.net.lose.set(nil)
				m.cut(true)
				look5cOn(m.powerWorld)
				m.authority.ManifestSHA256 = record.RunsManifest()
				e.Successor = m.authority
				m.before = &e
			}
		})
	}
}

// over is a whole change, from S5 to V1 at A and C.
func (m *staying) stepsOver(x *choosingRuns) {
	m.t.Helper()
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		m.t.Fatal(err)
	}
	asks, err := x.toI3()
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := x.serves(asks); err != nil {
		m.t.Fatal(err)
	}
}

// An A that stayed in its process can stay once more: nothing of the view that it gave up stands in the way of the next plan.
func TestAnOwnerWithTransactionsCanStayAgain(t *testing.T) {
	m, rng := newStaying(t, 9860), rand.New(rand.NewPCG(3, 53))
	if !m.begin() {
		t.Fatal("dark")
	}
	m.worksOn(rng, 10)
	x := m.attempt(rng, false)
	roles := m.nodes[roleA].r.roles
	roles.cfg.runs.takeovers = oneTakeover{}
	n := &Node{client: &Client{}, repl: m.nodes[roleA].r}
	old := m.closure().hash
	m.stepsOver(x)
	if !m.work(3) {
		t.Fatal("does not go on")
	}
	if !roles.gone[old] {
		t.Fatal("the view of before published nothing, so this shows nothing")
	}
	if err := n.lacksForRuns(); err != nil {
		t.Fatal(err)
	}
	m.nodes[roleA].r.roles.inherited.Store(nil) // without the word of a takeover that view stands in the way
	if err := n.lacksForRuns(); !errors.Is(err, errGone) {
		t.Fatal(err)
	}
}

// inARun is an attempt beside an A that has given a run something, and the view reserved for it.
func inARun(t *testing.T) (*staying, *choosingRuns) {
	t.Helper()
	for seed := range uint64(12) {
		for at := 9; at < 140; at += 11 {
			m, rng := newStaying(t, 9860+seed), rand.New(rand.NewPCG(seed, 53))
			m.cutB(at)
			if m.begin() {
				m.worksOn(rng, 8)
			}
			if x := m.attempt(rng, false); x != nil {
				if _, _, ok := m.closure().runs.service.Reserved(); ok && m.nodes[roleA].r.roles.cfg.room.run.Load() > 0 {
					return m, x
				}
			}
		}
	}
	t.Fatal("no run has the view")
	return nil, nil
}

// What a run held of the room on A's disk goes with it, also if the successor has nothing to finish.
func TestTheRoomOfARunGoesWithItsAuthority(t *testing.T) {
	m, _ := inARun(t)
	room := m.nodes[roleA].r.roles.cfg.room
	held := room.run.Load()
	m.nodes[roleA].r.roles.resetFor(record.Hash{}, &succession{hash: record.Hash{1}, before: []record.Hash{m.closure().hash}, runs: &inheritedRuns{start: &runStart{}}})
	if left := room.run.Load(); left != 0 {
		t.Fatalf("%d bytes are held, and %d were", left, held)
	}
}

// Somebody reads at A as the successor begins there. That passes, and nobody is told to start A again, which would end the change for good.
func TestAReaderAtAnOwnerThatStays(t *testing.T) {
	m, x := inARun(t)
	old := m.closure()
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	asks, err := x.toI3()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := old.view.PinVersion(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := m.nodes[roleA].r
	_, err = x.serves(asks)
	var wait *restartWait
	if !errors.Is(err, errHeld) || errors.As(err, &wait) || !strings.Contains(err.Error(), "This passes") || r.RestartWait() != nil {
		t.Fatalf("%v; %v", err, r.RestartWait())
	}
	reader.Release()
	for _, role := range []int{roleA, roleB} {
		if err := m.nodes[role].r.Install(m.authority); err != nil {
			t.Fatalf("the next try at %d: %v", role, err)
		}
	}
	m.net.open(roleA, roleB)
	if !m.work(3) {
		t.Fatal("does not go on")
	}
}
