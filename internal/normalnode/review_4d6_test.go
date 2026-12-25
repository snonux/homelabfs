package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-6 (r15-one-order-4d6, 7d9ed378), my own attacks on the change by
// default: a running node's look reads every frame of its journal root at each install and
// refuses its own chain if it holds a phase slot. Report: REVIEW-r15-4d5.md, part 4. A
// test that shows a finding logs it and says "cured" once it no longer occurs.

// lookNode4d6 is a node without runs over disk, as a daemon of today has it.
//
// After the review the whole look went behind its switch again (Node.phaseLook, off), so
// the author set the switch here: these tests are about the whole look.
func lookNode4d6(t *testing.T, c *clientWorld, disk segment.Backend) *Node {
	t.Helper()
	return &Node{repl: c.nodes[roleC].r, journal: disk, phaseLook: true}
}

// lookFrames4d6 are the names of the frames of a disk, in the order of the walk.
func lookFrames4d6(files map[string]string) (out []string) {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if base := name[strings.LastIndex(name, "/")+1:]; strings.HasPrefix(base, "s") && strings.HasSuffix(base, ".hfsn") {
			out = append(out, name)
		}
	}
	return out
}

// A chain that a daemon without runs wrote, and everything that a power cut, a trim or a
// bad sector makes of it: each single frame cut to half, to nothing, to one byte, gone,
// and every prefix of the frames gone. The question is the user's: is any such disk now
// refused by the node's look where the look of before (the installer's still is that one)
// passes it, so that a healthy node does not start? Each such case is counted (H1); a
// case that only the old look refuses is counted too.
func TestLook4d6AHealthyChainWithEveryCut(t *testing.T) {
	c, ofA, ofC := written(t, 6401)
	onlyNew, onlyOld, both, cases := 0, 0, 0, 0
	try := func(what string, files map[string]string) {
		cases++
		disk := diskWith(t, files)
		before := CheckEarlierData(t.Context(), disk, c.authority)
		now := lookNode4d6(t, c, disk).lookForEarlierData(t.Context(), c.authority)
		if errors.Is(now, ErrPhaseSlots) {
			t.Fatalf("%s: a chain without a transaction is refused for phase slots: %v", what, now)
		}
		switch {
		case before == nil && now != nil:
			onlyNew++
			t.Logf("H1: %s: the look of before passes, the node's look refuses: %v", what, now)
		case before != nil && now == nil:
			onlyOld++
		case before != nil:
			both++
		}
	}
	for who, files := range map[string]map[string]string{"A": ofA, "C": ofC} {
		frames := lookFrames4d6(files)
		if len(frames) < 2 {
			t.Fatalf("%s's disk has %d frames", who, len(frames))
		}
		try(who+", whole", files)
		for i, name := range frames {
			for cut, data := range map[string]string{"half": files[name][:len(files[name])/2], "empty": "", "one byte": files[name][:1]} {
				damaged := maps.Clone(files)
				damaged[name] = data
				try(who+", frame "+name+" cut to "+cut, damaged)
			}
			gone := maps.Clone(files)
			delete(gone, name)
			try(who+", frame "+name+" gone", gone)
			trimmed := maps.Clone(files)
			for _, n := range frames[:i+1] {
				delete(trimmed, n)
			}
			if i+1 < len(frames) {
				try(who+", the frames up to "+name+" trimmed", trimmed)
			}
		}
	}
	t.Logf("%d disks: %d refused only by the node's look, %d only by the look of before, %d by both", cases, onlyNew, onlyOld, both)
	if onlyNew == 0 {
		t.Log("H1 does not occur: no cut of a chain without transactions is refused by the whole look alone")
	}
}

// counting counts the opens of files, ends a context at one of them, and loses a file
// between the listing and the open.
type counting struct {
	segment.Backend
	opens   int
	stopAt  int // cancel at this open, if cancel is set
	cancel  context.CancelFunc
	removed string // this file is gone when it is opened
	bad     string // this file fails its open
}

func (c *counting) Open(ctx context.Context, name string, flag int, perm os.FileMode) (vfs.File, error) {
	c.opens++
	if c.cancel != nil && c.opens == c.stopAt {
		c.cancel()
	}
	switch name {
	case c.removed:
		return nil, fs.ErrNotExist
	case c.bad:
		return nil, errors.New("input/output error")
	}
	return c.Backend.Open(ctx, name, flag, perm)
}

