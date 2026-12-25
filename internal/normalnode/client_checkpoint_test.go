package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6b: the checkpoint producer beside the client path. The seeded
// model with the producer in it is in client_model_test.go.

// untouchable is a backend of a producer that must not use its disk: every call
// is a nil dereference.
type untouchable struct{ closurestore.Backend }

func noPromise(context.Context, record.NormalAuthority) (*record.NormalRef, error) { return nil, nil }

// producerAt builds a producer on node i without its loop. The journals of B and
// C stand for A's copies of them: like those they may hold more than A's cut.
func (c *clientWorld) producerAt(i int, disk closurestore.Backend, slots uint64) *checkpointer {
	c.t.Helper()
	lister := c.lister
	if lister == nil {
		lister = c.copies
	}
	p, err := newClientCheckpointer(c.nodes[i].r, ClientCheckpoints{Backend: disk, Space: roomy, Slots: slots, Interval: time.Millisecond}, c.watched(lister), noPromise)
	if err != nil {
		c.t.Fatal(err)
	}
	p.copyWait = 50 * time.Millisecond
	return p
}

func (c *clientWorld) copies(context.Context, record.NormalAuthority) (out []CheckpointStream, err error) {
	for _, role := range []int{roleB, roleC} {
		r := c.nodes[role].r
		r.roles.mu.Lock()
		source, ok := r.roles.origin.source.source.(CheckpointSource)
		r.roles.mu.Unlock()
		if !ok {
			return nil, errors.New("not a source of checkpoints")
		}
		out = append(out, CheckpointStream{Stream: originStream(c.authority, c.nodes[role].launch.Node, r.roles.cfg.Journal), Source: source})
	}
	return out, nil
}

func newStoreDisk(t *testing.T, config vfs.Config) *gcDisk {
	t.Helper()
	sim, err := vfs.NewSimulator(config)
	if err != nil {
		t.Fatal(err)
	}
	d := &gcDisk{faultDisk: &faultDisk{Simulator: sim}}
	d.inTrim.Store(true) // every mutating step runs the hook
	return d
}

// published is one checkpoint as a reader finds it on the disk.
type publishedCheckpoint struct {
	whole    baseline.Baseline
	manifest record.ClosureCheckpoint
	state    logicalview.RecoveryState
	files    storage.Snapshot
}

func (k publishedCheckpoint) serial() uint64 { return k.manifest.Cut.Slot.Serial }

// chain opens the store on disk anew and verifies every checkpoint in it, the
// newest first: the manifest against its inputs, and the whole baseline.
func (c *clientWorld) chain(disk *vfs.Simulator) (out []publishedCheckpoint) {
	c.t.Helper()
	s, err := closurestore.Open(c.t.Context(), unlocked{disk}, c.authority.Cluster, c.authority.Closure)
	if err != nil {
		c.t.Fatal(err)
	}
	at, ok, err := s.Current()
	for ok && err == nil {
		in := ckpt.Inputs{Authority: c.authority}
		var before closurestore.Checkpoint
		if ok = at.Manifest.Predecessor != nil; ok {
			if before, err = s.Checkpoint(c.t.Context(), *at.Manifest.Predecessor); err != nil {
				break
			}
			in.Predecessor = &before.Manifest
		}
		k := publishedCheckpoint{}
		if k.manifest, err = ckpt.VerifyObject(at.Object, at.Digest, in); err != nil {
			break
		}
		var raw []byte
		if raw, err = s.Get(c.t.Context(), k.manifest.Baseline); err != nil {
			break
		}
		var b baseline.Baseline
		if b, err = baseline.Decode(k.manifest, raw); err != nil {
			break
		}
		k.state, k.files, k.whole = b.State, b.Snapshot, b
		if b.Ranged() {
			if k.whole, k.state.Claims, err = readClaims(c.t.Context(), s, b); err != nil {
				break
			}
		}
		out, at = append(out, k), before
	}
	if err != nil {
		c.t.Fatal(err)
	}
	return out
}

// readClaims reads the claim artifacts that b names from s. The baseline that it returns
// has them in memory, so a test can restore it when s is gone.
func readClaims(ctx context.Context, s *closurestore.Store, b baseline.Baseline) (baseline.Baseline, []logicalview.Claim, error) {
	kept := map[string][]byte{}
	for _, r := range b.Ranges {
		raw, err := s.Get(ctx, r.Artifact)
		if err != nil {
			return b, nil, err
		}
		kept[r.Artifact.Name] = raw
	}
	b = b.ClaimsFrom(func(_ context.Context, ref record.ArtifactRef) ([]byte, error) { return kept[ref.Name], nil })
	var claims []logicalview.Claim
	err := b.EachClaim(ctx, func(claim logicalview.Claim) error { claims = append(claims, claim); return nil })
	return b, claims, err
}

