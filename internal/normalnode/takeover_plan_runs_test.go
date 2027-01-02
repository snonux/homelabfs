package normalnode

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What a plan counts and refuses under an authority with transactions (r15 slice 7d, second half).

// looksAt is the look of a plan at a node of the world, which has no round of a catch-up.
func (k *keeping) looksAt(role int, a record.NormalAuthority) planDisk {
	k.t.Helper()
	still, err := NewReplication(k.nodes[role].launch, nil)
	if err != nil {
		k.t.Fatal(err)
	}
	still.roles = k.nodes[role].r.roles
	n := &Node{repl: still, journal: k.power[role], takeover: &takeoverStart{}}
	n.catchUp.Store(&CatchUp{self: still.local, repl: still, journals: k.journalsOf(role)})
	return n.planDiskWithRoom(k.t.Context(), a, ptHash(k.t, a))
}

func workOf(looks ...planDisk) (sum uint64) {
	most := map[record.OriginStream]uint64{}
	for _, d := range looks {
		for _, w := range d.works() {
			most[w.Stream] = max(most[w.Stream], w.Bytes)
		}
	}
	for _, n := range most {
		sum += n
	}
	return sum
}

// What the plan counts before a step is no less than what comes: of B's memory in its journal, in work and in blocks, and of the
// evidence that both make. A look ends nothing.
func TestThePlanCountsWhatTransactionsBring(t *testing.T) {
	ran, held := 0, 0
	for seed := range uint64(8) {
		rng := rand.New(rand.NewPCG(seed, 31))
		m := newMix(t, 10400+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2])
		if m.power[roleA].at = 30 + rng.IntN(150); m.begin() {
			m.works(rng, 8)
		}
		m.over(t)
		lives := m.looksAt(roleB, m.old).runs // under its own lock, before anything is sealed
		stream, frames := m.ofA7b()
		last := selectionsIn(t, frames)
		if len(last) == 0 {
			continue
		}
		p := m.promise
		p.Exclusions = []record.NormalRef{refOf7c(t, frames[last[0]])}
		x := m.stepsOf(p, [2]int{len(frames), rng.IntN(len(frames) + 1)}, stream, frames)
		atB, atC := m.looksAt(roleB, m.old), m.looksAt(roleC, m.old)
		switch set := x.node[0].kept; {
		case lives.err != nil || !lives.on || lives.lost || atB.runs.err != nil || atC.runs.err != nil || atC.runs.lost:
			t.Fatalf("seed %d: %+v, %+v, %+v", seed, lives, atB.runs, atC.runs)
		case lives.kept.work < atB.runs.kept.work || atB.runs.kept.work != set.work():
			t.Fatalf("seed %d: %d live, %d sealed, and the set has %d", seed, lives.kept.work, atB.runs.kept.work, set.work())
		case atC.runs.more() != 0 || atC.runs.space() < 2*maxEvidence:
			t.Fatalf("seed %d: %+v", seed, atC.runs)
		}
		if err := errors.Join(x.toS5(), x.toM4()); err != nil {
			t.Fatal(err)
		}
		d, err := x.node[1].read(t.Context()) // C has the set as a copy
		if err != nil {
			t.Fatal(err)
		}
		var came ramBytes
		for _, j := range d.disk.Journals {
			for _, raw := range j.Frames {
				if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalPartnerKeptKind {
					came.work, came.disk = came.work+record.WorkOf(raw), came.disk+record.DiskOf(raw)
				}
			}
		}
		if came.work == 0 || came.work > atB.runs.kept.work || came.disk > atB.runs.kept.disk {
			t.Fatalf("seed %d: the plan counted %+v, and there came %+v", seed, atB.runs.kept, came)
		}
		made, _, err := x.node[1].seals.readEvidence(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := keepstore.EncodeTakeover(made)
		if err != nil {
			t.Fatal(err)
		}
		if most := workOf(atB, atC); uint64(len(raw)) > most {
			t.Fatalf("seed %d: the plan counted %d bytes, and the evidence has %d", seed, most, len(raw))
		}
		behind := m.looksAt(roleB, m.old)
		if behind.runs.kept.work != 0 || !behind.keptWhole {
			t.Fatalf("seed %d: behind S1: %+v", seed, behind.runs)
		}
		if len(x.node[0].kept.frames) == 0 && came.work > keptFixed {
			held++
		}
		m.boot(roleB) // the set outlives the launch
		if again := m.looksAt(roleB, m.old); again.runs.lost || again.runs.err != nil {
			t.Fatalf("seed %d: B was started again behind S1: %+v", seed, again.runs)
		}
		ran++
	}
	t.Logf("%d takeovers, %d with a frame in B's memory", ran, held)
	if ran < 4 || held < 2 {
		t.Error("too few")
	}
}

