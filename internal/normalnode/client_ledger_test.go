package normalnode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c3: A's permanent ledger under clients that come back, lost messages
// and a killed A.

// ledgerLimits are simLimits with a permanent ledger of n entries.
func ledgerLimits(n int) logicalview.Limits {
	l := simLimits
	l.Ledger = n
	return l
}

// newLedgerWorld is a client world whose A has a permanent ledger of n entries.
func newLedgerWorld(t *testing.T, seed uint64, n int, edit ...func(*RoleConfig)) *clientWorld {
	t.Helper()
	return newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, ledgerLimits(n), edit...)
}

func (c *clientWorld) use() logicalview.LedgerUse {
	c.t.Helper()
	u, _, ok := c.nodes[roleA].r.Ledger()
	if !ok {
		c.t.Fatal("A has no permanent ledger")
	}
	return u
}

// done runs command at node i and returns its result.
func (c *clientWorld) done(i int, command fsapi.Command) fsapi.Result {
	c.t.Helper()
	r, err := c.dispatch(i, command)
	if err != nil {
		c.t.Fatal(err)
	}
	_ = c.code(r) // the result has it too
	result, err := r.Completion().Wait(c.t.Context())
	if err != nil {
		c.t.Fatal(err)
	}
	return result
}

func (c *clientWorld) file(i int, name string) fsapi.ObjectID {
	c.t.Helper()
	result := c.done(i, fsapi.Command{Operation: fsapi.Create, Parent: c.rootOf(i), Name: name, Mode: 0o644, Flags: clientFlags})
	if result.Code != fsapi.OK {
		c.t.Fatalf("%q: %v", name, result.Code)
	}
	return result.Attr.Object
}

// enters wants A's ledger to have exactly the operations and objects of the granted
// slots, beside the root: no refused request, and none that is missing.
func (c *clientWorld) enters() {
	c.t.Helper()
	var state logicalview.RecoveryState
	var raw bytes.Buffer
	cl := c.closureOfA()
	if err := errors.Join(cl.view.WriteRecovery(c.t.Context(), &raw), json.Unmarshal(raw.Bytes(), &state)); err != nil {
		c.t.Fatal(err)
	}
	granted, objects, declined := map[fsapi.UUID]bool{}, map[fsapi.ObjectID]fsapi.UUID{}, 0
	for _, claim := range c.everyClaim() {
		granted[claim.Stage.Claim] = true
		if claim.Evidence != nil && claim.Evidence.NoEffect {
			declined++
		}
		for _, change := range claim.Stage.Operations[0].Objects {
			if change.Before == 0 {
				objects[change.After.Attr.Object] = claim.Stage.Claim
			}
		}
	}
	if len(state.Identities) != len(granted) || len(state.Allocations) != len(objects) || len(state.Used) != len(objects)+1 {
		c.t.Errorf("%d IDs of %d slots, %d and %d objects of %d", len(state.Identities), len(granted), len(state.Allocations), len(state.Used), len(objects))
	}
	for _, id := range state.Identities {
		if !granted[id.ID] || !errors.Is(cl.view.AskLedger(id.ID), fsapi.Stale) {
			c.t.Errorf("%v has no slot, or is not known", id.ID)
		}
	}
	for _, a := range state.Allocations {
		if objects[a.Object] != a.Claim {
			c.t.Errorf("%v was allocated by %v, not %v", a.Object, objects[a.Object], a.Claim)
		}
	}
	if u := cl.view.Ledger(); u.WithoutEffect != declined {
		c.t.Errorf("%+v, but %d slots were declined", u, declined)
	}
}

// One client that retries for ever on a full volume (D2). Its refused writes use up no
// entry, so a write that fits still succeeds. Without the key they use up the 128 of
// today, and nothing can be written any more.
func TestLedgerRetriesOnAFullVolume(t *testing.T) {
	const retries = 3 * 128
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			t.Parallel()
			limits := simLimits
			if on {
				limits = ledgerLimits(256)
			}
			c := newClientWorldLimited(t, 9100, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: on}, limits)
			object := c.file(roleC, "file")
			large := fsapi.Command{Operation: fsapi.Write, Object: object, Data: make([]byte, 16<<10)}
			for ; c.done(roleC, large).Code == fsapi.OK; large.Offset += 16 << 10 {
			}
			slots := c.published()
			for n := range retries {
				if code := c.done(roleC, large).Code; code != fsapi.NoSpace {
					t.Fatalf("retry %d: %v", n, code)
				}
				if r, err := c.create(roleC, "file"); err != nil || c.code(r) == fsapi.OK {
					t.Fatalf("retry %d: a second file of the name, %v", n, err)
				}
			}
			small := fsapi.Command{Operation: fsapi.Write, Object: object, Data: []byte("fits")}
			if code := c.done(roleB, small).Code; (code == fsapi.OK) != on || !on && code != fsapi.NoSpace {
				t.Fatalf("a write that fits: %v", code)
			}
			if !on {
				return
			}
			c.enters()
			if u := c.use(); u.IDs != int(slots)+1 {
				t.Fatalf("%d slots, %+v", slots, u)
			}
		})
	}
}

