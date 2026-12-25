package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review of 9d5 slice 6c5d: a model of its own. Every disk of the cluster can fail: the
// journals of A, B and C, A's copies and A's store. One counter runs over the steps of all of
// them, and at one step the power goes everywhere. Then each disk is read alone, file by
// file, without the code that wrote it, and held to what went over the wire.

// r9Power decides about each changing step of every disk.
type r9Power struct {
	mu     sync.Mutex
	step   int
	off    int              // the power goes at this step; 0: at the end of the history
	faults map[int]error    // single failures
	hurt   map[string]error // the disks that had one

	journals bool // the journals of A, B and C have single failures too

	lose atomic.Pointer[func(transport.Frame) bool] // memNet.lose of this moment
}

// loses loses every envelope of session from the k-th on.
func (p *r9Power) loses(session fsapi.UUID, k int64) {
	var count atomic.Int64
	lose := func(f transport.Frame) bool { return f.Session == session && count.Add(1) >= k }
	p.lose.Store(&lose)
}

func (p *r9Power) hook(disk string) *func(string) error {
	fail := func(string) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.step++
		if p.off > 0 && p.step >= p.off {
			return errInjected
		}
		// A journal takes nothing after a failure, so most of them get none.
		journal := len(disk) == 1
		if err := p.faults[p.step]; err != nil && (!journal || p.journals) {
			p.hurt[disk] = err
			return err
		}
		return nil
	}
	return &fail
}

func (p *r9Power) gone() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.off > 0 && p.step >= p.off
}

func (p *r9Power) wounded(disk string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hurt[disk] != nil
}

// r9World is newClientWorldLimited with journals on disks that can fail.
func r9World(t *testing.T, seed uint64, power *r9Power) (*retireWorld, [roles]*gcDisk) {
	t.Helper()
	c, disks := &clientWorld{}, [roles]*gcDisk{}
	loss := func(n uint64) vfs.Config {
		return vfs.Config{Seed: seed*8 + n, DataLoss: vfs.Random, NamespaceLoss: vfs.Random}
	}
	options := ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}
	c.simWorld, c.net = newCarrierWorldWith(t, seed, true, func(i int, rc *RoleConfig) {
		carrier := rc.Carrier.(*SessionCarrier)
		disks[i] = newStoreDisk(t, loss(uint64(i)))
		rc.Journals, c.disks[i] = SegmentJournals{Backend: disks[i]}, disks[i]
		rc.Limits = ledgerLimits(1000)
		rc.Committed = EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}
		n := &Node{repl: carrier.repl, carrier: carrier}
		cfg, err := n.prepareClient(ReplicationConfig{Roles: rc, Carrier: &CarrierOptions{}, Client: &options})
		if err != nil {
			t.Fatal(err)
		}
		*rc = *cfg.Roles
		carrier.planner, carrier.observe = cfg.Carrier.Planner, cfg.Carrier.Observe
		c.hosts[i] = n
	})
	c.net.lose.set(func(f transport.Frame) bool {
		lose := power.lose.Load()
		return lose != nil && (*lose)(f)
	})
	c.install()
	for i, n := range c.hosts {
		n.journal = c.disks[i]
		if err := n.refuseEarlierData(t.Context(), c.authority); err != nil {
			t.Fatal(err)
		}
		n.startClient()
		c.clients[i] = n.client
		t.Cleanup(func() { _ = n.client.Close() })
	}
	c.net.open(roleA, roleB)
	c.net.open(roleA, roleC)
	w := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, loss(5))}, every: 1 + seed%4}
	w.copies = &releaseWorld{clientWorld: c, disk: newStoreDisk(t, loss(6))}
	w.copies.reopen()
	w.copies.asInventory()
	w.r9Producer()
	for i, name := range []string{"A", "B", "C"} {
		disks[i].step.Store(power.hook(name))
	}
	w.disk.step.Store(power.hook("store"))
	w.copies.disk.step.Store(power.hook("copies"))
	return w, disks
}

