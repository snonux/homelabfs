package normalnode

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// faults7j does something at random to the store of starts of role, and to its copies.
func (x *startedMix) faults7j(rng *rand.Rand, i, role int, copies bool) (what string) {
	x.t.Helper()
	last, ok := x.s.p[role].starts.Last()
	if !ok {
		x.t.Fatal("no start")
	}
	before, ok, err := x.s.p[role].starts.Kept(last.Predecessor)
	if err != nil || !ok {
		x.t.Fatal(ok, err)
	}
	older, later := madeStart{Authority: before.Authority, Serial: before.Serial, Digest: before.Digest}, madeStart{Authority: last.Authority, Serial: last.Serial, Digest: last.Digest}
	switch n := rng.IntN(6); {
	case n == 0 && x.agreed[i].Serial == 0:
		x.nodes[role].r.roles.cfg.runs.starts = &startsConfig{store: emptyStarts7h(x.t, x.s.p[role]), takeovers: x.s.d}
		what = "no starts"
	case n == 1 && x.agreed[i].Serial < later.Serial:
		x.ownStarts7i(role, x.agreed[i], older)
		what = "the older start alone"
	case n < 4:
		disk, parts := x.ownStarts7i(role, x.agreed[i], older, later)
		of := rng.IntN(2)
		damage7i(x.t, disk, parts[of][rng.IntN(len(parts[of]))])
		what = fmt.Sprintf("a part that came with start %d is damaged", of)
	}
	if !copies || rng.IntN(3) > 0 {
		return what
	}
	stream, _ := x.ofA7b()
	if x.shortensTo7j(role, copyDirectory(stream), rng) {
		what += ", a copy that was set back"
	}
	return what
}

// shortensTo7j sets the copy in dir back to one of its frames.
func (x *startedMix) shortensTo7j(role int, dir string, rng *rand.Rand) bool {
	x.t.Helper()
	const each = 4 // shortInstances: seal i stands behind frame each*(i+1)
	names, err := namesIn(x.t.Context(), x.disks[role], dir)
	if err != nil {
		x.t.Fatal(err)
	}
	first, end := ^uint64(0), uint64(0)
	for _, name := range names {
		var at uint64
		if n, _ := fmt.Sscanf(name, "s%d.hfsn", &at); n == 1 {
			first, end = min(first, at), max(end, at)
		}
	}
	if first >= end {
		return false
	}
	left := first + rng.Uint64N(end-first) // the last frame that stays
	for _, name := range names {
		var at uint64
		if n, _ := fmt.Sscanf(name, "s%d.hfsn", &at); n == 1 && at > left {
			err = errors.Join(err, x.disks[role].Unlink(x.t.Context(), dir+"/"+name))
		}
		if n, _ := fmt.Sscanf(name, "x%d.seal", &at); n == 1 && (at+1)*each > left {
			err = errors.Join(err, x.disks[role].Unlink(x.t.Context(), dir+"/"+name))
		}
	}
	if err != nil {
		x.t.Fatal(err)
	}
	x.nodes[role].r.roles.cfg.Journals = NewSharedJournals(x.power[role], x.journalsOf(role).limits)
	return true
}

// names7j lets the promise name a certificate that one of the two disks has now, as D1 found it there.
func (x *startedMix) names7j(rng *rand.Rand) {
	x.t.Helper()
	stream, frames := x.ofA7b()
	end := uint64(0)
	for _, role := range []int{roleB, roleC} {
		for _, s := range x.looksAt(role, x.old).streams {
			if s.stream == stream {
				end = max(end, s.end)
			}
		}
	}
	var refs []record.NormalRef
	for _, n := range selectionsIn(x.t, frames) {
		if ref := refOf7c(x.t, frames[n]); ref.Sequence <= end {
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		x.t.Fatal("no certificate is left")
	}
	x.promise.Exclusions = []record.NormalRef{refs[rng.IntN(len(refs))]}
}

// Random stores and copies of both nodes: what both plans let through goes to M4, and how often they refuse one that would go there is only counted: a copy
// that was set back can come again from the other node.
func TestReview7jThePlanAndTheTakeoverAgree(t *testing.T) {
	seeds := 12 // HOMELABFS_ALL_CUTS=1 takes more
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		seeds = 50
	}
	for part := range 3 {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			counts := map[string]int{}
			for n := range seeds {
				seed := uint64(11800 + 100*part + n + 1000*off7h()) //nolint:gosec // small
				rng := rand.New(rand.NewPCG(seed, 3))
				known := [2]int{rng.IntN(3), rng.IntN(3)}
				world := newStarted(t, seed, known, rng.IntN(7), false, rng)
				world.stands(rng)
				what, back := [2]string{}, rng.IntN(2)
				for i, role := range []int{roleB, roleC} {
					what[i] = world.faults7j(rng, i, role, i == back)
				}
				world.names7j(rng)
				x := world.asks7c()
				lines := append(world.lines7h(roleB), world.lines7h(roleC)...)
				doubts := 0
				for _, role := range []int{roleB, roleC} {
					for _, s := range world.looksAt(role, world.old).streams {
						if s.err != nil && !onlyErrors(s.err, errOwnUnknown) {
							doubts++
						}
					}
				}
				err := x.toS5()
				if err == nil {
					err = x.toM4()
				}
				about := fmt.Sprintf("seed %d, known %v, B %q, C %q: %+v, %d doubts; %v", seed, known, what[0], what[1], lines, doubts, err)
				switch passes := len(lines)+doubts == 0; {
				case passes && err != nil && !errors.Is(err, survey.ErrOwnWrites):
					t.Errorf("a hole: %s", about)
				case !passes && err == nil:
					counts["refused, and it would go"]++
					t.Logf("refused, and it would go: %s", about)
				case passes && err != nil:
					counts["waits for B's memory"]++
				case passes:
					counts["goes"]++
				default:
					counts["refused"]++
				}
			}
			t.Logf("%v", counts)
		})
	}
}