// A view that takes no more mutations refuses without an entry too.
func TestLedgerRetriesOnAFullView(t *testing.T) {
	c := newLedgerWorld(t, 9105, 256)
	for n := 0; ; n++ {
		r, err := c.create(roleC, fmt.Sprint(n))
		if err != nil {
			t.Fatal(err)
		}
		if code := c.code(r); code == fsapi.NoSpace {
			break
		} else if code != fsapi.OK || n > simLimits.Versions {
			t.Fatalf("mutation %d: %v", n, code)
		}
	}
	before := c.use()
	for n := range 40 {
		if r, err := c.create(roleB, fmt.Sprint("more ", n)); err != nil || c.code(r) != fsapi.NoSpace {
			t.Fatal("the view has no limit")
		}
	}
	if c.use() != before {
		t.Fatalf("%+v, before %+v", c.use(), before)
	}
	c.enters()
}

// The ledger fills up while both nodes read. Every write is refused then, for ever, and
// costs nothing more; the reads go on, and the status says what it is.
func TestLedgerFullWhileReadsGoOn(t *testing.T) {
	const limit = 10
	c := newLedgerWorld(t, 9110, limit)
	object := c.file(roleC, "file")
	var stop atomic.Bool
	var reads [roles]atomic.Int64
	var readers sync.WaitGroup
	for _, i := range []int{roleB, roleC} {
		readers.Go(func() {
			for !stop.Load() {
				r, err := c.dispatch(i, fsapi.Command{Operation: fsapi.Read, Object: object, Size: 64})
				if err != nil {
					t.Errorf("node %d: %v", i, err)
					return
				}
				if result, err := r.Completion().Wait(t.Context()); err != nil || result.Code != fsapi.OK {
					t.Errorf("node %d reads: %v, %v", i, result.Code, err)
					return
				}
				reads[i].Add(1)
			}
		})
	}
	write := func(n int) fsapi.Errno {
		return c.done([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: object, Data: []byte(fmt.Sprintf("write %02d", n))}).Code
	}
	want := map[int]string{1: "OK", 8: "OK", 9: "WARNING(ledger)", 10: "STOPPED(ledger-full)"}
	for n := 1; n <= limit; n++ {
		if state, ok := want[n]; ok && LedgerState(c.use()) != state {
			t.Fatalf("%+v: %s, want %s", c.use(), LedgerState(c.use()), state)
		}
		if n < limit {
			if code := write(n); code != fsapi.OK {
				t.Fatalf("write %d: %v", n, code)
			}
		}
	}
	for n := range 100 {
		if code := write(n); code != fsapi.NoSpace {
			t.Fatalf("with a full ledger: %v", code)
		}
	}
	missing := fsapi.Command{Operation: fsapi.Write, Object: fsapi.ObjectID{Home: object.Home, Allocation: id(210)}, Data: []byte("x")}
	if code := c.done(roleC, missing).Code; code != fsapi.NoSpace {
		t.Fatalf("the ledger is not asked before the file: %v", code)
	}
	now := [roles]int64{roleB: reads[roleB].Load(), roleC: reads[roleC].Load()}
	c.until("both read on", func() bool { return reads[roleB].Load() > now[roleB]+5 && reads[roleC].Load() > now[roleC]+5 })
	stop.Store(true)
	readers.Wait()
	if got := c.done(roleB, fsapi.Command{Operation: fsapi.Read, Object: object, Size: 64}); string(got.Data) != "write 09" {
		t.Fatalf("%q", got.Data)
	}
	c.enters()
	if a := c.nodes[roleA].r.adminLedger(); a == nil || a.State != "STOPPED(ledger-full)" || a.IDs != limit || a.Percent != 100 || c.nodes[roleB].r.adminLedger() != nil {
		t.Fatalf("status %+v", a)
	}
}