// Without B's memory nobody ever knows what A did itself last, and the plan says so before anything is closed.
func TestThePlanWantsTheMemoryOfB(t *testing.T) {
	m := newMix(t, 10450, vfs.Lose)
	rng := rand.New(rand.NewPCG(2, 31))
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rng, 4)
	m.over(t)
	blocks := func(what string, d planDisk, want bool) {
		t.Helper()
		var l planLines
		planFacts{authority: m.old, runs: true, disk: d}.transactionBlock(&l)
		if got := len(l) == 1 && l[0].Name == BlockTransaction && strings.Contains(l[0].Reason, "does not know what the lost node did last") && strings.Contains(l[0].Reason, "takeover-journals"); got != want || !want && len(l) > 0 {
			t.Errorf("%s: %+v, %+v", what, l, d.doubt())
		}
	}
	blocks("B lives", m.looksAt(roleB, m.old), false)
	m.boot(roleB)
	blocks("B was started again", m.looksAt(roleB, m.old), true)
	blocks("C", m.looksAt(roleC, m.old), false)

	m = newMix(t, 10451, vfs.Lose) // B lives, and lost what it kept
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rng, 4)
	m.over(t)
	m.nodes[roleB].r.roles.partners.of(m.promise.PredecessorAuthority).Phases().Lose()
	blocks("B lost its memory", m.looksAt(roleB, m.old), true)

	m = newMix(t, 10452, vfs.Lose) // B never had its roles, so it accepted nothing
	if !m.begin() {
		t.Fatal("dark")
	}
	m.over(t)
	m.nodes[roleB].r.roles.partners.kept = nil
	blocks("B never began", m.looksAt(roleB, m.old), false)
}

