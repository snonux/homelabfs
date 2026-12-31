package normalnode

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// opts7h is one mix behind starts. Beside what the author's tests vary: a node that loses its power in a first attempt, disks that
// keep what was not synced, and trims that a power cut ended.
type opts7h struct {
	loss   vfs.LossMode
	known  [2]int
	behind int
	cuts   bool
	again  int // the node, roleB or roleC, that loses its power somewhere in a first attempt, 0 for none
	torn   [2]bool
}

func started7h(t *testing.T, seed uint64, o opts7h, rng *rand.Rand) *startedMix {
	t.Helper()
	m := &pairMix{keeping: &keeping{powerWorld: newPowerWorldWith(t, seed, o.loss, shortInstances)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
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
	x.starts(o.known, func(name string) { x.s.turn(name) })
	if o.cuts {
		m.power[roleA].at = m.power[roleA].syncs + 1 + rng.IntN(60)
	}
	m.works(rng, o.behind)
	m.over(t)
	return x
}

// stands7h is startedMix.stands with every journal that a node ever had under the authority, and with torn trims.
func (x *startedMix) stands7h(rng *rand.Rand, torn [2]bool) *choosingRuns {
	x.t.Helper()
	stream, frames := x.ofA7b()
	last := selectionsIn(x.t, frames)
	if len(last) == 0 {
		x.t.Fatal("A selected nothing")
	}
	x.promise.Exclusions = []record.NormalRef{refOf7c(x.t, frames[last[rng.IntN(len(last))]])}
	streams := [roles][]record.OriginStream{roleA: {stream}}
	for _, role := range []int{roleB, roleC} {
		own := originStream(x.old, x.nodes[role].launch.Node, x.nodes[role].r.roles.cfg.Journal)
		if _, err := x.journalsOf(role).Journal(x.t.Context(), own); err != nil {
			x.t.Fatal(err)
		}
		all, err := EarlierStreams(x.t.Context(), segment.ReadOnly(x.disks[role]), x.old, x.nodes[role].launch.Node, record.UUID{})
		if err != nil {
			x.t.Fatal(err)
		}
		streams[role] = all
	}
	for _, at := range [][2]int{{roleB, roleA}, {roleC, roleA}, {roleB, roleC}, {roleC, roleB}} {
		for _, s := range streams[at[1]] {
			x.s.copied(at[0], s, at[1])
		}
	}
	x.shortens(rng.IntN(2), stream, rng.IntN(4))
	pair := []int{0, 1}
	slices.SortStableFunc(pair, func(i, j int) int { return cmp.Compare(x.agreed[i].Serial, x.agreed[j].Serial) })
	for _, i := range pair {
		at, role := x.agreed[i], []int{roleB, roleC}[i]
		if at.Serial == 0 {
			continue
		}
		for _, c := range x.s.loaded(at).Checkpoint.Manifest.Sources {
			of := slices.IndexFunc(streams[:], func(s []record.OriginStream) bool { return slices.Contains(s, c.Stream) })
			if of < 0 {
				x.t.Fatalf("a journal of nobody: %v", c.Stream)
			}
			dir := copyDirectory(c.Stream)
			if of == role {
				dir = segment.OriginDirectory(c.Stream)
			}
			x.s.trimmedIn(map[string]*vfs.Simulator{dir: x.disks[role]}, of, c.Stream, c.Through, torn[i])
		}
	}
	for _, role := range []int{roleB, roleC} {
		c := &x.nodes[role].r.roles.cfg
		c.Journals = NewSharedJournals(x.power[role], x.journalsOf(role).limits)
		c.runs.starts = &startsConfig{store: x.s.p[role].starts, takeovers: x.s.d}
		for _, all := range streams { // the receiver syncs each directory that it makes
			for _, s := range all {
				for at := copyDirectory(s); at != "."; at = path.Dir(at) {
					if err := x.disks[role].SyncDir(x.t.Context(), path.Dir(at)); err != nil && !errors.Is(err, fs.ErrNotExist) {
						x.t.Fatal(err)
					}
				}
			}
		}
	}
	return x.asks7c()
}

// cutAttempt7h is an attempt in which the node role loses its power, and the next one, with a new launch of that node. later: that node noted
// the last start that it proved before the next attempt.
func (x *startedMix) cutAttempt7h(first *choosingRuns, role, at int, later bool) (*choosingRuns, error) {
	x.t.Helper()
	i, disk, root := 0, x.power[role], x.control
	if role == roleC {
		i, root = 1, x.keeping.ofC
	}
	ctl := &power{Simulator: root}
	first.node[i].seals.root = ctl
	disk.mu.Lock()
	disk.at, disk.each = disk.syncs+at, func(int) {
		if disk.gone {
			ctl.cut()
		}
	}
	disk.mu.Unlock()
	err := first.toS5()
	if err == nil {
		err = first.toM4()
	}
	if disk.on(false) == nil && err != nil {
		return nil, fmt.Errorf("without a cut: %w", err)
	}
	disk.cut()
	ctl.cut()
	root.Crash()
	x.configs[role].Journal = id(220)
	x.boot(role)
	x.journalsOf(role).cuts.Store(true)
	x.nodes[role].r.roles.cfg.runs.starts = &startsConfig{store: x.s.p[role].starts, takeovers: x.s.d}
	if later {
		last, _ := x.s.p[role].starts.Last()
		if err := x.s.p[role].starts.Agree(x.t.Context(), last.Digest); err != nil {
			x.t.Fatal(err)
		}
		x.agreed[i] = madeStart{Authority: last.Authority, Serial: last.Serial, Digest: last.Digest}
	}
	x.promise.Transition, x.promise.Epoch, x.promise.Term = id(202), x.promise.Epoch+1, x.promise.Term+1
	again := x.asks7c()
	return again, again.toS5()
}

// Random mixes, whole takeovers: whatever was trimmed, torn, cut or started again, what a client was told is in the history of both nodes and
// comes again behind V1, or the attempt ends by a name before that.
func TestReview7hMixes(t *testing.T) {
	losses := []vfs.LossMode{vfs.Lose, vfs.Keep}
	seeds := 8 // HOMELABFS_ALL_CUTS=1 takes more
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		seeds = 25
	}
	for part := range 4 {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			waits, ran := 0, 0
			for n := range seeds {
				seed := uint64(11700 + 100*part + n + off7h()) //nolint:gosec // small
				rng := rand.New(rand.NewPCG(seed, 9))
				o := opts7h{loss: losses[rng.IntN(2)], known: [2]int{rng.IntN(3), rng.IntN(3)}, behind: rng.IntN(9), cuts: rng.IntN(4) > 0, again: rng.IntN(3), torn: [2]bool{rng.IntN(2) == 0, rng.IntN(2) == 0}}
				world := started7h(t, seed, o, rng)
				x := world.stands7h(rng, o.torn)
				var err error
				if o.again == 0 {
					err = x.toS5()
				} else {
					x, err = world.cutAttempt7h(x, o.again, 1+rng.IntN(40), rng.IntN(2) == 0)
				}
				if err == nil {
					err = x.toM4()
				}
				if o.again == roleB && errors.Is(err, survey.ErrOwnWrites) {
					waits++ // B's memory is gone, and its set was not whole
					continue
				}
				if err != nil {
					t.Errorf("seed %d, %+v: %v", seed, o, err)
					continue
				}
				e, _, err := x.node[0].seals.readEvidence(t.Context())
				if err != nil || e.Start != world.agreed[0].later(world.agreed[1]).Digest {
					t.Fatalf("seed %d: %x, %v", seed, e.Start, err)
				}
				for _, role := range []int{roleB, roleC} {
					start, err := x.begins(role, e)
					if err == nil {
						err = x.answered(start)
					}
					if err != nil {
						t.Fatalf("seed %d, %+v, node %d: %v", seed, o, role, err)
					}
				}
				asks, err := x.toI3()
				if err != nil {
					t.Fatalf("seed %d, %+v: %v", seed, o, err)
				}
				if _, err := x.serves(asks); err != nil {
					t.Fatalf("seed %d, %+v: %v", seed, o, err)
				}
				if m := x.pairMix; !m.work(3) {
					t.Fatal("dark")
				} else if w := m.asks("behind"); w.status().State != origin.Replied || !m.shows("behind") || !m.shows("before 0") || !m.shows("before 1 again of A") {
					t.Fatalf("seed %d, %+v: an answered write is lost: %v", seed, o, w.err)
				}
				ran++
			}
			t.Logf("%d whole takeovers, %d wait for B's memory", ran, waits)
		})
	}
}

