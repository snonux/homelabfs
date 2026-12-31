package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ownStarts7i gives role a store of its own with the starts all, of which it noted agreed, and names for each start the parts that no other
// one has.
func (x *startedMix) ownStarts7i(role int, agreed madeStart, all ...madeStart) (disk *vfs.Simulator, only [][]string) {
	x.t.Helper()
	disk = disk7f(x.t)
	store, err := keepstore.OpenStarts(x.t.Context(), disk, "starts", keepstore.StartLimits{Images: x.s.p[role].first.Limits})
	if err != nil {
		x.t.Fatal(err)
	}
	var parts [][]string
	for _, at := range all {
		s, images, ok, err := x.s.p[role].starts.LoadDigest(x.t.Context(), at.Digest)
		if err != nil || !ok {
			x.t.Fatal(ok, err)
		}
		alone := disk7f(x.t)
		one, err := keepstore.OpenStarts(x.t.Context(), alone, "starts", keepstore.StartLimits{Images: x.s.p[role].first.Limits})
		if err != nil {
			x.t.Fatal(err)
		}
		pre := *s
		if pre.Checkpoint.Manifest.Predecessor != nil { // the names of its parts alone are asked for, so the one before has to come first
			before, its, ok, err := x.s.p[role].starts.LoadDigest(x.t.Context(), *pre.Checkpoint.Manifest.Predecessor)
			if err != nil || !ok {
				x.t.Fatal(ok, err)
			}
			if err := one.Keep(x.t.Context(), *before, its); err != nil {
				x.t.Fatal(err)
			}
		}
		had, err := namesIn(x.t.Context(), alone, "starts/parts")
		if err := errors.Join(err, one.Keep(x.t.Context(), pre, images), store.Keep(x.t.Context(), pre, images)); err != nil {
			x.t.Fatal(err)
		}
		has, err := namesIn(x.t.Context(), alone, "starts/parts")
		if err != nil {
			x.t.Fatal(err)
		}
		parts = append(parts, slices.DeleteFunc(has, func(name string) bool { return slices.Contains(had, name) }))
	}
	if agreed.Serial > 0 {
		if err := store.Agree(x.t.Context(), agreed.Digest); err != nil {
			x.t.Fatal(err)
		}
	}
	x.nodes[role].r.roles.cfg.runs.starts = &startsConfig{store: store, takeovers: x.s.d}
	return disk, parts
}

func damage7i(t *testing.T, disk *vfs.Simulator, name string) {
	t.Helper()
	f, err := disk.Open(t.Context(), "starts/parts/"+name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(t.Context(), []byte("other"), 0)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// A node noted the first start, and proved the second one, which the other node noted. A file of the first alone is damaged. S5 begins at the
// second, and nothing of the takeover reads the first. With A lost this node can note nothing more, so what the plan says here stays.
func TestReview7iTheOlderStartIsDamaged(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		known := [2]int{2, 1}
		if role == roleB {
			known = [2]int{1, 2}
		}
		rng := rand.New(rand.NewPCG(11600, 1))
		world := newStarted(t, 11600, known, 6, false, rng)
		x := world.stands(rng)
		older, later := world.agreed[1], world.agreed[0]
		if role == roleB {
			older, later = later, older
		}
		disk, only := world.ownStarts7i(role, older, older, later)
		if l := world.lines7h(role); len(l) != 0 {
			t.Fatalf("node %d, whole: %+v", role, l)
		}
		i := slices.IndexFunc(only[0], func(name string) bool { return !slices.Contains(only[1], name) })
		if i < 0 {
			t.Fatal("no part of the first start alone")
		}
		damage7i(t, disk, only[0][i])
		lines := world.lines7h(role)
		err := errors.Join(x.toS5(), x.toM4())
		t.Logf("node %d: %d lines, S5 to M4: %v", role, len(lines), err)
		if err == nil && len(lines) > 0 {
			t.Errorf("node %d: the takeover would go to M4, and the plan refuses it: %+v", role, lines)
		}
	}
}

// B noted a start that C proved and did not note. C has its store of starts, and its copy of A's journal was set back, as the journals can be a
// dataset of their own. S5 begins at the start of B, whose cut that copy does not reach. The plan looks only at the cuts of C's own agreed start.
func TestReview7iTheOtherNodesStartAndAShortCopy(t *testing.T) {
	rng := rand.New(rand.NewPCG(11601, 1))
	world := newStarted(t, 11601, [2]int{2, 0}, 6, false, rng)
	world.stands(rng)
	stream, _ := world.ofA7b()
	dir := copyDirectory(stream)
	names, err := namesIn(t.Context(), world.disks[roleC], dir)
	if err != nil {
		t.Fatal(err)
	}
	const each = 4 // shortInstances: seal i stands behind frame each*(i+1)
	cut, gone := world.s.loaded(world.agreed[0]).At(stream).Sequence, 0
	left := (cut - 1) / each // this many instances stay
	for _, name := range names {
		var at uint64
		if n, _ := fmt.Sscanf(name, "s%d.hfsn", &at); n == 1 && at <= left*each {
			continue
		}
		if n, _ := fmt.Sscanf(name, "x%d.seal", &at); n == 1 && at < left {
			continue
		}
		gone++
		if err := world.disks[roleC].Unlink(t.Context(), dir+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	world.nodes[roleC].r.roles.cfg.Journals = NewSharedJournals(world.power[roleC], world.journalsOf(roleC).limits)
	x := world.asks7c()
	b, c := world.lines7h(roleB), world.lines7h(roleC)
	seen := len(b) + len(c)
	for _, s := range world.looksAt(roleC, world.old).streams {
		t.Logf("journal of %s at C: %d to %d, %v", s.stream.Origin, s.first, s.end, s.err)
		if s.err != nil && !onlyErrors(s.err, errOwnUnknown) {
			seen++
		}
	}
	if err = x.toS5(); err == nil {
		err = x.toM4()
	}
	t.Logf("%d of %d files gone, the cut is %d: %d lines; %v", gone, len(names), cut, seen, err)
	if err != nil && seen == 0 {
		t.Errorf("both plans pass, and it ends behind C1 with the volume closed: %v", err)
	}
}