// r9Producer is a new producer. A slot that a dead journal leaves open costs it no 2 s.
func (w *retireWorld) r9Producer() {
	w.p = w.producerAt(roleA, w.disk, w.every)
	w.p.o.Drain = 60 * time.Millisecond
}

type r9Tally struct{ retired, acked, crashes, doubt, faults, slots, kept, declined atomic.Int64 }

func TestR9d56c5dEveryDiskAlone(t *testing.T) {
	var tally r9Tally
	const seeds = 100 // about 30 s; the review ran 400, also with -race
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(seeds) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				r9History(t, 51000+seed, &tally, 1)
			})
		}
	})
	t.Logf("%d histories: %d slots, %d retired, %d without effect, %d acknowledged, %d in doubt or refused, %d faults, %d power losses in a step, %d turns kept", seeds, tally.slots.Load(),
		tally.retired.Load(), tally.declined.Load(), tally.acked.Load(), tally.doubt.Load(), tally.faults.Load(), tally.crashes.Load(), tally.kept.Load())
	if tally.retired.Load() < 4*seeds || tally.faults.Load() < seeds/4 || tally.crashes.Load() < seeds/8 {
		t.Error("the model exercises too little")
	}
}

type r9Write struct {
	name, data string
}

// r9History is one history, longer by a factor of longer, and returns the world as it is then.
func r9History(t *testing.T, seed uint64, tally *r9Tally, longer int) *retireWorld {
	rng := rand.New(rand.NewPCG(seed, 5))
	power := &r9Power{faults: map[int]error{}, hurt: map[string]error{}}
	w, disks := r9World(t, seed, power)
	power.mu.Lock()
	base := power.step
	if rng.IntN(3) > 0 {
		power.off = base + 1 + rng.IntN(1500)*longer
	}
	power.journals = rng.IntN(5) == 0
	for range rng.IntN(9) {
		power.faults[base+1+rng.IntN(1200)*longer] = []error{errInjected, syscall.ENOSPC, syscall.EIO}[rng.IntN(3)]
	}
	power.mu.Unlock()
	var acked []r9Write
	files := map[string]fsapi.ObjectID{}
	for n := range (24 + rng.IntN(30)) * longer {
		if power.gone() {
			break
		}
		switch k := rng.IntN(20); {
		case k < 9:
			i := []int{roleB, roleC}[rng.IntN(2)]
			if power.wounded("A") || power.wounded([]string{"A", "B", "C"}[i]) {
				continue // its journal takes nothing any more
			}
			command := fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(i), Name: fmt.Sprint("file ", n), Mode: 0o644, Flags: clientFlags}
			name, data := command.Name, ""
			if len(files) > 0 && rng.IntN(2) == 0 {
				names := slices.Sorted(maps.Keys(files))
				name = names[rng.IntN(len(names))]
				data = fmt.Sprintf("write %03d", n)
				command = fsapi.Command{Operation: fsapi.Write, Object: files[name], Data: []byte(data)}
			}
			lossy := rng.IntN(5) == 0
			if lossy { // the holder is lost at one of its messages
				power.loses(w.sessionOf(i), 1+rng.Int64N(9))
			}
			result, ok := w.r9Try(i, command)
			power.lose.Store(nil)
			if lossy || !ok {
				w.away(i, w.sessionOf(i))
				w.net.settle()
				if power.gone() || power.wounded("A") || power.wounded([]string{"A", "B", "C"}[i]) {
					continue
				}
				w.net.open(roleA, i)
				w.net.settle()
				time.Sleep(testHolderWait / 4)
			}
			if ok && result.Code == fsapi.OK {
				acked = append(acked, r9Write{name, data})
				if data == "" {
					files[name] = result.Attr.Object
				}
			} else {
				tally.doubt.Add(1)
			}
		case k < 13:
			i := []int{roleB, roleC}[rng.IntN(2)]
			var last *record.NormalRef
			if frames := w.copies.journal(i); len(frames) > 0 && rng.IntN(3) == 0 {
				ref, err := record.NormalReference(frames[rng.IntN(len(frames))])
				if err != nil {
					t.Fatal(err)
				}
				last = &ref
			}
			_ = w.copies.feed(i, last)
		case k < 18:
			w.r9Pass(tally)
		case k == 18:
			if !power.gone() {
				w.p.cancel()
				_ = w.p.closeStore()
				w.r9Producer()
			}
		default:
			if !power.gone() && power.wounded("copies") {
				w.r9Reopen()
			}
		}
		w.r9AllOrNone()
	}
	if !power.gone() { // most of what is left goes now
		if power.wounded("copies") {
			w.r9Reopen()
		}
		_, _ = w.copies.feed(roleB, nil), w.copies.feed(roleC, nil)
		w.r9Pass(tally)
		w.r9Pass(tally)
	}
	if power.gone() {
		tally.crashes.Add(1)
	}
	tally.faults.Add(int64(len(power.hurt)))
	w.net.settle()
	w.r9Judge(disks, acked, tally)
	return w
}