// C loses its session at every message of a create. Whatever becomes of the slot, the
// ledger has its ID exactly if A granted it, and a declined one is counted.
func TestLedgerSessionLostAtEveryMessage(t *testing.T) {
	total := messages(t, 9119)
	declined := 0
	for k := int64(1); k <= total+1; k++ {
		c := newLedgerWorld(t, 9120+uint64(k), 64)
		session := c.ac
		c.cutAt(k)
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		c.net.settle()
		if k <= total { // the cut is for this session alone
			c.away(roleC, session)
			c.net.settle()
			c.net.open(roleA, roleC)
		}
		_ = c.code(r) // whatever became of it
		c.until("the slot ends", c.quiescent)
		c.writes(roleB, "after")
		c.enters()
		declined += c.use().WithoutEffect
	}
	if declined == 0 {
		t.Error("no slot was ever declined")
	}
}

// A is killed at every step of a publication. What stands on the disk then, opened as a
// view, knows every ID and object up to its cut, those of retired claims too, and
// refuses each. It does not know the later ones: whoever opens it (6e) must enter them
// from the frames.
func TestLedgerKilledAtEveryStep(t *testing.T) {
	steps := 0
	for ledgerKilledAt(t, steps) {
		steps++
	}
	if steps < 9 {
		t.Fatalf("only %d steps", steps)
	}
}

