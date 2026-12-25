package normalnode

import (
	"bytes"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c5d: power losses, long histories and the seeded model.

// At every step of the disk in a pass the power goes: A's, and that of both origins. Each
// slot whose claim the view gave up by then is in the checkpoint that is found, whole, and
// its frames are on its origin's disk and on A's.
func TestRetireKilledAtEachStep(t *testing.T) {
	for _, from := range []string{"a new checkpoint", "leftover claims", "a healing"} {
		t.Run(from, func(t *testing.T) {
			t.Parallel()
			steps := 0
			for retireKilledAt(t, from, steps) {
				steps++
			}
			if least := map[string]int{"a new checkpoint": 13, "leftover claims": 0, "a healing": 5}[from]; steps < least {
				t.Fatalf("only %d steps", steps)
			}
			t.Logf("%d steps", steps)
		})
	}
}

// retireKilledAt reports false when the pass has no step k: then it retired everything.
func retireKilledAt(t *testing.T, from string, k int) bool {
	t.Helper()
	w := newRetireWorld(t, 10000+uint64(k), 2)
	w.fed(2)
	w.mustPass(w.p)
	w.fed(2)
	if from != "a new checkpoint" {
		w.without(func() { w.mustPass(w.p) })
		w.keeps("left over", 3, 4)
	}
	if from == "a healing" {
		current, _, err := w.p.store.Current()
		if err != nil || damage(t, w.disk.Simulator, current.Manifest.Baseline.Name, nil) != 1 {
			t.Fatal(err)
		}
	}
	seen := 0
	step := func(string) error {
		if seen++; seen > k {
			return errInjected
		}
		return nil
	}
	w.disk.step.Store(&step)
	err := w.p.pass(t.Context())
	live, killed := w.live(), seen > k
	if killed != (err != nil) || killed != slices.Equal(live, []uint64{3, 4}) || !killed && len(live) != 0 {
		t.Fatalf("step %d: %v, claims of %v", k, err, live)
	}
	if _, through, _ := w.status(); through != 4 && !killed || through != 2 && killed {
		t.Fatalf("step %d: retired up to %d", k, through)
	}
	switch {
	case !killed:
		w.crashed(4)
	case from == "a healing":
		// The damage came after 1 and 2 had left the view, and is as old as before: what
		// the pass must not do is to give up more over it. Their frames are on two disks.
		w.copies.onTwoDisks(1, 2)
	default:
		w.crashed(2)
	}
	return killed
}

// A step that fails without a power loss keeps the claims, and a later pass retires them.
func TestRetireAfterAFailedStep(t *testing.T) {
	for k := 0; ; k++ {
		w := newRetireWorld(t, 10100+uint64(k), 2)
		w.fed(3)
		seen := 0
		step := func(string) error {
			if seen++; seen == k+1 {
				return errInjected
			}
			return nil
		}
		w.disk.step.Store(&step)
		err := w.p.pass(t.Context())
		w.disk.step.Store(nil)
		if seen <= k {
			if err != nil || k < 13 {
				t.Fatalf("%d steps: %v", k, err)
			}
			return
		}
		if live := w.live(); err != nil && len(live) != 3 {
			t.Fatalf("step %d: %v, but the claims of %v are left", k, err, live)
		}
		w.mustPass(w.p)
		w.mustPass(w.p)
		w.keeps(fmt.Sprint("step ", k))
		w.crashed(3)
	}
}

// 300 mutations, 200 of them new files, with a view of 64 claims that would end at 63. The
// client path has no delete, so there is none among them. Every file has its bytes in the
// end, also as restored from the last checkpoint.
func TestClientBeyond63(t *testing.T) {
	limits := ledgerLimits(1000)
	limits.MaxSnapshotBytes = 512 << 10
	c := newClientWorldLimited(t, 10200, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, limits)
	copies := copiesFor(c)
	copies.asInventory()
	w := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{Seed: 10200, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})}, copies: copies, every: 16}
	w.p = w.producerAt(roleA, w.disk, w.every)
	t.Cleanup(func() { stopProducer(t, w.p) })
	stop := copies.beside()
	want, files, most := map[fsapi.ObjectID]string{}, []fsapi.ObjectID(nil), 0
	for n := range 300 {
		node := []int{roleB, roleC}[n%2]
		if n%3 < 2 {
			f := w.file(node, fmt.Sprint("file ", n))
			files, want[f] = append(files, f), ""
		} else {
			f, data := files[(n*7)%len(files)], fmt.Sprintf("write %03d", n)
			if code := w.done(node, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte(data)}).Code; code != fsapi.OK {
				t.Fatalf("mutation %d: %v", n+1, code)
			}
			want[f] = data
		}
		if n%8 == 7 {
			w.net.settle()
			copies.feedAll()
			if err := w.p.pass(t.Context()); err != nil {
				t.Fatalf("mutation %d: %v", n+1, err)
			}
		}
		most = max(most, len(w.live()))
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if len(files) != 200 || w.published() != 300 || most >= 63 {
		t.Fatalf("%d files, slot %d, at most %d claims", len(files), w.published(), most)
	}
	for f, data := range want {
		if r := w.done(roleC, fsapi.Command{Operation: fsapi.Read, Object: f, Size: 64}); r.Code != fsapi.OK || string(r.Data) != data {
			t.Fatalf("%v: %v %q, want %q", f, r.Code, r.Data, data)
		}
	}
	w.lastHolds(want)
	t.Logf("at most %d claims at once", most)
	w.crashed(300)
}

