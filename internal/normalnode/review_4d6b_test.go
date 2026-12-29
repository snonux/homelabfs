package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/placement"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of 4d-6, second step (K1, S1, U1, R1, R2). A test that fails shows an
// open finding; it passes once that is cured.

// framePair4d6b is an ordinary frame that names the authority, and one of a phase slot.
func framePair4d6b(t *testing.T, w *powerWorld, same record.NormalAuthority) (own, phase string) {
	t.Helper()
	hash, err := record.NormalAuthorityHash(same)
	if err != nil {
		t.Fatal(err)
	}
	files := diskFiles(t, w.disks[roleA])
	for _, name := range lookFrames4d6(files) {
		r, err := record.DecodeNormal([]byte(files[name]))
		if err != nil {
			t.Fatal(err)
		}
		if _, is := phaseSlot(r.Payload); is {
			phase = files[name]
		} else if slot, named, err := slotOf(r.Payload); err == nil && named && slot.Authority == hash {
			own = files[name]
		}
	}
	if own == "" || phase == "" {
		t.Fatal("the world has no such pair of frames")
	}
	return own, phase
}

// trimmedUnder removes a file of dir after the first batch of its listing was read.
type trimmedUnder struct {
	*vfs.OS
	dir, victim string
}

type trimmedDir struct {
	vfs.Dir
	once   sync.Once
	remove func()
}

func (d *trimmedUnder) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	dir, err := d.OS.OpenDir(ctx, name)
	if err != nil || name != d.dir {
		return dir, err
	}
	return &trimmedDir{Dir: dir, remove: func() { _ = os.Remove(d.victim) }}, nil
}

func (d *trimmedDir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	out, err := d.Dir.ReadDir(ctx, n)
	d.once.Do(d.remove)
	return out, err
}

// U1, on the real file system: the listing of a directory ends at the first name that is
// gone when it is asked for (vfs, physicalEntries), and the error is "does not exist". The
// look takes that for one trimmed file, but it has read nothing of the rest of the
// directory. It must not pass in silence.
func TestReview4d6bAListingCutShortIsSaid(t *testing.T) {
	w, same, _ := phaseDisks(t, 471)
	own, phase := framePair4d6b(t, w, same)
	for _, trimmed := range []bool{false, true} {
		root := t.TempDir()
		dir := filepath.Join(root, "origin-v3", "stream")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range 300 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("s%020d.hfsn", i+1)), []byte(own), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		d, err := os.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		names, err := d.Readdirnames(-1) // the order in which the look gets them
		if err := errors.Join(err, d.Close()); err != nil || len(names) != 300 {
			t.Fatal(len(names), err)
		}
		if err := os.WriteFile(filepath.Join(dir, names[299]), []byte(phase), 0o600); err != nil {
			t.Fatal(err)
		}
		disk, err := vfs.NewOS(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = disk.Close() })
		backend := &trimmedUnder{OS: disk, dir: "none"}
		if trimmed {
			backend.dir, backend.victim = "origin-v3/stream", filepath.Join(dir, names[256])
		}
		r, err := NewReplication(w.nodes[roleC].launch, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := &Node{repl: r, journal: backend, phaseLook: true}
		err = n.lookForEarlierData(t.Context(), same)
		if !trimmed && !isPhaseRefusal(err) {
			t.Fatalf("the whole directory: %v", err)
		}
		if _, gone := os.Lstat(filepath.Join(dir, names[256])); trimmed && !errors.Is(gone, fs.ErrNotExist) {
			t.Fatal("nothing was removed under the listing")
		}
		if trimmed && err == nil && n.LookGap() == nil {
			t.Error("one name was gone under the listing: the look read no name behind it, among them that of a phase slot, passed and said nothing")
		}
	}
}