// claims are A's resolved claims in the order of their slots.
func (c *clientWorld) claims() []logicalview.Claim {
	c.t.Helper()
	cl, err := c.nodes[roleA].r.roles.closureFor(c.nodes[roleA].r.hash)
	if err != nil {
		c.t.Fatal(err)
	}
	return bySlot(cl.view.Claims())
}

func bySlot(claims []logicalview.Claim) []logicalview.Claim {
	claims = slices.Clone(claims)
	slices.SortFunc(claims, func(x, y logicalview.Claim) int { return cmp.Compare(x.Stage.Slot.Serial, y.Stage.Slot.Serial) })
	return claims
}

// holds wants k to hold exactly the first K of ledger, each resolved, and to
// name no frame of a later slot and no archive.
func (c *clientWorld) holds(k publishedCheckpoint, ledger []logicalview.Claim) {
	c.t.Helper()
	claims := bySlot(k.state.Claims)
	if uint64(len(claims)) != k.serial() || len(ledger) < len(claims) || len(k.state.Handles) != 0 || len(k.manifest.Archive) != 0 || k.manifest.Promise != nil {
		c.t.Fatalf("checkpoint at %d: %d claims of %d, %d handles, %d archives", k.serial(), len(claims), len(ledger), len(k.state.Handles), len(k.manifest.Archive))
	}
	for i, claim := range claims {
		want := ledger[i]
		if claim.Evidence == nil || want.Evidence == nil || claim.Stage.Slot != want.Stage.Slot || claim.Stage.Claim != want.Stage.Claim ||
			claim.Evidence.Selected != want.Evidence.Selected || claim.Evidence.NoEffect != want.Evidence.NoEffect || !reflect.DeepEqual(claim.Stage.Operations, want.Stage.Operations) {
			c.t.Fatalf("checkpoint at %d: slot %d differs from A's ledger", k.serial(), i+1)
		}
	}
	if last := ledger[len(claims)-1].Evidence.Selected; k.manifest.Cut != last {
		c.t.Fatalf("checkpoint at %d names another cut than A's ledger", k.serial())
	}
	if len(k.manifest.Sources) != roles {
		c.t.Fatalf("checkpoint at %d lists %d streams", k.serial(), len(k.manifest.Sources))
	}
}

func (c *clientWorld) mustPass(p *checkpointer) {
	c.t.Helper()
	if err := p.pass(c.t.Context()); err != nil {
		c.t.Fatal(err)
	}
}

func stopProducer(t *testing.T, p *checkpointer) {
	t.Helper()
	p.cancel()
	if err := p.closeStore(); err != nil {
		t.Fatal(err)
	}
}

// A publishes at the newest slot, again only after enough new ones, and each
// checkpoint holds every claim. Below the bound the disk is not touched, and B
// and C never touch theirs.
func TestClientCheckpointPublishes(t *testing.T) {
	c := newClientWorld(t, 8000, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 3)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	c.mustPass(p)
	if files := diskFiles(t, disk); len(files) != 0 {
		t.Fatalf("%d files before a checkpoint is due", len(files))
	}
	c.writes(roleC, "three")
	for _, role := range []int{roleB, roleC} {
		c.mustPass(c.producerAt(role, untouchable{}, 1))
	}
	c.mustPass(p)
	files := diskFiles(t, disk)
	c.writes(roleB, "four")
	c.mustPass(p)
	if !maps.Equal(files, diskFiles(t, disk)) {
		t.Fatal("a checkpoint before enough new slots")
	}
	c.writes(roleC, "five")
	c.writes(roleC, "six")
	c.mustPass(p)
	chain := c.chain(disk.Simulator)
	if len(chain) != 2 || chain[0].serial() != 6 || chain[1].serial() != 3 {
		t.Fatalf("%d checkpoints", len(chain))
	}
	for _, k := range chain {
		c.holds(k, c.claims())
	}
}

// One failed step at every step of the second publication, live or with a power
// cut there that keeps a random part of what was not synced: the first or the
// second checkpoint is found and whole, writes go on, and a later pass publishes
// everything.
func TestClientCheckpointFailureAtEveryStep(t *testing.T) {
	for _, crash := range []bool{false, true} {
		t.Run(fmt.Sprint("crash ", crash), func(t *testing.T) {
			t.Parallel()
			steps := 0
			for clientFailAt(t, steps, crash) {
				steps++
			}
			if steps < 9 { // baseline, manifest and pointer: each created, written, synced, renamed
				t.Fatalf("only %d steps", steps)
			}
			t.Logf("%d steps", steps)
		})
	}
}

