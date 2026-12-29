package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The conditions K1, S1 and U1 of the whole look for phase slots (Transactions part 6,
// item 8, 4d-6): it reads the disk once per start, a stop ends it, and it says what it
// could not read.

// wholeNode is a node with the whole look over disk, with a's authority file and without an
// installed authority.
func wholeNode(t *testing.T, c *clientWorld, disk segment.Backend, a record.NormalAuthority) *Node {
	t.Helper()
	r, err := NewReplication(c.nodes[roleC].r.local, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := errors.Join(os.Chmod(dir, 0o700), os.WriteFile(filepath.Join(dir, "node.json"), fmt.Appendf(nil, `{"format_version":1,"node_id":%q}`, r.local.Node.String()), 0o600)); err != nil {
		t.Fatal(err)
	}
	life, err := cluster.Start(t.Context(), dir, a.Cluster, r.local.Node)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = life.Close() })
	n := &Node{repl: r, lifetime: life, authorityFile: filepath.Join(dir, "authority"), phaseLook: true}
	n.answered.controlDir = dir
	if err := errors.Join(os.WriteFile(n.authorityFile, raw, 0o600), n.takeJournal(ReplicationConfig{Client: &ClientOptions{Journal: disk}})); err != nil {
		t.Fatal(err)
	}
	return n
}

// K1: a start with its two looks opens every frame once, and so does a node that is held
// back however often it tries. After an install the next look reads the whole disk again.
func TestTheWholeLookReadsTheDiskOncePerStart(t *testing.T) {
	c, ofA, _ := written(t, 6410)
	frames := len(lookFrames4d6(ofA))
	short := &counting{Backend: diskWith(t, ofA)}
	if err := CheckEarlierData(t.Context(), short, c.authority); err != nil || short.opens >= frames {
		t.Fatal(short.opens, frames, err)
	}
	disk := &counting{Backend: diskWith(t, ofA)}
	n := wholeNode(t, c, disk, c.authority)
	for i := range 5 {
		if err := n.refuseEarlierData(t.Context(), c.authority); err != nil {
			t.Fatal(err)
		}
		if want := frames + i*short.opens; disk.opens != want {
			t.Fatalf("after look %d: %d opens, not %d", i+1, disk.opens, want)
		}
	}
	disk.opens = 0
	n.whole = wholePass{}
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if want := frames + short.opens; disk.opens != want {
		t.Fatalf("a start opened %d files, not %d", disk.opens, want)
	}
	for range 2 { // an installed authority may write: no pass is kept beside it
		disk.opens = 0
		if err := n.lookForEarlierData(t.Context(), c.authority); err != nil || disk.opens != frames {
			t.Fatalf("beside an installed authority the look opened %d of %d: %v", disk.opens, frames, err)
		}
	}
}

// A kept pass is of one authority, and of the time before the next install. A phase slot
// that comes while an authority is installed is found once it no longer is.
func TestAKeptPassEndsWithTheNextInstall(t *testing.T) {
	w, same, next := phaseDisks(t, 451)
	files := diskFiles(t, w.disks[roleA])
	clean := maps.Clone(files)
	for _, name := range lookFrames4d6(files) {
		if r, err := record.DecodeNormal([]byte(files[name])); err != nil {
			t.Fatal(err)
		} else if _, phase := phaseSlot(r.Payload); phase {
			delete(clean, name)
		}
	}
	n := keyless(t, w, diskWith(t, clean), true)
	look := func(a record.NormalAuthority) error { return n.refuseEarlierData(t.Context(), a) }
	if err := errors.Join(look(same), look(same)); err != nil {
		t.Fatal(err)
	}
	if err := look(next); !errors.Is(err, ErrEarlierData) || errors.Is(err, ErrPhaseSlots) {
		t.Fatalf("the pass of one authority for its successor: %v", err)
	}
	if err := n.repl.Install(same); err != nil {
		t.Fatal(err)
	}
	n.journal = diskWith(t, files) // as if it was written meanwhile
	n.repl.mu.Lock()
	n.repl.authority = nil // as an install that fails leaves it
	n.repl.mu.Unlock()
	if err := look(same); !isPhaseRefusal(err) {
		t.Fatalf("the pass of before the install answers: %v", err)
	}
}

// U1: files that do not decode are said, by number and by the first name, and the node
// goes on; the note stays over the second look of the install, and ends with a look that
// reads everything.
func TestTheWholeLookSaysWhatDoesNotDecode(t *testing.T) {
	c, ofA, _ := written(t, 6411)
	frames := lookFrames4d6(ofA)
	torn := maps.Clone(ofA)
	for _, name := range frames[1:3] {
		torn[name] = torn[name][:len(torn[name])/2]
	}
	n := wholeNode(t, c, diskWith(t, torn), c.authority)
	if err := n.LookGap(); err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	gap := n.LookGap()
	if gap == nil || !strings.Contains(gap.Error(), "2 files do not decode") || !strings.Contains(gap.Error(), frames[1]) {
		t.Fatalf("what the look says: %v", gap)
	}
	n.journal = diskWith(t, ofA)
	if err := errors.Join(n.lookForEarlierData(t.Context(), c.authority), n.LookGap()); err != nil {
		t.Fatal(err)
	}
}