// What the look costs (K1), turned round by the author after the review's decision. By
// default the node's look opens no more frames than the look of before: the whole look is
// behind its switch. With the switch, which the key sets, it opens every frame, and a
// pass is not kept, so the next look opens them all again: that stays open for the key.
func TestLook4d6TheLookReadsEveryFrameEachTime(t *testing.T) {
	c, ofA, _ := written(t, 6402)
	frames := len(lookFrames4d6(ofA))
	old := &counting{Backend: diskWith(t, ofA)}
	if err := CheckEarlierData(t.Context(), old, c.authority); err != nil {
		t.Fatal(err)
	}
	byDefault := &counting{Backend: diskWith(t, ofA)}
	n := lookNode4d6(t, c, byDefault)
	n.phaseLook = false
	if err := n.lookForEarlierData(t.Context(), c.authority); err != nil {
		t.Fatal(err)
	}
	if byDefault.opens != old.opens || old.opens >= frames {
		t.Fatalf("%d frames, the look of before opened %d, the node's look by default %d", frames, old.opens, byDefault.opens)
	}
	disk := &counting{Backend: diskWith(t, ofA)}
	n = lookNode4d6(t, c, disk)
	if err := n.lookForEarlierData(t.Context(), c.authority); err != nil {
		t.Fatal(err)
	}
	first := disk.opens
	if err := n.lookForEarlierData(t.Context(), c.authority); err != nil {
		t.Fatal(err)
	}
	if first < frames {
		t.Fatalf("%d frames, and the whole look opened %d", frames, first)
	}
	t.Logf("K1, open for the key: of %d frames the look of before opened %d; the whole look opens %d, and the next look %d again", frames, old.opens, first, disk.opens-first)
}

// A stop in the middle: a look whose context ends between two frames returns that end and
// no finding, keeps nothing, and the next look passes. So the look can be cancelled; who
// passes a context that a stop ends is another question (S1 in the report, by reading).
func TestLook4d6AStopInTheMiddleOfTheLook(t *testing.T) {
	c, ofA, _ := written(t, 6403)
	frames := len(lookFrames4d6(ofA))
	for at := 1; at <= frames; at++ {
		ctx, cancel := context.WithCancel(t.Context())
		disk := &counting{Backend: diskWith(t, ofA), stopAt: at, cancel: cancel}
		n := lookNode4d6(t, c, disk)
		err := n.lookForEarlierData(ctx, c.authority)
		cancel()
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrEarlierData) {
			t.Fatalf("stopped at frame %d of %d: %v", at, frames, err)
		}
		if disk.opens > at+1 {
			t.Fatalf("stopped at frame %d, and the look opened %d", at, disk.opens)
		}
		disk.cancel = nil
		if err := n.lookForEarlierData(t.Context(), c.authority); err != nil {
			t.Fatalf("the look after a stopped one: %v", err)
		}
	}
}

// A segment that is removed while the look reads, as a trim does, on a chain without
// transactions: each frame in turn is gone between the listing and the open. A refusal
// here would hold a healthy node (H2).
func TestLook4d6ASegmentRemovedWhileTheLookReads(t *testing.T) {
	c, ofA, _ := written(t, 6404)
	frames := lookFrames4d6(ofA)
	refused := 0
	for _, name := range frames {
		n := lookNode4d6(t, c, &counting{Backend: diskWith(t, ofA), removed: name})
		if err := n.lookForEarlierData(t.Context(), c.authority); err != nil {
			refused++
			t.Logf("H2: %s is removed while the look reads: %v", name, err)
		}
	}
	if refused == 0 {
		t.Logf("H2 does not occur: with each of %d frames removed under the look the chain passes", len(frames))
	}
}

// The other side of that: what the look cannot read it does not know. On a disk with
// phase slots, the frame that the refusal names fails its read once, and then every frame
// with a phase slot does. If the look then passes, a read error takes the disk in silence
// (U1): the look says nothing of what it could not read as long as one frame names the
// authority.
func TestLook4d6APhaseSlotThatCannotBeRead(t *testing.T) {
	w, same, _ := phaseDisks(t, 441)
	files := diskFiles(t, w.disks[roleA])
	var phased []string
	for _, name := range lookFrames4d6(files) {
		if r, err := record.DecodeNormal([]byte(files[name])); err == nil {
			if _, phase := phaseSlot(r.Payload); phase {
				phased = append(phased, name)
			}
		}
	}
	if len(phased) == 0 || len(phased) == len(lookFrames4d6(files)) {
		t.Fatalf("%d of %d frames are of phase slots", len(phased), len(lookFrames4d6(files)))
	}
	one := keyless(t, w, w.disks[roleA], true)
	one.journal = &counting{Backend: w.disks[roleA], bad: phased[0]}
	first := one.refuseEarlierData(t.Context(), same)
	if len(phased) > 1 && !errors.Is(first, ErrPhaseSlots) {
		t.Fatalf("with one of %d phase frames unread: %v", len(phased), first)
	}
	rest := maps.Clone(files)
	for _, name := range phased {
		rest[name] = rest[name][:len(rest[name])/2] // as a bad sector, or a cut, leaves them
	}
	err := keyless(t, w, diskWith(t, rest), true).refuseEarlierData(t.Context(), same)
	switch {
	case err == nil:
		t.Logf("U1: with the %d frames of phase slots unreadable the look passes the disk in silence, and says nothing of what it could not read", len(phased))
	case errors.Is(err, ErrEarlierData):
		t.Logf("U1 is cured: a chain with frames that cannot be read is refused: %v", err)
	default:
		t.Fatal(err)
	}
}