// second7h is a world whose second authority made no start of its own, so what it began from names one of the first authority.
func second7h(t *testing.T, seed uint64) (world *startedMix, again *choosingRuns, first origintxn.Takeover, stores [roles]*keepstore.Takeovers) {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 1))
	world = newStarted(t, seed, [2]int{1, 2}, 6, false, rng)
	x := world.stands(rng)
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	first, _, err := x.node[0].seals.readEvidence(t.Context())
	if err != nil || first.Start == (record.Hash{}) {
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
	m.boot(roleC)
	back := m.nodes[roleC].r
	back.copies.Store(&hash)
	if err := back.Install(m.authority); err != nil {
		t.Fatal(err)
	}
	for role := range roles {
		stores[role] = store7f(t, disk7f(t), keepstore.Limits{})
		if err := stores[role].Keep(t.Context(), first); err != nil {
			t.Fatal(err)
		}
		m.nodes[role].r.roles.cfg.runs.takeovers, world.s.p[role].takeovers = stores[role], oneTakeover{first}
	}
	world.starts([2]int{0, 0}, func(name string) {
		m.asksOf(roleB, "second, "+name)
		m.asks("second, " + name + " of A")
	})
	m.power[roleA].cut()
	m.net.settle()
	m.over(t)
	m.before = &first
	return world, world.stands(rng), first, stores
}