// K1: the round of the catch-up outlives an install that fails, until its next step, and a
// frame that it was taking lands on the disk after the pass. Nothing drops the pass.
func TestReview4d6bAFrameInFlightBehindAKeptPass(t *testing.T) {
	c := newCatchUpWorld(t, 472)
	c.openAll()
	a, o := c.w.nodes[roleA].launch, c.w.nodes[roleC].launch
	r := c.w.nodes[roleC].r
	hash, err := record.NormalAuthorityHash(c.w.authority)
	if err != nil {
		t.Fatal(err)
	}
	slot := record.OrderedSlot{Authority: hash, Sequencer: a, Serial: 1}
	ofC := c.own(roleC).Stream()
	j := c.own(roleA)
	var last atomic.Uint64 // the place of the last frame that put wrote; B and C write none of A's
	put := func(payload any) {
		t.Helper()
		err := j.Exclusive(t.Context(), func() error {
			last.Store(j.Next())
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: j.Stream(), Sequence: j.Next(), Operation: id(byte(100 + j.Next())), Creator: a, Payload: payload})
			if err == nil {
				_, err = j.Append(t.Context(), raw)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	grant := record.NormalRef{Stream: j.Stream(), Sequence: 1, Creator: a, Kind: record.NormalGrantKind, SHA256: record.Hash{7}}
	put(record.MemoryAcceptance{Grant: grant, Slot: slot, Origin: ofC, Recipient: a, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}})
	c.until("A's first frame at C", func() bool { return c.through(roleA, roleC) >= last.Load() })

	n := &Node{repl: r, journal: c.disks[roleC], phaseLook: true}
	n.takeJournalOf4d6b()
	landing, land := make(chan struct{}), make(chan struct{})
	var once, free sync.Once
	release := func() { free.Do(func() { close(land) }) }
	t.Cleanup(release)
	first := last.Load()
	hold := func(op string) error {
		if n := last.Load(); n > first && strings.HasPrefix(op, "create replica-v3/") && strings.Contains(op, "/"+a.Node.String()+"/") && strings.HasSuffix(op, fmt.Sprintf("/s%020d.hfsn", n)) {
			once.Do(func() { close(landing) })
			<-land
		}
		return nil
	}
	c.disks[roleC].step.Store(&hold)
	header := record.TxnSlot{Authority: c.w.authority, Slot: slot, Baseline: record.Hash{5}, Origin: ofC, OriginLaunch: o, Recipient: a, NoEffectResult: record.GrantResult{Code: 1}}
	put(record.TxnSession{Header: header, Principal: record.Principal{Realm: id(120), Subject: "u"}, Anchor: ofC.Volume, Nonce: id(121), State: record.TxnSessionOpen})
	select {
	case <-landing: // C's bulk connection took the frame while the authority was installed
	case <-time.After(20 * time.Second):
		t.Fatal("the frame of the phase slot does not arrive at C")
	}
	// Another install fails, for a reason that passes, and leaves none installed.
	r.roles.cfg.rights = func(record.NormalAuthority, record.Hash) ([]*fence.Participant, error) { return nil, errInjected }
	other := successor(472, c.w.authority)
	r.earlier = nil // its look is not the point
	if err := r.Install(other); !errors.Is(err, errInjected) || r.Installed() {
		t.Fatalf("the install that is to fail: %v", err)
	}
	r.roles.cfg.rights = nil
	if err := n.lookForEarlierData(t.Context(), c.w.authority); err != nil {
		t.Fatalf("no phase slot is there yet: %v", err)
	}
	release()
	c.await("the frame on C's disk", func() bool {
		for name, raw := range diskFiles(t, c.disks[roleC].Simulator) {
			if strings.HasPrefix(name, "replica-v3/") && strings.HasSuffix(name, fmt.Sprintf("/s%020d.hfsn", last.Load())) {
				if f, err := record.DecodeNormal([]byte(raw)); err == nil {
					if _, is := phaseSlot(f.Payload); is {
						return true
					}
				}
			}
		}
		time.Sleep(time.Millisecond)
		return false
	})
	for _, s := range c.svc { // the round ends, so nothing is in flight any more
		s.step(t.Context())
	}
	if r.Installed() {
		t.Fatal("installed")
	}
	kept := n.lookForEarlierData(t.Context(), c.w.authority)
	n.whole = wholePass{}
	if fresh := n.lookForEarlierData(t.Context(), c.w.authority); !isPhaseRefusal(fresh) {
		t.Fatalf("a look at the whole disk: %v", fresh)
	}
	if !isPhaseRefusal(kept) {
		t.Errorf("a phase slot came to the disk behind the pass, with no install since, and the pass answers: %v", kept)
	}
}

// takeJournalOf4d6b hands the node's look to its Replication as takeJournal does.
func (n *Node) takeJournalOf4d6b() { n.repl.earlier = n.lookForEarlierData }

// K1: a look that began before an install and ends after it keeps no pass.
func TestReview4d6bALookAcrossAnInstallKeepsNoPass(t *testing.T) {
	c, ofA, _ := written(t, 473)
	frames := len(lookFrames4d6(ofA))
	disk := &counting{Backend: diskWith(t, ofA)}
	n := wholeNode(t, c, disk, c.authority)
	n.repl.earlier = nil
	disk.stopAt, disk.cancel = frames/2, func() { // in the middle of the look
		disk.cancel = nil
		if err := n.repl.Install(c.authority); err != nil {
			t.Error(err)
		}
		n.repl.mu.Lock()
		n.repl.authority = nil // as after an uninstall
		n.repl.mu.Unlock()
	}
	for range 2 { // the second one shows whether the first left a pass; it leaves one itself
		disk.opens = 0
		if err := n.lookForEarlierData(t.Context(), c.authority); err != nil || disk.opens != frames {
			t.Fatalf("%d of %d opens: %v", disk.opens, frames, err)
		}
	}
}

// K1: looks, installs and the note at once (for the race detector), and at the end the pass
// is of the last generation or none.
func TestReview4d6bLooksAndInstallsAtOnce(t *testing.T) {
	c, ofA, _ := written(t, 474)
	n := wholeNode(t, c, diskWith(t, ofA), c.authority)
	var all sync.WaitGroup
	for i := range 6 {
		all.Go(func() {
			for range 5 {
				var err error
				switch i % 3 {
				case 0:
					err = n.lookForEarlierData(t.Context(), c.authority)
				case 1:
					_, err = n.InstallAuthority()
				default:
					err = errors.Join(n.repl.Install(c.authority), n.LookGap())
				}
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	all.Wait()
	if !n.repl.Installed() {
		t.Fatal("not installed")
	}
	if hash, _ := record.NormalAuthorityHash(c.authority); true {
		if _, passed := n.wholePassed(hash); passed {
			t.Fatal("a pass answers beside an installed authority")
		}
	}
}

// stoppingGrants ends the daemon while etcd is asked.
type stoppingGrants struct{ stop context.CancelFunc }

func (g *stoppingGrants) GetGrant(ctx context.Context, _ fsapi.UUID) (coord.Allocation, error) {
	if g.stop != nil {
		g.stop()
		return coord.Allocation{}, fmt.Errorf("%w: %w", coord.ErrUnavailable, ctx.Err())
	}
	return coord.Allocation{}, coord.ErrNotFound
}

// S1: "a stop is no reason that holds the node", also while the startup floor asks etcd.
func TestReview4d6bAStopWhileTheFloorAsks(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	grants := &stoppingGrants{}
	h.cfg.Replication.Promises.Grants = grants
	name := h.cfg.Replication.AuthorityFile
	if err := os.Rename(name, name+".later"); err != nil {
		t.Fatal(err)
	}
	n := h.start()
	h.held(n, HeldNoAuthority, FloorUnknown)
	if err := os.Rename(name+".later", name); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	grants.stop = cancel
	ok, err := n.InstallAuthorityWithin(ctx)
	if ok || err == nil || n.repl.Installed() {
		t.Fatalf("a stop: %v %v", ok, err)
	}
	got, _ := n.Held()
	if got.Reason != HeldNoAuthority || !errors.Is(err, context.Canceled) {
		t.Errorf("a stop holds the node as %s, floor %s, last read %v; the try returned %v", got.Reason, got.Floor, got.LastRead, err)
	}
	grants.stop = nil
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatalf("the next try: %v %v", ok, err)
	}
}

// R1 against the rule by which the successors of this repository are made (Takeover RC02,
// D2 and I1): coord.Reserve gives each member a fresh configuration UUID with the next
// epoch, and placement.Successor puts both into the authority. The command must take such a
// successor with another B, or no authority that etcd can activate is ever taken.
func TestReview4d6bASuccessorWithItsReservedConfiguration(t *testing.T) {
	name, old, hash, want := replaceable(t)
	var reserved []placement.Reserved
	for i, v := range old.Volumes {
		reserved = append(reserved, placement.Reserved{Volume: v.Volume, Epoch: v.Epoch + 1, Configuration: id(byte(200 + i))})
	}
	next, err := placement.Successor(old, placement.Plan{}, reserved)
	if err != nil {
		t.Fatal(err)
	}
	next.ManifestVersion, next.RegistryRevision, next.OwnerPartner = old.ManifestVersion+1, old.RegistryRevision+1, want.OwnerPartner
	if _, err := ReplaceAuthorityFile(name, hash, next); err != nil {
		t.Errorf("the successor with the configuration that its reservation gave it is refused: %v", err)
	}
}

// R2: leftovers of a cut at each step of the command, and odd things under the name of the
// kept copy. Nothing hangs, the installed file always loads, and the same call goes on.
func TestReview4d6bACutAtEachStepOfTheReplacement(t *testing.T) {
	for _, step := range []string{"a half first temporary", "the copy not renamed", "the copy, and a half second temporary", "the copy, and the successor not renamed", "the copy has a second link"} {
		name, old, hash, next := replaceable(t)
		dir := filepath.Dir(name)
		oldRaw, err1 := record.EncodeNormalAuthority(old)
		nextRaw, err2 := record.EncodeNormalAuthority(next)
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
		temp := filepath.Join(dir, ".authority-install-0011223344556677")
		write := func(raw []byte) {
			if err := os.WriteFile(temp, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if strings.HasPrefix(step, "the copy, ") || strings.HasSuffix(step, "link") {
			if _, err := keepReplaced(name, hash, oldRaw); err != nil {
				t.Fatal(err)
			}
		}
		switch step {
		case "a half first temporary":
			write(oldRaw[:len(oldRaw)/2])
		case "the copy not renamed":
			write(oldRaw)
		case "the copy, and a half second temporary":
			write(nextRaw[:len(nextRaw)/2])
		case "the copy, and the successor not renamed":
			write(nextRaw)
		default:
			kept, err := filepath.Glob(name + ".replaced-*")
			if err != nil || len(kept) != 1 || os.Link(kept[0], temp) != nil {
				t.Fatal(kept, err)
			}
			if _, err := ReplaceAuthorityFile(name, hash, next); err == nil || !strings.Contains(err.Error(), kept[0]) || !sameAuthority(t, name, old) {
				t.Fatalf("%s: %v", step, err)
			}
			continue
		}
		if !sameAuthority(t, name, old) {
			t.Fatal(step)
		}
		kept, err := ReplaceAuthorityFile(name, hash, next)
		if err != nil || !sameAuthority(t, name, next) || !sameAuthority(t, kept, old) {
			t.Fatalf("%s: %q %v", step, kept, err)
		}
	}
}

// S1, the door: a try that met a step left its mark, so that it goes first. A stop that ends
// the next try takes the mark back, in the node's own look and in that of the install.
func TestReview4d6bAStopTakesTheMarkAtTheDoorBack(t *testing.T) {
	for _, inInstall := range []bool{false, true} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		n := h.promisable()
		other := h.ask(n, participant.StepGate)
		other.To.Incarnation = id(99) // refused, so it stops nothing
		_ = h.besideTheGate(n, other, func() {
			if held, err := n.installOrHold(t.Context(), h.auth); !held || !errors.Is(err, participant.ErrAsked) {
				t.Errorf("beside a step: held %v, %v", held, err)
			}
		})
		if _, err := askDoor(t.Context(), h.steps(n), other); !errors.Is(err, participant.ErrInstalling) {
			t.Fatalf("the try left no mark: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if inInstall {
			n.repl.earlier = func(ctx context.Context, _ record.NormalAuthority) error { cancel(); return ctx.Err() }
		} else {
			cancel()
		}
		if ok, err := n.InstallAuthorityWithin(ctx); ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("a stop: %v %v", ok, err)
		}
		if _, err := askDoor(t.Context(), h.steps(n), other); err == nil || errors.Is(err, participant.ErrInstalling) {
			t.Errorf("stopped in the install's look %v: the mark of the stopped try still keeps the steps out: %v", inInstall, err)
		}
	}
}
