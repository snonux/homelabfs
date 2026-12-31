package normalnode

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A takeover of an authority whose nodes trimmed below their agreed starts (r15 slice 7b, second half).

// startedMix is a mix whose nodes agreed on starts, each on a last one of its own. The nodes of starts are those of the world: A, B, C.
type startedMix struct {
	*pairMix
	s      *begunWorld
	agreed [2]madeStart // the last one that B, and that C, noted
	full   *runStart    // what all three disks give before any trim
}

func (m madeStart) later(x madeStart) madeStart {
	if x.Serial > m.Serial {
		return x
	}
	return m
}

// newStarted runs an authority up to its end. known is how many of the two starts B, and how many C, noted, and behind
// how many writes come after them. With cuts A's power goes somewhere in what comes behind them.
func newStarted(t *testing.T, seed uint64, known [2]int, behind int, cuts bool, rng *rand.Rand) *startedMix {
	t.Helper()
	m := &pairMix{keeping: &keeping{powerWorld: newPowerWorldWith(t, seed, vfs.Lose, shortInstances)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
	look5cOn(m.powerWorld)
	m.authority.ManifestSHA256 = record.RunsManifest()
	if !m.begin() {
		t.Fatal("dark")
	}
	x := &startedMix{pairMix: m, s: &begunWorld{powerWorld: m.powerWorld}}
	x.s.d = newTakeoverDisks(m.powerWorld)
	x.s.p = x.s.provers(x.s.d)
	for _, p := range x.s.p {
		p.frames = x.s.ofRunning
	}
	x.starts(known, func(name string) { x.s.turn(name) })
	if cuts {
		m.power[roleA].at = m.power[roleA].syncs + 1 + rng.IntN(60)
	}
	m.works(rng, behind)
	m.over(t)
	return x
}

// starts makes two of them, with writes before each.
func (x *startedMix) starts(known [2]int, turn func(name string)) {
	x.t.Helper()
	x.agreed = [2]madeStart{}
	for n := range 2 {
		turn(fmt.Sprintf("before %d", n))
		done := x.s.done
		x.s.done = 3 // this one without a transaction: some stay for later
		turn(fmt.Sprintf("before %d again", n))
		x.s.done = done
		made := x.s.start()
		for i, role := range []int{roleB, roleC} {
			if known[i] > n {
				x.agreed[i] = made
				x.s.agree(made, role)
			}
		}
	}
	if at := x.agreed[0]; at.Serial > 0 { // as B does behind its note
		kept, ok, err := x.s.p[roleB].starts.Kept(at.Digest)
		if err != nil || !ok {
			x.t.Fatal(ok, err)
		}
		if mine, err := x.nodes[roleB].r.partnerForget(ptHash(x.t, x.authority), kept); !mine || err != nil {
			x.t.Fatal(mine, err)
		}
	}
}

// stands gives B and C their copies, one of them maybe without the last frames of A, and lets each trim below the start that it noted.
func (x *startedMix) stands(rng *rand.Rand) *choosingRuns {
	x.t.Helper()
	stream, frames := x.ofA7b()
	last := selectionsIn(x.t, frames)
	if len(last) == 0 {
		x.t.Fatal("A selected nothing")
	}
	x.promise.Exclusions = []record.NormalRef{refOf7c(x.t, frames[last[rng.IntN(len(last))]])} // it can lie below a start
	streams := [roles]record.OriginStream{roleA: stream}
	for _, role := range []int{roleB, roleC} {
		streams[role] = originStream(x.old, x.nodes[role].launch.Node, x.nodes[role].r.roles.cfg.Journal)
		if _, err := x.journalsOf(role).Journal(x.t.Context(), streams[role]); err != nil {
			x.t.Fatal(err)
		}
	}
	for _, at := range [][2]int{{roleB, roleA}, {roleC, roleA}, {roleB, roleC}, {roleC, roleB}} {
		x.s.copied(at[0], streams[at[1]], at[1])
	}
	if x.before == nil && x.power[roleA].at == 0 {
		x.full = x.ofAll()
	}
	x.shortens(rng.IntN(2), stream, rng.IntN(4))
	pair := []int{0, 1}
	slices.SortStableFunc(pair, func(i, j int) int { return cmp.Compare(x.agreed[i].Serial, x.agreed[j].Serial) }) // a trim reads the journal of its own node
	gone := uint64(0)
	for _, i := range pair {
		if at := x.agreed[i]; at.Serial > 0 {
			role := []int{roleB, roleC}[i]
			for _, c := range x.s.loaded(at).Checkpoint.Manifest.Sources {
				of := slices.Index(streams[:], c.Stream)
				if of < 0 {
					x.t.Fatalf("a journal of nobody: %v", c.Stream)
				}
				dirs := map[string]*vfs.Simulator{copyDirectory(c.Stream): x.disks[role]}
				if of == role {
					dirs = map[string]*vfs.Simulator{segment.OriginDirectory(c.Stream): x.disks[role]}
				}
				gone += x.s.trimmedIn(dirs, of, c.Stream, c.Through, false)
			}
		}
	}
	if gone == 0 && x.agreed != [2]madeStart{} {
		x.t.Fatal("nothing was trimmed")
	}
	for _, role := range []int{roleB, roleC} { // a new process, whose store of starts goes on
		c := &x.nodes[role].r.roles.cfg
		c.Journals = NewSharedJournals(x.power[role], x.journalsOf(role).limits)
		c.runs.starts = &startsConfig{store: x.s.p[role].starts, takeovers: x.s.d}
	}
	return x.asks7c()
}

// ofAll is the recovery from all three disks before any trim, without a start and without what B had in memory, some of which it forgot.
func (x *startedMix) ofAll() *runStart {
	x.t.Helper()
	x.ended = append(x.ended, x.old.Sequencer, x.b)
	e, err := x.evidence(x.t.Context(), x.next())
	if err != nil {
		x.t.Fatal(err)
	}
	e.Takeovers, e.Starts, e.Keep = nil, nil, func(context.Context, []origintxn.Equivalent) error { return nil }
	s := x.nodes[roleB].r.roles
	full, err := s.recoverRuns(x.t.Context(), x.journalsOf(roleB).limits, x.next(), e)
	if err != nil {
		x.t.Fatal(err)
	}
	return full
}

// shortens takes the last n frames from the copy of A's journal at one of the two, as far as no seal is over them.
func (x *startedMix) shortens(i int, stream record.OriginStream, n int) {
	x.t.Helper()
	ctx, disk, dir := x.t.Context(), x.disks[[]int{roleB, roleC}[i]], copyDirectory(stream)
	src, err := segment.OpenRollingOriginSource(ctx, x.disks[roleA], stream, segment.OriginLimits{})
	if err != nil {
		x.t.Fatal(err)
	}
	least := uint64(0)
	for _, in := range src.Instances() {
		if in.Sealed {
			least = in.Last
		}
	}
	for _, at := range x.agreed {
		if at.Serial > 0 {
			least = max(least, x.s.loaded(at).At(stream).Sequence)
		}
	}
	for at := lastOf(src); n > 0 && at > least; at, n = at-1, n-1 {
		if err := disk.Unlink(ctx, fmt.Sprintf("%s/s%020d.hfsn", dir, at)); err != nil {
			x.t.Fatal(err)
		}
	}
	if err := disk.SyncDir(ctx, dir); err != nil {
		x.t.Fatal(err)
	}
}

// B and C trimmed below agreed starts, each below its own last one, and B forgot what lies there. They take over from the later one, choose
// the history that all three disks had before any trim, and serve: each answer comes again, and each answered write is there.
func TestAPairThatTrimmedTakesOver(t *testing.T) {
	for i, c := range []struct {
		known  [2]int
		behind int
	}{{[2]int{1, 1}, 6}, {[2]int{2, 2}, 6}, {[2]int{1, 2}, 6}, {[2]int{2, 1}, 6}, {[2]int{2, 0}, 6}, {[2]int{0, 1}, 6}, {[2]int{1, 0}, 6}, {[2]int{2, 2}, 0}, {[2]int{0, 2}, 0}} {
		t.Run(fmt.Sprint(c), func(t *testing.T) {
			t.Parallel()
			seed := uint64(11200 + i) //nolint:gosec // small
			rng := rand.New(rand.NewPCG(seed, 1))
			world := newStarted(t, seed, c.known, c.behind, false, rng)
			x := world.stands(rng)
			if err := errors.Join(x.toS5(), x.toM4()); err != nil {
				t.Fatal(err)
			}
			e, _, err := x.node[0].seals.readEvidence(t.Context())
			if err != nil || e.Start != world.agreed[0].later(world.agreed[1]).Digest || e.Baseline != (record.Hash{}) {
				t.Fatalf("the evidence begins at %x, %x: %v", e.Start, e.Baseline, err)
			}
			e.Successor = x.next() // as in world.full
			start, err := x.begins(roleB, e)
			if err != nil {
				t.Fatal(err)
			}
			sameHistory(t, "behind the start", start, world.full)
			asks, err := x.toI3()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := x.serves(asks); err != nil {
				t.Fatal(err)
			}
			m := x.pairMix
			if !m.work(3) {
				t.Fatal("dark")
			}
			m.after(3)
			for _, name := range []string{"before 0", "before 0 again of A", "before 1 again"} {
				if !m.shows(name) {
					t.Errorf("%q was answered, and is lost", name)
				}
			}
			if w := m.asks("behind"); w.status().State != origin.Replied || !m.shows("behind") {
				t.Fatalf("a write behind the takeover: %v", w.err)
			}
		})
	}
}

// Two such takeovers in a row, with the power of the sequencer gone anywhere behind the starts. The second authority has agreed starts of its
// own, or none: then the evidence goes on with the start of the first one. No answered write is lost.
func TestTwoTakeoversOfTrimmedJournals(t *testing.T) {
	for i, known := range [][2][2]int{{{1, 2}, {0, 0}}, {{2, 1}, {1, 2}}, {{0, 0}, {2, 1}}, {{1, 1}, {0, 1}}, {{0, 2}, {2, 0}}, {{2, 2}, {1, 1}}} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			t.Parallel()
			seed := uint64(11300 + i) //nolint:gosec // small
			rng := rand.New(rand.NewPCG(seed, 1))
			world := newStarted(t, seed, known[0], 6, true, rng)
			x := world.stands(rng)
			if err := errors.Join(x.toS5(), x.toM4()); err != nil {
				t.Fatal(err)
			}
			first, _, err := x.node[0].seals.readEvidence(t.Context())
			if err != nil || first.Start != world.agreed[0].later(world.agreed[1]).Digest {
				t.Fatalf("the evidence begins at %x: %v", first.Start, err)
			}
			start, err := x.begins(roleC, first)
			if err != nil {
				t.Fatal(err)
			}
			if err := x.answered(start); err != nil {
				t.Fatal(err)
			}
			asks, err := x.toI3()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := x.serves(asks); err != nil {
				t.Fatal(err)
			}

			m, hash := x.pairMix, asks[0].Hash
			turn(&world.s.p)
			m.boot(roleC) // the first sequencer, which only keeps copies
			back := m.nodes[roleC].r
			back.copies.Store(&hash)
			if err := back.Install(m.authority); err != nil {
				t.Fatal(err)
			}
			for role := range roles {
				m.nodes[role].r.roles.cfg.runs.takeovers, world.s.p[role].takeovers = oneTakeover{first}, oneTakeover{first}
			}
			names := []string{}
			world.starts(known[1], func(name string) {
				name = "second, " + name
				if _, effect := m.toldAt(roleB, m.asksOf(roleB, name)); !effect {
					t.Fatal("the partner's client was not answered")
				}
				if w := m.asks(name + " of A"); w.status().State != origin.Replied {
					t.Fatal(w.err)
				}
				names = append(names, name, name+" of A")
			})
			m.power[roleA].at = m.power[roleA].syncs + 1 + rng.IntN(60)
			m.work(3)
			for i := range 3 {
				if !m.dark() {
					name := fmt.Sprintf("second %d", i)
					if w := m.asks(name); w.status().State == origin.Replied {
						names = append(names, name)
					}
				}
			}
			m.power[roleA].cut()
			m.net.settle()
			m.over(t)
			m.before = &first
			again := world.stands(rng)
			if err := again.toS5(); !errors.Is(err, resolved.ErrSuccessor) { // it gives each takeover the same configuration
				t.Fatal(err)
			}
			digest, err := again.way.agrees(again.stands[0], again.stands[1])
			if err != nil {
				t.Fatal(err)
			}
			next, err := resolved.Successor(m.old, m.promise, id(223), [2]record.Launch{again.node[0].self, again.node[1].self}, []record.Hash{{8}})
			if err != nil {
				t.Fatal(err)
			}
			again.q = record.ReportChoice{Survey: digest, Successor: next}
			if err := again.toM4(); err != nil {
				t.Fatal(err)
			}
			second, _, err := again.node[1].seals.readEvidence(t.Context())
			if err != nil || len(second.Predecessors) != 2 {
				t.Fatal(len(second.Predecessors), err)
			}
			if at := world.agreed[0].later(world.agreed[1]); at.Serial > 0 && (second.Start != at.Digest || len(second.Lost) != 1) || at.Serial == 0 && (second.Start != first.Start || len(second.Lost) != 2) {
				t.Fatalf("it begins at %x, %d sequencers without a disk", second.Start, len(second.Lost))
			}
			if asks, err = again.toI3(); err != nil {
				t.Fatal(err)
			}
			if _, err := again.serves(asks); err != nil {
				t.Fatal(err)
			}
			if !m.work(3) {
				t.Fatal("dark")
			}
			m.after(3)
			for _, name := range append(names, "before 0", "before 1 again of A") {
				if !m.shows(name) {
					t.Errorf("%q was answered, and is lost", name)
				}
			}
			if w := m.asks("third"); w.status().State != origin.Replied || !m.shows("third") {
				t.Fatal(w.err)
			}
		})
	}
}