func clientFailAt(t *testing.T, k int, crash bool) bool {
	t.Helper()
	c := newClientWorld(t, 8100+uint64(k), time.Second)
	disk := newStoreDisk(t, vfs.Config{Seed: uint64(k), DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	p := c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleB, "two")
	seen := 0
	step := func(string) error {
		if seen++; seen > k && (crash || seen == k+1) { // after a power cut nothing works
			return errInjected
		}
		return nil
	}
	disk.step.Store(&step)
	err := p.pass(t.Context())
	disk.step.Store(nil)
	if seen <= k {
		if err != nil {
			t.Fatal(err)
		}
		stopProducer(t, p)
		return false
	}
	if err != nil && !errors.Is(err, errInjected) {
		t.Fatalf("step %d: %v", k, err)
	}
	c.writes(roleC, "three")
	if crash {
		disk.Crash()
		p = c.producerAt(roleA, disk, 1)
	}
	found := c.chain(disk.Simulator)
	if len(found) == 0 || found[0].serial() > 2 {
		t.Fatalf("step %d: %d checkpoints", k, len(found))
	}
	c.mustPass(p)
	stopProducer(t, p)
	after := c.chain(disk.Simulator)
	if after[0].serial() != 3 || len(after) != len(found)+1 {
		t.Fatalf("step %d: %d checkpoints, then %d", k, len(found), len(after))
	}
	for _, k := range after {
		c.holds(k, c.claims())
	}
	return true
}

// A producer that hangs at any step of its first pass, on its disk or right after
// it read the copies, keeps no client: writes and reads of both nodes go on
// meanwhile. The checkpoint that comes at last is whole.
func TestClientCheckpointHangs(t *testing.T) {
	const lanes = 4
	var steps atomic.Int64
	t.Run("steps", func(t *testing.T) {
		for lane := range lanes {
			t.Run(fmt.Sprint(lane), func(t *testing.T) {
				t.Parallel()
				for k := lane; clientHangAt(t, k); k += lanes {
					steps.Add(1)
				}
			})
		}
	})
	if n := steps.Load(); !t.Failed() && n < 14 { // the empty store, the question for a promise, and three files
		t.Fatalf("only %d steps", n)
	}
	t.Logf("%d steps", steps.Load())
}

// clientHangAt hangs the pass at its step k; false if it has no step k.
func clientHangAt(t *testing.T, k int) bool {
	t.Helper()
	c := newClientWorld(t, 8200+uint64(k), time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	hung, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	var seen atomic.Int64
	hang := func(string) error {
		if seen.Add(1) == int64(k+1) {
			close(hung)
			<-release
		}
		return nil
	}
	disk.step.Store(&hang)
	p.o.Promise = func(context.Context, record.NormalAuthority) (*record.NormalRef, error) { return nil, hang("") }
	passed := make(chan error, 1)
	go func() { passed <- p.pass(t.Context()) }()
	select {
	case <-hung:
	case err := <-passed:
		if err != nil {
			t.Fatal(err)
		}
		return false
	}
	failed := c.goOn()
	if len(passed) != 0 {
		t.Fatal("the pass did not hang")
	}
	free()
	if err := <-passed; err != nil || failed != "" {
		t.Fatalf("step %d: %v, %s", k, err, failed)
	}
	c.mustPass(p)
	for _, k := range c.chain(disk.Simulator) {
		c.holds(k, c.claims())
	}
	return true
}

// goOn writes and reads at B and at C, and says what failed, or that they wait.
func (c *clientWorld) goOn() string {
	done := make(chan string, 1)
	go func() { done <- c.writesAndReads() }()
	select {
	case failed := <-done:
		return failed
	case <-time.After(10 * time.Second):
		return "the clients wait"
	}
}

func (c *clientWorld) writesAndReads() string {
	for _, node := range []int{roleB, roleC} {
		for _, command := range []fsapi.Command{
			{Operation: fsapi.Create, Parent: c.rootOf(node), Name: fmt.Sprint("of ", node), Mode: 0o644, Flags: clientFlags},
			{Operation: fsapi.Getattr, Object: c.rootOf(node)},
		} {
			r, err := c.dispatch(node, command)
			if err != nil {
				return err.Error()
			}
			if out, err := r.Completion().Wait(c.t.Context()); err != nil || out.Code != fsapi.OK {
				return fmt.Sprintf("node %d, operation %d: %v, %v", node, command.Operation, out.Code, err)
			}
		}
	}
	return ""
}

func (c *clientWorld) rootOf(i int) fsapi.ObjectID {
	c.t.Helper()
	root, err := c.clients[i].Root()
	if err != nil {
		c.t.Fatal(err)
	}
	return root
}

// A full or broken disk fails every pass of the loop and no write. The loop
// reports it, and publishes once the disk works again. Close ends it.
func TestClientCheckpointBrokenDisk(t *testing.T) {
	for i, fault := range []error{syscall.ENOSPC, syscall.EIO} {
		t.Run(fault.Error(), func(t *testing.T) {
			t.Parallel()
			c := newClientWorld(t, 8300+uint64(i), time.Second)
			disk := newStoreDisk(t, vfs.Config{})
			broken := func(string) error { return fault }
			disk.step.Store(&broken)
			p := c.producerAt(roleA, disk, 1)
			var failed, good atomic.Int64
			go p.runBeside(p.ctx, func(err error) {
				if err == nil {
					good.Add(1)
				} else if failed.Add(1); !errors.Is(err, fault) {
					t.Errorf("reported %v", err)
				}
			})
			for n := range 6 {
				c.writes([]int{roleB, roleC}[n%2], fmt.Sprint(n))
			}
			c.until("three failures", func() bool { return failed.Load() >= 3 })
			disk.step.Store(nil)
			c.until("a checkpoint of everything", func() bool {
				p.mu.Lock()
				defer p.mu.Unlock()
				return p.obs.Published == 1 && p.obs.Err == nil && good.Load() > 0
			})
			if err := errors.Join(p.Close(), p.Close()); err != nil {
				t.Fatal(err)
			}
			if chain := c.chain(disk.Simulator); len(chain) != 1 || chain[0].serial() != 6 {
				t.Fatalf("%d checkpoints", len(chain))
			}
		})
	}
}

// After each failure that wrote something the loop waits twice as long, up to a
// bound; a good pass ends that.
func TestClientCheckpointBacksOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := newClientCheckpointer(&Replication{roles: &roleState{}}, ClientCheckpoints{Backend: untouchable{}, Space: roomy}, nil, noPromise)
		if err != nil {
			t.Fatal(err)
		}
		if p.o.Interval != defaultCheckpointInterval || p.slots != defaultClientCheckpointSlots {
			t.Fatalf("defaults %v, %d", p.o.Interval, p.slots)
		}
		start, passes := time.Now(), []time.Duration{}
		p.turn = func(context.Context) error {
			passes = append(passes, time.Since(start)/p.o.Interval)
			start = time.Now()
			if len(passes) == 9 {
				return nil
			}
			p.wrote = true
			return errInjected
		}
		go p.runBeside(p.ctx, nil)
		time.Sleep(400 * p.o.Interval)
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		if want := []time.Duration{1, 2, 4, 8, 16, 32, 64, 64, 64, 1, 2, 4, 8, 16, 32, 64}; !slices.Equal(passes, want) {
			t.Fatalf("pauses %v, want %v", passes, want)
		}
	})
}