// lastHolds publishes a last checkpoint and wants these files in it, and every claim.
func (w *retireWorld) lastHolds(want map[fsapi.ObjectID]string) {
	w.t.Helper()
	w.every = 1
	w.again()
	w.mustPass(w.p)
	k := w.newest()
	w.holds(k, w.everyClaim())
	got := map[fsapi.ObjectID]string{}
	for i, payload := range k.files.Image.Payloads {
		got[payload.Object] = string(k.files.Data[i])
	}
	for f, data := range want {
		if k.serial() != w.published() || got[f] != data {
			w.t.Fatalf("the checkpoint at %d has %q in %v, want %q", k.serial(), got[f], f, data)
		}
	}
}

// The seeded model of slice 2a with everything of 6c: writers and readers, a lost holder, a
// producer whose disk may fail and that reads A's own copies, releases, and now a view that
// retires. In the end old frames come again and the power goes everywhere. Each mutation
// that was acknowledged is in the ledger once, none has a second effect, every checkpoint is
// complete, and the frames of every retired slot are on their origin's disk and on A's.
func TestRetirementModel(t *testing.T) {
	var tally modelTally
	var retired, during, repeats, forgotten atomic.Int64
	seeds := producerSeeds(40000)
	t.Run("seeds", func(t *testing.T) {
		for _, seed := range seeds {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				m := newModelLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: modelHolderWait, Retirement: true}, ledgerLimits(1000))
				copies := copiesFor(m.clientWorld)
				copies.asInventory()
				m.bothWrote(copies)
				m.produce(seed)
				stop := copies.beside()
				m.run()
				m.finish()
				if err := stop(); err != nil {
					t.Errorf("a release: %v", err)
				}
				during.Add(int64(m.nodes[roleA].r.adminRetirement(nil).Through))
				m.judge(&tally)
				m.judgeCheckpoints(&tally)
				m.enters()
				m.judgeLedgers()
				if through := m.nodes[roleA].r.adminRetirement(nil).Through; m.quiescent() && through != m.published() {
					t.Errorf("retired up to %d of %d", through, m.published())
				}
				repeats.Add(m.repeatsOldFrames()) // C is back, and may end a slot that was open
				forgotten.Add(m.judgeFrames())
				retired.Add(int64(m.judgeRetired(copies)))
				if t.Failed() {
					t.Logf("holder %d, step %d, fate %d, passes %v, slot %d", m.holder, m.step, m.fate, m.passes, m.occurrence)
				}
			})
		}
	})
	t.Logf("%d seeds: %d slots retired, %d while clients wrote, %d without a frame in memory, %d writes done, %d in doubt (%d applied), %d repeats, %d checkpoints, %d passes refused", tally.runs.Load(), retired.Load(), during.Load(), forgotten.Load(),
		tally.ok.Load(), tally.doubt.Load(), tally.applied.Load(), repeats.Load(), tally.checkpoints.Load(), tally.passesRefused.Load())
	if n := int64(len(seeds)); tally.runs.Load() != n || during.Load() < 4*n || forgotten.Load() < 3*n || tally.applied.Load() == 0 || repeats.Load() < n || tally.passesRefused.Load() == 0 {
		t.Error("the simulation exercises too little")
	}
}