// The base of such an authority has the start too. A node that lost its store of starts, or both stores, takes it from the file.
func TestTheBaseBringsTheStart(t *testing.T) {
	rng := rand.New(rand.NewPCG(11410, 1))
	world := newStarted(t, 11410, [2]int{1, 2}, 6, false, rng)
	x := world.stands(rng)
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	e, _, err := x.node[0].seals.readEvidence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	hash := ptHash(t, e.Successor)
	of, kept := followsWithRuns(t, e.Successor, world.b.Node)
	if err := kept.Keep(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	var file bytes.Buffer
	if err := keepstore.Give(t.Context(), &file, hash, kept, world.s.p[roleB].starts); err != nil {
		t.Fatal(err)
	}
	for _, both := range []bool{false, true} {
		n, store := of, kept
		if both {
			n, store = followsWithRuns(t, e.Successor, world.old.Sequencer.Node)
		}
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		starts, err := keepstore.OpenStarts(t.Context(), disk, "starts", keepstore.StartLimits{Images: world.s.p[roleB].first.Limits})
		if err != nil {
			t.Fatal(err)
		}
		n.repl.roles.cfg.runs.starts = &startsConfig{store: starts}
		path := n.takeover.successors.BasePath(hash)
		writeRaw(t, path, file.String()[:file.Len()-1], 0o600)
		if err := n.takesBase(t.Context(), e.Successor, hash); !errors.Is(err, ErrBaseFile) || n.repl.roles.hasBaseOf(e.Successor, hash) {
			t.Fatalf("both %v, a damaged file: %v", both, err)
		}
		writeRaw(t, path, file.String(), 0o600)
		if err := n.takesBase(t.Context(), e.Successor, hash); err != nil || !n.repl.roles.hasBaseOf(e.Successor, hash) {
			t.Fatalf("both %v: %v", both, err)
		}
		if got, ok, err := starts.Kept(e.Start); err != nil || !ok || got.Digest != world.agreed[1].Digest {
			t.Fatalf("both %v: the start is not here: %v", both, err)
		}
		if got, ok, err := store.Load(t.Context(), hash); err != nil || !ok || got.Start != e.Start {
			t.Fatalf("both %v: the evidence is not here: %v", both, err)
		}
	}
}

// Before anything is closed the plan lets a node pass whose store has the start that it trimmed for, and no other one.
func TestThePlanKnowsWhatWasTrimmed(t *testing.T) {
	rng := rand.New(rand.NewPCG(11400, 1))
	x := newStarted(t, 11400, [2]int{1, 2}, 6, false, rng)
	x.stands(rng)
	for _, role := range []int{roleB, roleC} {
		lines := func() (l planLines) {
			d := x.looksAt(role, x.old)
			if d.runs.lost = false; !d.runs.on {
				t.Fatal("a node without transactions")
			}
			planFacts{self: x.nodes[role].launch, authority: x.old, hash: ptHash(t, x.old), runs: true, disk: d}.transactionBlock(&l)
			for _, s := range d.streams {
				if s.err != nil && !onlyErrors(s.err, errOwnUnknown) && len(l) == 0 {
					t.Errorf("node %d, journal of %s: %v", role, s.stream.Origin, s.err)
				}
			}
			return l
		}
		if l := lines(); len(l) != 0 {
			t.Errorf("node %d: %+v", role, l)
		}
		cfg := x.nodes[role].r.roles.cfg.runs
		had := cfg.starts
		cfg.starts = nil
		if l := lines(); len(l) != 1 || l[0].Name != BlockTransaction {
			t.Errorf("node %d without its store of starts: %+v", role, l)
		}
		cfg.starts = had
		if err := had.store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A plan reads each start that a takeover could ask for. One that is damaged and that this node does not begin at itself is left out of what
// it says: the other node alone knows whether it is asked for. The facts for a controller have the same.
func TestThePlanSaysWhichStartsAreWhole(t *testing.T) {
	rng := rand.New(rand.NewPCG(11403, 1))
	x := newStarted(t, 11403, [2]int{2, 1}, 6, false, rng)
	x.stands(rng)
	later := x.agreed[0]
	if later.Serial <= x.agreed[1].Serial {
		t.Fatal("B does not know a later start")
	}
	disk := disk7f(t)
	store, err := keepstore.OpenStarts(t.Context(), disk, "starts", keepstore.StartLimits{Images: x.s.p[roleC].first.Limits})
	if err != nil {
		t.Fatal(err)
	}
	var shared []string
	for _, at := range []madeStart{x.agreed[1], later} {
		s, images, ok, err := x.s.p[roleC].starts.LoadDigest(t.Context(), at.Digest)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := store.Keep(t.Context(), *s, images); err != nil {
			t.Fatal(err)
		}
		if at != later {
			shared, err = namesIn(t.Context(), disk, "starts/parts")
			if err := errors.Join(err, store.Agree(t.Context(), at.Digest)); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg := x.nodes[roleC].r.roles.cfg.runs
	cfg.starts = &startsConfig{store: store, takeovers: x.s.d}
	own := record.AgreedStart{Serial: x.agreed[1].Serial, Digest: x.agreed[1].Digest}
	says := func(want ...record.AgreedStart) {
		t.Helper()
		r := x.looksAt(roleC, x.old).runs
		if r.err != nil || r.starts.Agreed == nil || *r.starts.Agreed != own || !slices.Equal(r.starts.Kept, want) {
			t.Fatalf("%+v, %v", r.starts, r.err)
		}
	}
	says(own, record.AgreedStart{Serial: later.Serial, Digest: later.Digest})
	if l := x.lines7h(roleC); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	names, err := namesIn(t.Context(), disk, "starts/parts")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(names, func(name string) bool { return !slices.Contains(shared, name) })
	f, err := disk.Open(t.Context(), "starts/parts/"+names[i], os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(t.Context(), []byte("other"), 0)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	says(own)
	for _, role := range []int{roleB, roleC} { // both plans know, as each has what the other one says
		if l := x.lines7h(role); len(l) != 1 || l[0].Name != BlockTransaction || !strings.Contains(l[0].Reason, "node "+x.nodes[roleC].launch.Node.String()+" cannot begin at the agreed start") {
			t.Errorf("node %d: %+v", role, l)
		}
	}
}

// What the authority began from can name a start of the one before. A node that has none of its own as agreed needs that one.
func TestThePlanReadsTheStartOfTheEvidence(t *testing.T) {
	rng := rand.New(rand.NewPCG(11404, 1))
	x := newStarted(t, 11404, [2]int{0, 1}, 6, false, rng)
	x.stands(rng)
	kept, _ := x.s.p[roleB].starts.Last()
	hash := ptHash(t, x.old)
	for _, c := range []struct {
		role  int
		named namedStart
		want  string
	}{{roleB, namedStart{hash, kept.Digest}, ""}, {roleB, namedStart{hash, record.Hash{7}}, "not in the store of starts"}, {roleB, namedStart{record.Hash{1}, record.Hash{7}}, ""}, {roleB, namedStart{hash, record.Hash{}}, ""}, {roleC, namedStart{hash, record.Hash{7}}, ""}} {
		roles := x.nodes[c.role].r.roles
		roles.evidence.Store(&c.named)
		runs := x.looksAt(c.role, x.old).runs
		if why := runs.gaps[record.Hash{}]; runs.err != nil || runs.starts.NoBase != (c.want != "") || (why == nil) != (c.want == "") || why != nil && !strings.Contains(why.Error(), c.want) {
			t.Errorf("node %d, start %x of %x: %v, %v", c.role, c.named.start[:4], c.named.authority[:4], why, runs.err)
		}
	}
	roles := x.nodes[roleB].r.roles
	roles.evidence.Store(&namedStart{hash, kept.Digest})
	roles.cfg.runs.starts = nil
	d := x.looksAt(roleB, x.old)
	d.runs.lost = false
	for _, c := range []struct { // without a word of the other node, with none of a start, and with one that this node lacks too
		other *record.FactsStarts
		err   error
		want  string
	}{{nil, nil, ""}, {nil, errors.New("away"), "the start that this authority began from (this node keeps no starts)"}, {&record.FactsStarts{}, nil, "the start that this authority began from (this node keeps no starts)"},
		{&record.FactsStarts{Agreed: &record.AgreedStart{Serial: 9, Digest: record.Hash{9}}, Kept: []record.AgreedStart{{Serial: 9, Digest: record.Hash{9}}}}, nil, "the agreed start of slot 9"}} {
		d.runs.other, d.otherErr = c.other, c.err
		var l planLines
		planFacts{self: x.nodes[roleB].launch, authority: x.old, hash: hash, runs: true, disk: d}.startBlocks(&l)
		if len(l) != min(len(c.want), 1) || len(l) == 1 && !strings.Contains(l[0].Reason, c.want) {
			t.Errorf("want %q: %+v", c.want, l)
		}
	}
}

// What both agreed on at S5 stays: a node that starts again, or hears of a later start, makes the same choice. A node without the start
// that the attempt begins at says so, and makes none.
func TestTheStartOfAnAttemptStays(t *testing.T) {
	rng := rand.New(rand.NewPCG(11401, 1))
	world := newStarted(t, 11401, [2]int{0, 1}, 6, false, rng) // B trimmed nothing
	x := world.stands(rng)
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	said := *x.q.Agreed
	last, _ := world.s.p[roleC].starts.Last()
	if last.Serial <= world.agreed[1].Serial {
		t.Fatal("no later start")
	}
	if err := world.s.p[roleC].starts.Agree(t.Context(), last.Digest); err != nil {
		t.Fatal(err)
	}
	again := world.asks7c()
	again.q = x.q
	if err := again.toM4(); err != nil || *again.q.Agreed != said {
		t.Fatalf("another choice than before: %v", err)
	}
	cfg := world.nodes[roleB].r.roles.cfg.runs
	for what, starts := range map[string]*startsConfig{"no store": nil, "another one": {store: newStarted(t, 11402, [2]int{}, 0, false, rng).s.p[roleB].starts}} {
		had := cfg.starts
		cfg.starts = starts
		q := again.q
		q.Agreed = nil
		again = world.asks7c()
		again.q, again.way.sets, again.way.basis = q, x.way.sets, x.way.basis
		if what == "another one" {
			if _, ok := starts.store.Last(); !ok {
				t.Fatal("it is empty")
			}
		}
		if _, err := again.way.agrees(again.stands[0], again.stands[1]); err == nil || takeover.WaitReason(err) != "" || !strings.Contains(err.Error(), "this node") {
			t.Errorf("%s: S5: %v", what, err)
		}
		if _, err := again.says(record.ReportSelect, 0); err == nil {
			t.Errorf("%s: L1 goes on", what)
		}
		cfg.starts = had
	}
}