// What the authority began from counts at each node, and once for both.
func TestThePlanCountsWhatTheAuthorityBeganFrom(t *testing.T) {
	x := takenMix(t, 10460, vfs.Lose, 90, rand.New(rand.NewPCG(3, 5)))
	if x == nil {
		t.Fatal("nothing selected")
	}
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	made, _, err := x.node[0].seals.readEvidence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := keepstore.EncodeTakeover(made)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := keepstore.OpenTakeovers(t.Context(), disk, "takeovers", keepstore.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	next := made.Successor
	var looks [2]planDisk
	for i, role := range []int{roleB, roleC} {
		x.nodes[role].r.roles.cfg.runs.takeovers = store
		if i == 0 {
			if d := x.looksAt(role, next); d.runs.began != 0 || d.runs.err != nil {
				t.Fatalf("nothing is kept: %+v", d.runs)
			}
			if err := store.Keep(t.Context(), made); err != nil {
				t.Fatal(err)
			}
		}
		if looks[i] = x.looksAt(role, next); looks[i].runs.began != int64(len(raw)) {
			t.Fatalf("%d bytes are kept: %+v", len(raw), looks[i].runs)
		}
	}
	if one, both := workOf(looks[0]), workOf(looks[:]...); one < uint64(len(raw)) || both >= one+uint64(len(raw)) {
		t.Fatalf("%d at one, %d at both, %d kept", one, both, len(raw))
	}
	x.nodes[roleB].r.roles.cfg.runs.takeovers = oneTakeover{made}
	if d := x.looksAt(roleB, next); d.runs.err == nil {
		t.Fatal("a store that does not say its size")
	}
	d := looks[0]
	if d.work = record.MaxReportWork - d.runs.more(); d.reports() != nil {
		t.Fatal(d.reports())
	}
	if d.work++; d.reports() == nil {
		t.Fatal("more than an evidence takes")
	}
}

// Everything that no successor could be made of has its line.
func TestPlanBlocksOfTransactions(t *testing.T) {
	with := func(does func(*planFacts)) func(*planFacts) {
		return func(f *planFacts) {
			f.authority.ManifestSHA256, f.runs, f.disk.runs.on = record.RunsManifest(), true, true
			f.disk.authority = f.authority
			does(f)
		}
	}
	checkPlanBlocks(t, []planBlock{
		{"a journal was trimmed", with(func(f *planFacts) {
			f.disk.streams[0].stream = originStream(f.authority, f.authority.Sequencer.Node, planID(50))
			f.disk.streams[0].first = 2
		}), []string{BlockTransaction}},
		{"it was trimmed further than the agreed start", with(func(f *planFacts) {
			s := &f.disk.streams[0]
			s.stream, s.first = originStream(f.authority, f.authority.Sequencer.Node, planID(50)), 9
			f.disk.start = []record.SourceCut{{Stream: s.stream, Through: 7}}
		}), []string{BlockTransaction}},
		{"the frame where the agreed start ends is not here", with(func(f *planFacts) {
			s := &f.disk.streams[0]
			s.stream, s.end = originStream(f.authority, f.authority.Sequencer.Node, planID(50)), 6
			at := record.AgreedStart{Serial: 1, Digest: record.Hash{1}}
			f.disk.runs.starts, f.disk.runs.other = &record.FactsStarts{Agreed: &at}, &record.FactsStarts{Kept: []record.AgreedStart{at}}
			cuts := []record.SourceCut{{Stream: s.stream, Through: 7, Last: &record.NormalRef{Sequence: 7}}}
			if f.disk.reachesCuts(t.Context(), cuts) == nil { // so startsOf leaves it out
				f.disk.runs.starts.Kept = f.disk.runs.other.Kept
			}
		}), []string{BlockTransaction}},
		{"B's memory is lost", with(func(f *planFacts) { f.disk.runs.lost = true }), []string{BlockTransaction}},
		{"something is not known", with(func(f *planFacts) { f.disk.runs.err = errors.New("x") }), []string{BlockDiscovery}},
		{"more than one evidence", with(func(f *planFacts) { f.disk.runs.kept.work = record.MaxReportWork/2 + 1 }), []string{BlockReport}},
		{"no room for the evidence", with(func(f *planFacts) {
			f.disk.spaces = []spaceAt{{place: record.PlaceControl, free: 2 * maxEvidence}}
		}), []string{takeover.BlockRoom}},
	})
	f := planGood(t)
	with(func(f *planFacts) {
		f.disk.transaction = "frame 3"
		f.disk.spaces = []spaceAt{{place: record.PlaceControl, free: 3 * maxEvidence}}
	})(&f)
	if p := f.plan(time.Unix(0, 0)); len(p.Blocks) != 0 || !slices.Contains(planNames(p.NotKnown), UnknownTransactionsOfA) {
		t.Fatalf("a volume with transactions: %+v", p)
	}
	s := &f.disk.streams[0]
	s.stream, s.first, s.end = originStream(f.authority, f.authority.Sequencer.Node, planID(50)), 7, 7
	f.disk.start = []record.SourceCut{{Stream: s.stream, Through: 7, Last: &record.NormalRef{Sequence: 7}}}
	if p := f.plan(time.Unix(0, 0)); len(p.Blocks) != 0 {
		t.Fatalf("trimmed below the agreed start: %+v", p)
	}
	if err := f.disk.reachesCuts(t.Context(), f.disk.start); err != nil {
		t.Fatalf("the frame at the cut is there: %v", err)
	}
	for name, edit := range map[string]func(*planStream){"it ends before": func(s *planStream) { s.end = 6 }, "it begins behind": func(s *planStream) { s.first, s.end = 8, 9 }, "another journal": func(s *planStream) { s.stream.Journal = planID(51) }} {
		had := *s
		edit(s)
		if f.disk.reachesCuts(t.Context(), f.disk.start) == nil {
			t.Errorf("%s, and the start counts", name)
		}
		*s = had
	}
}