// Two producers on one directory: the second one finds it locked and changes
// nothing, and takes over when the first is gone.
func TestClientCheckpointTwoProducers(t *testing.T) {
	c := newClientWorld(t, 8400, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	first, second := c.producerAt(roleA, disk, 1), c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.mustPass(first)
	files := diskFiles(t, disk)
	c.writes(roleB, "two")
	if err := second.pass(t.Context()); !errors.Is(err, vfs.ErrLocked) {
		t.Fatal(err)
	}
	if !maps.Equal(files, diskFiles(t, disk)) {
		t.Fatal("the second one changed the store")
	}
	c.mustPass(first)
	stopProducer(t, first)
	c.writes(roleC, "three")
	c.mustPass(second)
	stopProducer(t, second)
	if chain := c.chain(disk.Simulator); len(chain) != 3 || chain[0].serial() != 3 {
		t.Fatalf("%d checkpoints", len(chain))
	}
}

// What a power cut or a bad disk left of a store is either no checkpoint or
// recognised as damaged: the producer then refuses it, changes nothing, and
// writes go on. A temporary file is no checkpoint and no damage.
func TestClientCheckpointHalfWritten(t *testing.T) {
	c := newClientWorld(t, 8500, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.mustPass(p)
	stopProducer(t, p)
	c.writes(roleC, "two")
	whole := diskFiles(t, disk)
	damaged := 0
	for name, data := range whole {
		if strings.HasSuffix(name, "/") {
			continue
		}
		files := maps.Clone(whole)
		files[name] = data[:len(data)/2]
		half := &gcDisk{faultDisk: &faultDisk{Simulator: diskWith(t, files)}}
		p := c.producerAt(roleA, half, 1)
		if err := p.pass(t.Context()); !errors.Is(err, closurestore.ErrCorrupt) {
			t.Fatalf("half of %s: %v", name, err)
		}
		stopProducer(t, p)
		if !maps.Equal(files, diskFiles(t, half)) {
			t.Fatalf("half of %s: the producer changed the store", name)
		}
		damaged++
	}
	if damaged != 3 { // pointer, manifest, baseline
		t.Fatalf("%d files", damaged)
	}
	c.writes(roleB, "three")
	files := maps.Clone(whole)
	for name := range whole {
		if strings.HasSuffix(name, "/CURRENT") {
			files[strings.TrimSuffix(name, "CURRENT")+"tmp-0123456789abcdef"] = "half"
		}
	}
	left := &gcDisk{faultDisk: &faultDisk{Simulator: diskWith(t, files)}}
	p = c.producerAt(roleA, left, 1)
	defer stopProducer(t, p)
	c.mustPass(p)
	if chain := c.chain(left.Simulator); len(chain) != 2 || chain[0].serial() != 3 {
		t.Fatalf("%d checkpoints beside a temporary file", len(chain))
	}
}

// retire retires the claims of the slots from..to by hand, whatever a checkpoint holds. In
// a world with A's copies (copiesFor) the last pass may have done so itself, with all of
// them or none.
func (c *clientWorld) retire(from, to uint64) {
	c.t.Helper()
	ledger := c.claims()
	var claims []fsapi.UUID
	var through record.SelectedRef
	for _, claim := range ledger {
		if s := claim.Stage.Slot.Serial; s >= from && s <= to {
			claims, through = append(claims, claim.Stage.Claim), claim.Evidence.Selected
		}
	}
	if cl := c.closureOfA(); len(claims) == 0 && cl.view.Ledger().IDs >= int(to) && c.nodes[roleA].r.adminRetirement(nil).Through >= to {
		return
	}
	c.machine(func(cl *closure) {
		if err := errors.Join(cl.view.MarkBacking(c.t.Context(), through, false, []byte("installed")), cl.view.MarkBacking(c.t.Context(), through, true, []byte("durable")),
			cl.view.Retire(c.t.Context(), through, claims, []byte("replacement"))); err != nil {
			c.t.Fatal(err)
		}
	})
}

// A claim that the view retired stays in every later checkpoint: it is carried
// over from the one before. One that no checkpoint ever held refuses the next one.
func TestClientCheckpointCarriesRetiredClaims(t *testing.T) {
	c := newClientWorld(t, 8600, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	for _, name := range []string{"one", "two", "three"} {
		c.writes(roleC, name)
	}
	c.mustPass(p)
	ledger := c.claims()
	c.retire(1, 2)
	c.writes(roleB, "four")
	c.mustPass(p)
	c.retire(3, 3)
	c.writes(roleB, "five")
	c.mustPass(p)
	now := c.claims()
	ledger = append(ledger, now...)
	if len(now) != 2 || len(ledger) != 5 {
		t.Fatalf("the view has %d claims", len(now))
	}
	chain := c.chain(disk.Simulator)
	if len(chain) != 3 || chain[0].serial() != 5 {
		t.Fatalf("%d checkpoints", len(chain))
	}
	for _, k := range chain {
		c.holds(k, ledger)
	}
	c.retire(5, 5) // the checkpoint at 5 has it
	c.writes(roleC, "six")
	c.writes(roleC, "seven")
	c.retire(6, 6) // no checkpoint has it
	if err := p.pass(t.Context()); !errors.Is(err, errLedger) || !strings.Contains(err.Error(), "slot 6") {
		t.Fatalf("a claim that is nowhere: %v", err)
	}
	if after := c.chain(disk.Simulator); len(after) != 3 {
		t.Fatal("published without a claim")
	}
	c.writes(roleC, "eight")
	c.carriesOnlyRetired(p, chain[0])
}

// carriesOnlyRetired wants a claim of the checkpoint before only if the view says
// that it retired it, and none that contradicts the view's.
func (c *clientWorld) carriesOnlyRetired(p *checkpointer, last publishedCheckpoint) {
	c.t.Helper()
	current, _, err := p.store.Current()
	if err != nil {
		c.t.Fatal(err)
	}
	e, k := &checkpointEvidence{store: p.store, current: &current}, last.manifest.Cut
	state := last.state
	state.Claims = slices.DeleteFunc(slices.Clone(state.Claims), func(claim logicalview.Claim) bool { return claim.Stage.Slot.Serial == 1 })
	if whole, err := e.wholeLedger(c.t.Context(), state, k); err != nil || len(whole.Claims) != 5 {
		c.t.Fatalf("a retired claim: %v", err)
	}
	unknown := state
	unknown.Identities = nil
	if _, err := e.wholeLedger(c.t.Context(), unknown, k); !errors.Is(err, errLedger) {
		c.t.Fatalf("a claim that vanished without a retirement: %v", err)
	}
	state.Claims[0].Stage.Claim[0] ^= 1
	if _, err := e.wholeLedger(c.t.Context(), state, k); !errors.Is(err, errLedger) || !strings.Contains(err.Error(), "another claim") {
		c.t.Fatalf("another claim for the same slot: %v", err)
	}
}

// wholeLedger refuses every ledger that is not one resolved claim for each slot.
func TestClientCheckpointWholeLedger(t *testing.T) {
	c := newClientWorld(t, 8650, time.Second)
	for _, name := range []string{"one", "two", "three"} {
		c.writes(roleC, name)
	}
	ledger := c.claims()
	k := ledger[2].Evidence.Selected
	for name, edit := range map[string]func([]logicalview.Claim) []logicalview.Claim{
		"whole":           func(l []logicalview.Claim) []logicalview.Claim { return l },
		"one missing":     func(l []logicalview.Claim) []logicalview.Claim { return slices.Delete(l, 1, 2) },
		"last missing":    func(l []logicalview.Claim) []logicalview.Claim { return l[:2] },
		"one twice":       func(l []logicalview.Claim) []logicalview.Claim { return append(l, l[0]) },
		"one in doubt":    func(l []logicalview.Claim) []logicalview.Claim { l[1].Evidence = nil; return l },
		"above the cut":   func(l []logicalview.Claim) []logicalview.Claim { l[2].Stage.Slot.Serial = 4; return l },
		"another lineage": func(l []logicalview.Claim) []logicalview.Claim { l[0].Stage.Slot.Authority = record.Hash{9}; return l },
		"another cut": func(l []logicalview.Claim) []logicalview.Claim {
			e := *l[2].Evidence
			e.Selected.Certificate.SHA256 = record.Hash{9}
			l[2].Evidence = &e
			return l
		},
	} {
		state := logicalview.RecoveryState{Claims: edit(slices.Clone(ledger))}
		got, err := (&checkpointEvidence{}).wholeLedger(t.Context(), state, k)
		if (err == nil) != (name == "whole") || err != nil && !errors.Is(err, errLedger) || err == nil && len(got.Claims) != 3 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Behind a full queue the slot opens again in the step that published the one
// before. The cut is taken in between, whole and of the slot before, although
// nobody outside ever sees A without an open slot.
func TestClientCheckpointCutBetweenQueuedSlots(t *testing.T) {
	c := newClientWorld(t, 8700, 5*time.Second)
	gates := map[fsapi.UUID]chan struct{}{c.ac: make(chan struct{}), c.sessionOf(roleB): make(chan struct{})}
	openC, openB := sync.OnceFunc(func() { close(gates[c.ac]) }), sync.OnceFunc(func() { close(gates[c.sessionOf(roleB)]) })
	defer openB() // a failed test must not leave the world waiting
	defer openC()
	arrived := map[fsapi.UUID]chan struct{}{c.ac: make(chan struct{}), c.sessionOf(roleB): make(chan struct{})}
	c.net.lose.set(func(f transport.Frame) bool {
		if r, err := record.DecodeNormal(f.Body); err == nil {
			if _, choice := r.Payload.(record.OriginChoice); choice {
				close(arrived[f.Session])
				<-gates[f.Session]
			}
		}
		return false
	})
	of := func(node int, name string) *fsapi.Request {
		r, err := c.create(node, name)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := of(roleC, "first")
	<-arrived[c.ac] // C has its fragment on its disk, and its COMMIT is under way
	w := &cutWish{authority: c.authority, taken: make(chan clientCut, 1)}
	c.machine(func(cl *closure) {
		if err := w.take(t.Context(), cl); !errors.Is(err, errCutSlotOpen) {
			t.Errorf("a cut while a slot is open: %v", err)
		}
		cl.wish.Store(w)
	})
	second := of(roleB, "second")
	c.until("B's request", func() bool { return c.net.requestsSent() == 2 })
	openC()
	<-arrived[c.sessionOf(roleB)] // the next slot is open
	select {
	case cut := <-w.taken:
		if cut.Cut.Slot.Serial != 1 || len(cut.state.Claims) != 1 {
			t.Fatalf("cut at %d with %d claims", cut.Cut.Slot.Serial, len(cut.state.Claims))
		}
	default:
		t.Fatal("no cut between the two slots")
	}
	openB()
	if c.code(first) != fsapi.OK || c.code(second) != fsapi.OK {
		t.Fatal("the writes failed")
	}
}

// A view that takes no more mutations is still published whole. The log says how
// long A's stream lock was held for the look, and how long the rest took.
func TestClientCheckpointFullView(t *testing.T) {
	c := newClientWorld(t, 8720, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 16)
	defer stopProducer(t, p)
	n := 0
	for ; ; n++ {
		r, err := c.create([]int{roleB, roleC}[n%2], fmt.Sprint("a file with a longer name, number ", n))
		if err != nil {
			t.Fatal(err)
		}
		if code := c.code(r); code == fsapi.NoSpace {
			break
		} else if code != fsapi.OK || n > simLimits.Versions {
			t.Fatalf("mutation %d: %v", n, code)
		}
	}
	w := &cutWish{authority: c.authority, taken: make(chan clientCut, 1)}
	c.machine(func(cl *closure) {
		start := time.Now()
		if err := w.take(t.Context(), cl); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d slots: the look took %v", n, time.Since(start))
	})
	start := time.Now()
	c.mustPass(p)
	t.Logf("the pass took %v", time.Since(start))
	k := c.chain(disk.Simulator)[0]
	if c.holds(k, c.claims()); k.serial() != uint64(n) {
		t.Fatalf("checkpoint at %d of %d", k.serial(), n)
	}
}

// A holder that keeps the slot leaves no cut: the pass ends at its bound with the
// reason, and the write behind it is not touched.
func TestClientCheckpointBehindAnOpenSlot(t *testing.T) {
	c := newClientWorld(t, 8750, time.Second)
	p := c.producerAt(roleA, newStoreDisk(t, vfs.Config{}), 1)
	defer stopProducer(t, p)
	p.o.Drain = 30 * time.Millisecond
	c.writes(roleC, "one")
	gate, arrived := make(chan struct{}), make(chan struct{})
	open := sync.OnceFunc(func() { close(gate) })
	defer open()
	there := sync.OnceFunc(func() { close(arrived) })
	c.net.lose.set(func(f transport.Frame) bool {
		if r, err := record.DecodeNormal(f.Body); err == nil {
			if _, choice := r.Payload.(record.OriginChoice); choice {
				there()
				<-gate
			}
		}
		return false
	})
	r, err := c.create(roleC, "two")
	if err != nil {
		t.Fatal(err)
	}
	<-arrived
	if err := p.pass(t.Context()); !errors.Is(err, errCutSlotOpen) {
		t.Fatal(err)
	}
	c.machine(func(cl *closure) {
		if cl.wish.Load() != nil {
			t.Error("the ended pass still asks for a cut")
		}
	})
	open()
	if c.code(r) != fsapi.OK {
		t.Fatal("the write failed")
	}
	c.mustPass(p)
	// A handle, as a read holds it inside A, belongs to no checkpoint either.
	c.writes(roleC, "three")
	c.machine(func(cl *closure) {
		o, err := cl.view.Begin(t.Context())
		if err == nil {
			_, err = o.Open(t.Context(), c.rootOf(roleC), fsapi.OpenFlags{Access: fsapi.ReadOnly})
			err = errors.Join(err, o.Close())
		}
		if err != nil {
			t.Error(err)
		}
	})
	if err := p.pass(t.Context()); !errors.Is(err, errCutHandle) {
		t.Fatalf("with an open handle: %v", err)
	}
}

// A copy that is behind the cut refuses the checkpoint; frames of later slots do
// not count as covered.
func TestClientCheckpointCopies(t *testing.T) {
	c := newClientWorld(t, 8800, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.net.settle()
	files := diskFiles(t, c.disks[roleC])
	name := slices.Max(slices.DeleteFunc(slices.Collect(maps.Keys(files)), func(name string) bool { return !strings.HasSuffix(name, ".hfsn") }))
	last := files[name]
	delete(files, name)
	p.o.Streams = func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
		out, err := c.copies(ctx, a)
		if err != nil {
			return nil, err
		}
		out[1].Source, err = segment.OpenRollingOriginSource(ctx, diskWith(t, files), out[1].Stream, segment.OriginLimits{})
		return out, err
	}
	if err := p.pass(t.Context()); err == nil || len(c.chain(disk.Simulator)) != 0 {
		t.Fatalf("published over a copy that A does not have: %v", err)
	} else {
		t.Log(err)
	}
	// The frame that A still lacks arrives while the pass waits for it.
	p.o.Streams = func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
		out, err := c.copies(ctx, a)
		if err != nil {
			return nil, err
		}
		late, err := segment.OpenRollingOriginSource(ctx, diskWith(t, files), out[1].Stream, segment.OriginLimits{})
		out[1].Source = &lateCopy{OriginSource: late, frame: last}
		return out, err
	}
	c.mustPass(p)
	if k := c.chain(disk.Simulator); len(k) != 1 {
		t.Fatalf("%d checkpoints", len(k))
	}
	c.coversOnlyItsCut(p, disk)
}

// coversOnlyItsCut lets C go on between the cut and the read of its copy: the
// frames after the cut belong to no slot of the checkpoint, so it leaves them out.
func (c *clientWorld) coversOnlyItsCut(p *checkpointer, disk *gcDisk) {
	t := c.t
	t.Helper()
	c.writes(roleC, "more")
	more := true
	p.o.Streams = func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
		out, err := c.copies(ctx, a)
		out[1].Source = growingCopy{out[1].Source, func() {
			if more {
				more = false
				c.writes(roleC, "meanwhile")
			}
		}}
		return out, err
	}
	c.mustPass(p)
	k := c.chain(disk.Simulator)[0]
	c.holds(k, c.claims())
	if k.serial() != 2 || len(k.manifest.Slots) != 1 || more {
		t.Fatalf("checkpoint at %d lists %d slots", k.serial(), len(k.manifest.Slots))
	}
	of := c.nodes[roleC].launch.Node
	i := slices.IndexFunc(k.manifest.Sources, func(s record.SourceCut) bool { return s.Stream.Origin == of })
	copies, err := c.copies(t.Context(), c.authority)
	if err != nil {
		t.Fatal(err)
	}
	if end := nextSeqOf(copies[1].Source); k.manifest.Sources[i].Through+1 >= end {
		t.Fatalf("the checkpoint at 2 covers C's stream to %d of %d", k.manifest.Sources[i].Through, end-1)
	}
}

// lateCopy gets its last frame when it is looked at a second time.
type lateCopy struct {
	*segment.OriginSource
	frame string
	looks int
}

func (l *lateCopy) Instances() []segment.OriginInstance {
	if l.looks++; l.looks == 2 {
		_, _ = l.Append(context.Background(), []byte(l.frame)) // a failure leaves the copy short
	}
	return l.OriginSource.Instances()
}

// growingCopy gets more frames right before it is read.
type growingCopy struct {
	CheckpointSource
	grow func()
}

func (g growingCopy) Cursor(ctx context.Context, after *record.NormalRef) (*segment.OriginCursor, error) {
	g.grow()
	return g.CheckpointSource.Cursor(ctx, after)
}

func nextSeqOf(s CheckpointSource) uint64 {
	in := s.Instances()
	return in[len(in)-1].Last + 1
}

// A promise in the lineage refuses the checkpoint, as this node cannot name it.
func TestClientCheckpointPromised(t *testing.T) {
	p := newPartnerWorld(t)
	n := &Node{promises: p.promises}
	if ref, err := n.unpromised(t.Context(), p.authority); ref != nil || err != nil {
		t.Fatal(ref, err)
	}
	p.promise(t.Context())
	if _, err := n.unpromised(t.Context(), p.authority); !errors.Is(err, errPromised) {
		t.Fatal(err)
	}
	c := newClientWorld(t, 8850, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	producer := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, producer)
	producer.o.Promise = func(context.Context, record.NormalAuthority) (*record.NormalRef, error) { return nil, errPromised }
	c.writes(roleC, "one")
	if err := producer.pass(t.Context()); !errors.Is(err, errPromised) || len(c.chain(disk.Simulator)) != 0 {
		t.Fatal(err)
	}
}

// The inventory is A's copies and its earlier own streams, or a refusal.
func TestCatchUpInventory(t *testing.T) {
	c := newCatchUpWorld(t, 8900)
	s := c.svc[roleA]
	c.openAll()
	c.write(roleB, 2)
	c.write(roleC, 3)
	c.until("the copies at A", func() bool { return c.through(roleB, roleA) >= 2 && c.through(roleC, roleA) >= 3 })
	out, err := s.inventory()
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []int{roleB, roleC} {
		of := c.own(role).Stream()
		if i := slices.IndexFunc(out, func(s CheckpointStream) bool { return s.Stream == of }); i < 0 || nextSeqOf(out[i].Source) < 3 {
			t.Fatalf("no copy of node %d", role)
		}
	}
	round := s.current()
	round.earlier = append(round.earlier, c.own(roleA))
	if more, err := s.inventory(); err != nil || len(more) != len(out)+1 {
		t.Fatalf("with an earlier own stream: %d, %v", len(more), err)
	}
	round.unknown = errInjected
	if _, err := s.inventory(); !errors.Is(err, errInjected) {
		t.Fatalf("an unknown earlier stream: %v", err)
	}
	round.unknown = nil
	round.generation++
	if _, err := s.inventory(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("the round of another install: %v", err)
	}
	round.generation--
}

// What cannot run is refused at the start.
func TestStartClientCheckpointsRefuses(t *testing.T) {
	c := newClientWorld(t, 8950, time.Second)
	start := func(n *Node, edit func(*ReplicationConfig)) error {
		cfg := ReplicationConfig{Client: &ClientOptions{Checkpoints: &ClientCheckpoints{Backend: untouchable{}, Space: roomy, Interval: time.Hour}}, Promises: &PromiseOptions{}}
		edit(&cfg)
		return n.startCheckpoints(cfg)
	}
	for name, edit := range map[string]func(*ReplicationConfig){
		"no promise floor":   func(r *ReplicationConfig) { r.Promises = nil },
		"the gated producer": func(r *ReplicationConfig) { r.Checkpoints = &CheckpointOptions{} },
		"no backend":         func(r *ReplicationConfig) { r.Client.Checkpoints.Backend = nil },
		"no space":           func(r *ReplicationConfig) { r.Client.Checkpoints.Space = nil },
		"negative interval":  func(r *ReplicationConfig) { r.Client.Checkpoints.Interval = -1 },
	} {
		if n := (&Node{repl: c.nodes[roleA].r}); start(n, edit) == nil || n.checkpoints != nil {
			t.Errorf("%s: accepted", name)
		}
	}
	n := &Node{repl: c.nodes[roleA].r}
	if err := start(n, func(*ReplicationConfig) {}); err != nil || n.checkpoints == nil || len(n.services) != 1 {
		t.Fatalf("not started: %v", err)
	}
	if n.CheckpointCapturer(1) != nil {
		t.Fatal("a barrier would capture without a gate")
	}
	if _, err := n.checkpoints.o.Streams(t.Context(), c.authority); !errors.Is(err, ErrNotReady) {
		t.Fatalf("an inventory without the catch-up: %v", err)
	}
	if err := n.checkpoints.Close(); err != nil {
		t.Fatal(err)
	}
}