// lines7h are the blocks of transactionBlock at role, as the plan there has them before anything is closed: with what the other node says.
func (x *startedMix) lines7h(role int) (l planLines) {
	d := x.looksAt(role, x.old)
	d.runs.lost, d.runs.other = false, x.looksAt(roleB+roleC-role, x.old).runs.starts
	planFacts{self: x.nodes[role].launch, authority: x.old, hash: ptHash(x.t, x.old), runs: true, disk: d}.transactionBlock(&l)
	return l
}

// toM4With is S5 to M4 of a second takeover.
func (x *choosingRuns) toM4With7h() error {
	if err := x.toS5(); !errors.Is(err, resolved.ErrSuccessor) {
		return fmt.Errorf("S5: %w", err)
	}
	digest, err := x.way.agrees(x.stands[0], x.stands[1])
	if err != nil {
		return err
	}
	next, err := resolved.Successor(x.old, x.promise, id(223), [2]record.Launch{x.node[0].self, x.node[1].self}, []record.Hash{{8}})
	if err != nil {
		return err
	}
	x.q = record.ReportChoice{Survey: digest, Successor: next}
	return x.toM4()
}

func emptyStarts7h(t *testing.T, like *startProver) *keepstore.Starts {
	t.Helper()
	s, err := keepstore.OpenStarts(t.Context(), disk7f(t), "starts", keepstore.StartLimits{Images: like.first.Limits})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// What the authority began from names a start of the authority before. A node whose store of starts alone is gone has the evidence and not that
// start. The plan has to say so: L1 cannot go on there, and the volume is closed by then.
func TestReview7hThePlanAsksForTheStartOfTheEvidence(t *testing.T) {
	world, again, first, stores := second7h(t, 11500)
	for _, role := range []int{roleB, roleC} {
		if l := world.lines7h(role); len(l) != 0 {
			t.Fatalf("node %d, with its stores: %+v", role, l)
		}
	}
	cfg := world.nodes[roleC].r.roles.cfg.runs
	cfg.starts = &startsConfig{store: emptyStarts7h(t, world.s.p[roleC]), takeovers: world.s.d}

	// As this node starts again, it takes itself for one of a next pair.
	n, _ := followsWithRuns(t, first.Successor, world.nodes[roleC].launch.Node)
	n.repl.roles.cfg.runs.takeovers, n.repl.roles.cfg.runs.starts = stores[roleC], cfg.starts
	hash := ptHash(t, first.Successor)
	if err := n.takesBase(t.Context(), first.Successor, hash); err != nil {
		t.Fatal(err)
	}
	has := n.repl.roles.hasBaseOf(first.Successor, hash)
	lines := world.lines7h(roleC)
	err := again.toM4With7h()
	if err == nil {
		t.Fatal("the takeover goes on without the start")
	}
	t.Logf("behind C1: %v", err)
	if len(lines) == 0 && has {
		t.Errorf("the plan lets a node pass whose store has no start %x, and L1 ends behind C1 with the volume closed: %v", first.Start[:4], err)
	}
}

// The files of the last agreed start are damaged at one node. The plan reads what the authority began from whole, and not this.
func TestReview7hThePlanReadsTheAgreedStart(t *testing.T) {
	rng := rand.New(rand.NewPCG(11501, 1))
	world := newStarted(t, 11501, [2]int{1, 1}, 6, false, rng)
	disk := disk7f(t)
	starts, err := keepstore.OpenStarts(t.Context(), disk, "starts", keepstore.StartLimits{Images: world.s.p[roleC].first.Limits})
	if err != nil {
		t.Fatal(err)
	}
	s, images, ok, err := world.s.p[roleC].starts.LoadDigest(t.Context(), world.agreed[1].Digest)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := errors.Join(starts.Keep(t.Context(), *s, images), starts.Agree(t.Context(), s.Digest)); err != nil {
		t.Fatal(err)
	}
	x := world.stands(rng)
	world.nodes[roleC].r.roles.cfg.runs.starts = &startsConfig{store: starts, takeovers: world.s.d}
	if l := world.lines7h(roleC); len(l) != 0 {
		t.Fatalf("whole: %+v", l)
	}
	entries, err := readEntries(t.Context(), disk, "starts/parts")
	if err != nil {
		t.Fatal(err)
	}
	big, size := "", int64(0)
	for _, e := range entries {
		if !e.Info.Mode.IsDir() && e.Info.Size > size {
			big, size = e.Name, e.Info.Size
		}
	}
	f, err := disk.Open(t.Context(), path.Join("starts/parts", big), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := f.ReadAt(t.Context(), b, size/2); err != nil {
		t.Fatal(err)
	}
	b[0] ^= 1
	if _, err := f.WriteAt(t.Context(), b, size/2); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	lines := world.lines7h(roleC)
	err = errors.Join(x.toS5(), x.toM4())
	if err == nil {
		t.Fatalf("%s is damaged, and nobody saw it", big)
	}
	if len(lines) == 0 {
		t.Errorf("the plan lets a node pass whose agreed start is damaged, and L1 ends behind C1 with the volume closed: %v", err)
	}
}

// S5 is asked again, as by a controller that starts again before it wrote down what S5 gave. Meanwhile one node noted the later start that it
// had proved already.
func TestReview7hS5AgainBehindALaterStart(t *testing.T) {
	rng := rand.New(rand.NewPCG(11502, 1))
	world := newStarted(t, 11502, [2]int{1, 1}, 6, false, rng)
	x := world.stands(rng)
	if err := x.toS5(); err != nil {
		t.Fatal(err)
	}
	if got, err := x.way.agrees(x.stands[0], x.stands[1]); err != nil || got != x.q.Survey {
		t.Fatalf("again: %v", err)
	}
	last, _ := world.s.p[roleC].starts.Last()
	if err := world.s.p[roleC].starts.Agree(t.Context(), last.Digest); err != nil || last.Serial <= world.agreed[1].Serial {
		t.Fatal(err)
	}
	again := world.asks7c() // new processes: a node remembers in RAM what it said
	again.way.sets, again.way.basis = x.way.sets, x.way.basis
	got, err := again.way.agrees(again.stands[0], again.stands[1])
	t.Logf("S5 again: %v", err)
	if err == nil && got != x.q.Survey || err != nil && takeover.WaitReason(err) != "" {
		t.Errorf("S5 again: %x, %v: it is another survey, or a wait without an end", got[:4], err)
	}
}

// B noted a start that C proved, and C's store of starts is gone. C trimmed nothing, so its plan sees nothing, and S5 begins at B's start.
func TestReview7hThePlanAsksForTheStartOfTheOtherNode(t *testing.T) {
	rng := rand.New(rand.NewPCG(11503, 1))
	world := newStarted(t, 11503, [2]int{2, 0}, 6, false, rng)
	x := world.stands(rng)
	world.nodes[roleC].r.roles.cfg.runs.starts = &startsConfig{store: emptyStarts7h(t, world.s.p[roleC]), takeovers: world.s.d}
	b, c := world.lines7h(roleB), world.lines7h(roleC)
	if err := x.toS5(); err == nil {
		t.Fatal("the takeover goes on without the start")
	} else if len(b)+len(c) == 0 {
		t.Errorf("both plans pass, and S5 ends behind C1 with the volume closed: %v", err)
	}
}

// off7h takes other seeds, for a wider run.
func off7h() int { n, _ := strconv.Atoi(os.Getenv("OFF7H")); return n }

// The promise names a certificate that no disk ever had, at a place below the start or right at its cut. At the cut each disk still has the
// frame, so there it can be seen.
func TestReview7hACertificateThatNobodyHas(t *testing.T) {
	for _, atCut := range []bool{true, false} {
		rng := rand.New(rand.NewPCG(11504, 1))
		world := newStarted(t, 11504, [2]int{2, 2}, 6, false, rng)
		x := world.stands(rng)
		stream, frames := x.ofA7b()
		cut := *world.s.loaded(world.agreed[0]).At(stream)
		ref := cut
		if !atCut {
			for _, n := range selectionsIn(t, frames) {
				if r := refOf7c(t, frames[n]); r.Sequence < cut.Sequence {
					ref = r
				}
			}
		}
		t.Logf("the cut is frame %d of kind %d, the certificate %d of kind %d", cut.Sequence, cut.Kind, ref.Sequence, ref.Kind)
		ref.SHA256[0] ^= 1
		p := x.promise
		p.Exclusions = []record.NormalRef{ref}
		world.promise = p
		x = world.asks7c()
		err := errors.Join(x.toS5(), x.toM4())
		t.Logf("at the cut %v: %v", atCut, err)
		if err == nil && atCut {
			t.Error("both nodes make a recovery that names another frame at the cut than their disks have there")
		}
	}
}