// The start that the evidence names is damaged at C, and B noted one of this authority that C proved. Nothing reads the damaged one.
func TestReview7jTheStartOfTheEvidenceIsNotAskedFor(t *testing.T) {
	for _, noted := range []bool{true, false} {
		known := [2]int{}
		if noted {
			known[0] = 2
		}
		world, again, first := second7j(t, 11810, known)
		hash := ptHash(t, world.old)
		at, ok, err := world.s.p[roleC].starts.Kept(first.Start)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		own := []madeStart{}
		last, _ := world.s.p[roleC].starts.Last()
		for d := last; ; { // the whole chain, oldest first
			own = append([]madeStart{{Authority: d.Authority, Serial: d.Serial, Digest: d.Digest}}, own...)
			before, ok, err := world.s.p[roleC].starts.Kept(d.Predecessor)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				break
			}
			d = before
		}
		disk, parts := world.chain7j(roleC, own)
		world.nodes[roleC].r.roles.evidence.Store(&namedStart{hash, first.Start})
		world.nodes[roleB].r.roles.evidence.Store(&namedStart{hash, first.Start})
		b, c := world.lines7h(roleB), world.lines7h(roleC)
		if len(b)+len(c) != 0 {
			t.Fatalf("noted %v, whole: %+v %+v", noted, b, c)
		}
		damage7i(t, disk, parts[at.Digest])
		b, c = world.lines7h(roleB), world.lines7h(roleC)
		err = again.toM4With7h()
		t.Logf("noted %v: B %+v, C %+v; %v", noted, b, c, err)
		if (err == nil) != (len(b)+len(c) == 0) {
			t.Errorf("noted %v: the plans say %+v %+v, and the takeover %v", noted, b, c, err)
		}
	}
}

// chain7j gives role a store of its own with all of the chain and no note, and names the part of each start that has its checkpoint.
func (x *startedMix) chain7j(role int, all []madeStart) (*vfs.Simulator, map[record.Hash]string) {
	x.t.Helper()
	disk := disk7f(x.t)
	store, err := keepstore.OpenStarts(x.t.Context(), disk, "starts", keepstore.StartLimits{Images: x.s.p[role].first.Limits})
	if err != nil {
		x.t.Fatal(err)
	}
	own := map[record.Hash]string{}
	for _, at := range all {
		s, images, ok, err := x.s.p[role].starts.LoadDigest(x.t.Context(), at.Digest)
		if err != nil || !ok {
			x.t.Fatal(ok, err)
		}
		frame, err := record.EncodeMixedClosureCheckpoint(s.Checkpoint)
		if err := errors.Join(err, store.Keep(x.t.Context(), *s, images)); err != nil {
			x.t.Fatal(err)
		}
		own[at.Digest] = fmt.Sprintf("%x.part", sha256.Sum256(frame))
	}
	x.nodes[role].r.roles.cfg.runs.starts = &startsConfig{store: store, takeovers: x.s.d}
	return disk, own
}

// second7j is second7h, where B can have noted a start of the second authority.
func second7j(t *testing.T, seed uint64, known [2]int) (world *startedMix, again *choosingRuns, first origintxn.Takeover) {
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
		store := store7f(t, disk7f(t), keepstore.Limits{})
		if err := store.Keep(t.Context(), first); err != nil {
			t.Fatal(err)
		}
		m.nodes[role].r.roles.cfg.runs.takeovers, world.s.p[role].takeovers = store, oneTakeover{first}
	}
	world.starts(known, func(name string) {
		m.asksOf(roleB, "second, "+name)
		m.asks("second, " + name + " of A")
	})
	m.power[roleA].cut()
	m.net.settle()
	m.over(t)
	m.before = &first
	return world, world.stands(rng), first
}