func ledgerKilledAt(t *testing.T, k int) bool {
	t.Helper()
	c := newLedgerWorld(t, 9150+uint64(k), 64)
	disk := newStoreDisk(t, vfs.Config{Seed: uint64(k), DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	p := c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	c.mustPass(p)
	ledger := c.claims()
	c.retire(1, 1)
	c.writes(roleB, "three")
	ledger = append(ledger[:1:1], c.claims()...)
	seen := 0
	step := func(string) error {
		if seen++; seen > k {
			return errInjected
		}
		return nil
	}
	disk.step.Store(&step)
	err := p.pass(t.Context())
	disk.step.Store(nil)
	if killed := seen > k; killed != (err != nil) {
		t.Fatalf("step %d: %v", k, err)
	}
	disk.Crash()
	for _, at := range c.chain(disk.Simulator) {
		view, err := at.whole.Restore(t.Context(), logicalview.Config{Authority: c.authority, Baseline: []storage.Snapshot{at.files}, Budget: viewBudget(t), Verifier: allowChecks{}, Limits: ledgerLimits(64)}, nil)
		if err != nil {
			t.Fatalf("step %d: %v", k, err)
		}
		for _, claim := range ledger {
			known := claim.Stage.Slot.Serial <= at.serial()
			if err := view.AskLedger(claim.Stage.Claim); errors.Is(err, fsapi.Stale) != known {
				t.Errorf("step %d: slot %d in the checkpoint at %d: %v", k, claim.Stage.Slot.Serial, at.serial(), err)
			}
			object := claim.Stage.Operations[0].Object
			if err := view.PlanIdentity(t.Context(), id(200), object); errors.Is(err, fsapi.Stale) != known {
				t.Errorf("step %d: object of slot %d in the checkpoint at %d: %v", k, claim.Stage.Slot.Serial, at.serial(), err)
			}
		}
	}
	return seen > k
}

// The answers table is in the budget for as many entries as the ledger takes, and goes
// out of it with the view.
func TestAnswersAreBudgeted(t *testing.T) {
	c := newLedgerWorld(t, 9190, 1000)
	cl := c.closureOfA()
	with := cl.budget.Usage().Pools[admission.Memory].Bytes
	lease := cl.answers
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
	if got := with - cl.budget.Usage().Pools[admission.Memory].Bytes; got != 1000*answerBytes {
		t.Fatalf("%d bytes are counted", got)
	}
	if err := cl.reserveAnswers(c.authority); err != nil {
		t.Fatal(err)
	}
	if !cl.release() || cl.budget.Usage().Pools[admission.Memory].Bytes != 0 {
		t.Fatalf("a released closure keeps %d bytes", cl.budget.Usage().Pools[admission.Memory].Bytes)
	}
	c = newLedgerWorld(t, 9191, 1000)
	c.writes(roleC, "one") // its view does not close, so the table stays counted
	if cl = c.closureOfA(); cl.release() || cl.answers == nil {
		t.Fatal("the table of a held closure is not counted")
	}
	if cl.budget = viewBudget(t); true {
		room, err := cl.budget.Reserve(admission.Request{Peer: "p", Volume: c.authority.Volumes[0].Volume.String(), Closure: "c", Class: admission.Memory,
			Cost: admission.Resources{Bytes: 64 << 20, OwnerRAM: 64 << 20, Operations: 1}})
		if err != nil {
			t.Fatal(err)
		}
		if err := cl.reserveAnswers(c.authority); !errors.Is(err, fsapi.NoSpace) {
			t.Fatalf("a table without room: %v", err)
		}
		_ = room.Release()
	}
}

// answerBytes is not less than what an entry takes, at the sizes at which Go's maps have
// the most room to spare. It measures in a process of its own: the heap belongs to the whole
// process, and what earlier tests leave behind goes while this one measures.
func TestAnswerBytes(t *testing.T) {
	const own = "HFS_TEST_ANSWER_BYTES"
	if os.Getenv(own) == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAnswerBytes$", "-test.v", "-test.count=1")
		cmd.Env = append(os.Environ(), own+"=1")
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil || !bytes.Contains(out, []byte("--- PASS: TestAnswerBytes")) {
			t.Fatalf("the measuring process: %v", err)
		}
		return
	}
	measureAnswerBytes(t)
}

func measureAnswerBytes(t *testing.T) {
	t.Helper()
	c := newClientWorld(t, 9195, time.Second)
	c.writes(roleC, "one")
	first := c.closureOfA().published.complete(1)
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	fill := func(n int) uint64 {
		before := heap()
		var table answers
		for i := range uint64(n) {
			cut := first.cut()
			cut.Slot.Serial = i + 1
			if _, err := table.record(cut); err != nil {
				t.Fatal(err)
			}
			a := *table.serials[i+1]
			a.complete, a.grant, a.result, a.accepted = true, table.at(first.grant.ref()), table.at(first.result.ref()), table.at(first.accepted.ref())
			a.result.sequence = i + 1
			table.serials[i+1], table.results[a.result.position] = &a, &a
		}
		after := heap()
		runtime.KeepAlive(&table)
		return max(after, before) - before
	}
	most := uint64(0)
	for _, n := range []int{1000, 1800, 3600, 7200, 14400, 28800, 32768} {
		// The world's nodes go on meanwhile and allocate too, or free: the median of five.
		var each []uint64
		for range 5 {
			each = append(each, fill(n)/uint64(n))
		}
		slices.Sort(each)
		t.Logf("%d entries: %d bytes each", n, each)
		most = max(most, each[2])
	}
	if one := uint64(unsafe.Sizeof(baseline.Range{})) + 64; one > 16*listBytes { // with the name
		t.Fatalf("%d bytes for a range", one)
	}
	if most+baseline.SlotBytes+listBytes > answerBytes || most < answerBytes/2 {
		t.Fatalf("%d bytes for an entry, %d are counted", most, answerBytes)
	}
}

// Without the key there is no permanent ledger, no status of one, and Identities bounds
// everything as before.
func TestLedgerKeyOff(t *testing.T) {
	c := newClientWorld(t, 9198, time.Second)
	c.writes(roleC, "one")
	a := c.nodes[roleA].r
	if _, _, ok := a.Ledger(); ok || a.adminLedger() != nil {
		t.Fatal("a status without the key")
	}
	if u := c.closureOfA().view.Ledger(); u.Limit != simLimits.Identities || u.IDs != 1 {
		t.Fatalf("%+v", u)
	}
}

// The seeded model with a permanent ledger, releases and a producer: no answer changes,
// and at the end the ledger has the granted operations and nothing else.
func TestLedgerModel(t *testing.T) {
	var tally modelTally
	seeds := producerSeeds(30000)
	t.Run("seeds", func(t *testing.T) {
		for _, seed := range seeds {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				m := newModelLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: modelHolderWait, Retirement: true}, ledgerLimits(1000))
				copies := copiesFor(m.clientWorld)
				m.produce(seed)
				stop := copies.beside()
				m.run()
				m.finish()
				if err := stop(); err != nil {
					t.Errorf("a release: %v", err)
				}
				m.judge(&tally)
				m.judgeCheckpoints(&tally)
				m.enters()
				m.judgeLedgers()
			})
		}
	})
	t.Logf("%d seeds: %d writes done, %d in doubt (%d applied), %d refused, %d checkpoints", tally.runs.Load(), tally.ok.Load(), tally.doubt.Load(),
		tally.applied.Load(), tally.refused.Load(), tally.checkpoints.Load())
	if n := int64(len(seeds)); tally.runs.Load() != n || tally.refused.Load() == 0 || tally.checkpoints.Load() < n {
		t.Error("the simulation exercises too little")
	}
}

// judgeLedgers wants every checkpoint to know exactly the operations up to its cut.
func (m *model) judgeLedgers() {
	m.t.Helper()
	claims := m.everyClaim()
	for _, k := range m.chain(m.producer.disk.Simulator) {
		var want, got []fsapi.UUID
		for _, claim := range claims[:k.serial()] {
			want = append(want, claim.Stage.Claim)
		}
		for _, id := range k.state.Identities {
			got = append(got, id.ID)
		}
		byID := func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) }
		if slices.SortFunc(want, byID); !slices.Equal(want, got) {
			m.t.Errorf("the checkpoint at %d knows %d operations", k.serial(), len(got))
		}
	}
}