// r9Try gives up after a while: nobody ends the wait for a slot whose disk failed.
func (w *retireWorld) r9Try(i int, command fsapi.Command) (fsapi.Result, bool) {
	r, err := w.dispatch(i, command)
	if err != nil {
		return fsapi.Result{}, false
	}
	ctx, cancel := context.WithTimeout(w.t.Context(), 250*time.Millisecond)
	defer cancel()
	result, err := r.Completion().Wait(ctx)
	return result, err == nil
}

func (w *retireWorld) r9Pass(tally *r9Tally) {
	w.t.Helper()
	w.notes()
	err := w.p.pass(w.t.Context())
	if errors.Is(err, errContradiction) {
		w.t.Fatal(err)
	}
	if w.p.observed().Kept != nil {
		tally.kept.Add(1)
	}
}

// r9Reopen is a new round of the catch-up. It may fail on the same disk again.
func (w *retireWorld) r9Reopen() {
	had := w.copies.disk.step.Swap(nil)
	w.copies.reopen()
	w.copies.disk.step.Store(had)
}

// r9AllOrNone wants the live claims to have no hole: a turn takes all up to its cut.
func (w *retireWorld) r9AllOrNone() {
	w.t.Helper()
	w.notes()
	live := w.live()
	for i, serial := range live {
		if serial != live[0]+uint64(i) {
			w.t.Fatalf("claims of %v are left", live)
		}
	}
}

// r9OnDisk are the frames on a disk, each in a file of its own, whatever its name.
func r9OnDisk(t *testing.T, disk *gcDisk) map[record.NormalRef]bool {
	t.Helper()
	found := map[record.NormalRef]bool{}
	for name, data := range diskFiles(t, disk.Simulator) {
		if ref, err := record.NormalReference([]byte(data)); err == nil && strings.HasSuffix(name, ".hfsn") {
			found[ref] = true
		}
	}
	return found
}