// U1, the disk that fails: a frame or a directory that cannot be read holds the node back,
// with its name, for another look after the pause. A file or directory that a trim removed
// under the look does not. Without the whole look nothing changes.
func TestTheWholeLookIsRefusedOnAReadError(t *testing.T) {
	c, ofA, _ := written(t, 6412)
	frames := lookFrames4d6(ofA)
	last := frames[len(frames)-1]
	for _, name := range []string{last, path.Dir(last)} {
		disk := diskWith(t, ofA)
		n := wholeNode(t, c, unreadable{disk, name}, c.authority)
		err := n.refuseEarlierData(t.Context(), c.authority)
		if !errors.Is(err, ErrEarlierData) || errors.Is(err, ErrPhaseSlots) || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "the daemon looks again") {
			t.Fatalf("%s cannot be read: %v", name, err)
		}
		n.journal = disk
		if again := n.refuseEarlierData(t.Context(), c.authority); again == nil {
			t.Fatal("the finding is not kept until the pause ends")
		}
		n.earlier.next = time.Time{}
		if err := errors.Join(n.refuseEarlierData(t.Context(), c.authority), n.LookGap()); err != nil {
			t.Fatalf("%s can be read again: %v", name, err)
		}
	}
	n := wholeNode(t, c, &counting{Backend: diskWith(t, ofA), removed: last}, c.authority)
	if err := errors.Join(n.refuseEarlierData(t.Context(), c.authority), n.LookGap()); err != nil {
		t.Fatalf("a trimmed frame: %v", err)
	}
	n = wholeNode(t, c, unreadable{diskWith(t, ofA), last}, c.authority)
	n.phaseLook = false
	if err := errors.Join(n.refuseEarlierData(t.Context(), c.authority), n.LookGap()); err != nil {
		t.Fatalf("without the whole look: %v", err)
	}
}

// S1: a stop ends the look, at the start and at a later try, in the node's own look and in
// that of the install. It installs nothing and leaves no finding; the next try installs.
func TestAStopEndsTheLookOfAnInstall(t *testing.T) {
	c, ofA, _ := written(t, 6413)
	frames := len(lookFrames4d6(ofA))
	for _, at := range []int{1, frames / 2, frames + 1} { // the last is in the install's own look
		for _, start := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			disk := &counting{Backend: diskWith(t, ofA), stopAt: at, cancel: cancel}
			n := wholeNode(t, c, disk, c.authority)
			var ok bool
			var err error
			if start {
				if err = n.installAtStart(ctx, c.authority.Cluster); err != nil {
					t.Fatalf("a stop fails the start: %v", err)
				}
			} else if ok, err = n.InstallAuthorityWithin(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("stopped at %d: %v", at, err)
			}
			if ok || n.repl.Installed() || errors.Is(err, ErrEarlierData) || disk.opens != at {
				t.Fatalf("stopped at %d, start %v: %d opens, installed %v, %v", at, start, disk.opens, n.repl.Installed(), err)
			}
			if ok, err := n.InstallAuthority(); !ok || err != nil {
				t.Fatalf("the try after a stop: %v %v", ok, err)
			}
			cancel()
		}
	}
}

// S1 with the takeover option: a stop is no reason that holds the node.
func TestAStopIsNoReasonToHoldTheNode(t *testing.T) {
	for _, inInstall := range []bool{false, true} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.grants.say(errAway)
		n := h.start()
		h.held(n, HeldStartupFloor, FloorWaiting)
		h.grants.say(nil)
		ctx, cancel := context.WithCancel(t.Context())
		if inInstall {
			n.repl.earlier = func(ctx context.Context, _ record.NormalAuthority) error { cancel(); return ctx.Err() }
		} else {
			cancel()
		}
		if ok, err := n.InstallAuthorityWithin(ctx); ok || !errors.Is(err, context.Canceled) || n.repl.Installed() {
			t.Fatalf("in the install %v: %v %v", inInstall, ok, err)
		}
		if held, is := n.Held(); is && held.Reason != HeldStartupFloor {
			t.Fatalf("in the install %v: held by a stop: %+v", inInstall, held)
		}
		n.repl.earlier = nil
		if ok, err := n.InstallAuthority(); !ok || err != nil {
			t.Fatalf("in the install %v: the next try: %v %v", inInstall, ok, err)
		}
		cancel()
	}
}