// bothWrote lets B make a slot too, before the model loses anything: A has a copy of a stream
// only once its first frame came, and no checkpoint without a copy of each.
func (m *model) bothWrote(w *releaseWorld) {
	m.t.Helper()
	lose := m.net.lose.get()
	m.net.lose.set(nil)
	m.writes(roleB, "of B")
	m.net.settle()
	m.net.lose.set(lose)
	w.feedAll()
}

// repeatsOldFrames sends A every result of C again, and wants the first answer for each and
// no other slot, claim or byte in the view.
func (m *model) repeatsOldFrames() (n int64) {
	m.t.Helper()
	for i := range 2 {
		m.away([]int{roleB, roleC}[i], m.net.b.sessions[[2]int{roleA, []int{roleB, roleC}[i]}])
	}
	m.net.settle()
	m.net.lose.set(nil)
	m.net.open(roleA, roleC)
	m.net.settle()
	cl := m.closureOfA()
	slot, live := m.published(), len(m.claims())
	for serial, first := range m.talks() {
		if len(first.result) == 0 || len(first.accepted) == 0 || cl.published.complete(serial) == nil {
			continue
		}
		before := len(first.accepted)
		m.again(first, true)
		now := m.talks()[serial]
		if len(now.accepted) != before+1 || !bytes.Equal(now.accepted[before], first.accepted[0]) {
			m.t.Errorf("slot %d: %d answers, then %d; A: %v", serial, before, len(now.accepted), m.net.carriers[roleA].LastError())
		}
		n++
	}
	if m.published() != slot || len(m.claims()) != live {
		m.t.Errorf("repeats made slot %d of %d, and %d claims of %d", m.published(), slot, len(m.claims()), live)
	}
	return n
}

// judgeFrames wants A to have every frame behind the claims that the view still has, and
// returns how many of the retired slots have none.
func (m *model) judgeFrames() (forgotten int64) {
	m.t.Helper()
	cl := m.closureOfA()
	for _, claim := range m.claims() {
		l, refs, err := cl.behind(claim)
		if l.answer != nil && err != nil {
			m.t.Error(err)
		}
		for _, ref := range refs {
			if _, held := cl.frames.Frame(ref); !held {
				m.t.Errorf("slot %d is not retired, and its frame of kind %d is gone", l.slot(), ref.Kind)
			}
		}
	}
	bySlot, _ := m.stored()
	for serial := uint64(1); serial <= m.nodes[roleA].r.adminRetirement(nil).Through; serial++ {
		if len(bySlot[serial]) == 0 {
			forgotten++
		}
	}
	return forgotten
}

// judgeRetired wants the view to have no claim of a slot that the status calls retired, and
// every such slot in the newest checkpoint and on two disks after a power loss.
func (m *model) judgeRetired(w *releaseWorld) (retired int) {
	m.t.Helper()
	through := m.nodes[roleA].r.adminRetirement(nil).Through
	for _, claim := range m.claims() {
		if serial := claim.Stage.Slot.Serial; serial <= through {
			m.t.Errorf("slot %d is retired up to %d, but its claim is there", serial, through)
		}
	}
	m.producer.disk.Crash()
	if chain := m.chain(m.producer.disk.Simulator); through > 0 && (len(chain) == 0 || chain[0].serial() < through) {
		m.t.Errorf("retired up to %d, and the checkpoint is not there", through)
	}
	var serials []uint64
	for s := uint64(1); s <= through; s++ {
		serials = append(serials, s)
	}
	w.onTwoDisks(serials...)
	return len(serials)
}