func (w *retireWorld) r9Judge(disks [roles]*gcDisk, acked []r9Write, tally *r9Tally) {
	t := w.t
	t.Helper()
	live, ledger := w.live(), w.everyClaim()
	through := uint64(len(ledger))
	if len(live) > 0 {
		through = live[0] - 1
	}
	for i, claim := range ledger {
		if claim.Stage.Slot.Serial != uint64(i+1) {
			t.Fatalf("the test did not see slot %d", i+1)
		}
	}
	if _, says, _ := w.status(); says != through {
		t.Errorf("the status says %d, and %d are gone", says, through)
	}
	w.p.cancel()
	_ = w.p.closeStore()
	for _, d := range append(disks[:], w.disk, w.copies.disk) {
		d.step.Store(nil)
		d.Crash()
	}
	onStore, copies := w.disk, r9OnDisk(t, w.copies.disk)
	var own [roles]map[record.NormalRef]bool
	for i, d := range disks {
		own[i] = r9OnDisk(t, d)
	}
	sent := map[uint64]int{}
	for _, i := range []int{roleB, roleC} {
		for _, f := range w.r9Sent(i, roleA) {
			slot, err := originSlot(f.Body)
			if err != nil || slot.Serial == 0 || slot.Serial > through {
				continue
			}
			ref, _ := record.NormalReference(f.Body)
			sent[slot.Serial]++
			if !own[i][ref] {
				t.Errorf("slot %d is retired, and frame %d is not on its origin's disk", slot.Serial, ref.Sequence)
			}
			if !copies[ref] {
				t.Errorf("slot %d is retired, and frame %d is not on A's disk", slot.Serial, ref.Sequence)
			}
		}
		for _, f := range w.r9Sent(roleA, i) {
			slot, err := originSlot(f.Body)
			if err != nil || slot.Serial == 0 || slot.Serial > through {
				continue
			}
			if ref, _ := record.NormalReference(f.Body); ref.Stream.Origin == w.nodes[roleA].launch.Node && !own[roleA][ref] {
				t.Errorf("slot %d is retired, and A's own frame %d (kind %d) is not on its disk", slot.Serial, ref.Sequence, ref.Kind)
			}
		}
	}
	for serial := uint64(1); serial <= through; serial++ {
		if sent[serial] < 2 {
			t.Errorf("slot %d: %d frames", serial, sent[serial])
		}
	}
	names := map[fsapi.ObjectID]string{}
	replay := func(claims []logicalview.Claim) (files map[string]string, done []r9Write) {
		files = map[string]string{}
		for _, claim := range claims {
			if claim.Evidence == nil || claim.Evidence.NoEffect {
				continue
			}
			op := claim.Stage.Operations[0]
			if len(op.Entries) > 0 {
				name := op.Entries[0].After.Name
				names[*op.Entries[0].After.Target] = name
				files[name] = ""
				done = append(done, r9Write{name, ""})
			} else {
				files[names[op.Object]] = string(op.Data)
				done = append(done, r9Write{names[op.Object], string(op.Data)})
			}
		}
		return files, done
	}
	if _, done := replay(ledger); true {
		at := 0
		for _, a := range acked { // in this order, each once
			for at < len(done) && done[at] != a {
				at++
			}
			if at++; at > len(done) {
				t.Fatalf("%v was acknowledged and is in no slot", a)
			}
		}
	}
	tally.slots.Add(int64(len(ledger)))
	tally.acked.Add(int64(len(acked)))
	if through == 0 {
		return
	}
	tally.retired.Add(int64(through))
	w.disk = onStore
	k := w.newest()
	if k.serial() < through {
		t.Fatalf("retired up to %d, and the checkpoint on the disk ends at %d", through, k.serial())
	}
	for i, claim := range bySlot(k.state.Claims) {
		there, err := baseline.ClaimHash(claim)
		mine, err2 := baseline.ClaimHash(ledger[i])
		if err != nil || err2 != nil || there != mine {
			t.Errorf("slot %d: another claim on the disk: %v", i+1, errors.Join(err, err2))
		}
		if claim.Evidence.NoEffect {
			tally.declined.Add(1)
		}
	}
	want, _ := replay(ledger[:k.serial()])
	got := map[string]string{}
	for i, payload := range k.files.Image.Payloads {
		if name := names[payload.Object]; name != "" {
			got[name] = string(k.files.Data[i])
		}
	}
	for name, data := range want {
		if got[name] != data {
			t.Errorf("%q in the checkpoint at %d is %q, want %q", name, k.serial(), got[name], data)
		}
	}
	if len(k.state.Claims) != int(k.serial()) || !slices.IsSortedFunc(bySlot(k.state.Claims), func(a, b logicalview.Claim) int { return int(a.Stage.Slot.Serial) - int(b.Stage.Slot.Serial) }) {
		t.Errorf("%d claims at %d", len(k.state.Claims), k.serial())
	}
}
