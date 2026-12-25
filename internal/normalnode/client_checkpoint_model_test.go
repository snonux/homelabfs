package normalnode

import (
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The checkpoint producer in the seeded model of slice 2a: it publishes from A's
// own journal disk after every slot it can, while writers, readers and the lost
// holder go on. The seed decides how its disk behaves.

const (
	producerHealthy = iota
	producerFaults  // one step of the store in eight fails
	producerTwice   // a second producer works on the same directory
	producerKinds
)

// modelProducer is the producer side of one seed.
type modelProducer struct {
	disk    *gcDisk
	loops   []*checkpointer
	kind    int
	refused atomic.Int64
	kept    atomic.Pointer[string] // the last report that passes kept the claims (keptAgain)
}

// producerSeeds are the seeds from first on that run with a producer: every step
// with every fate, its envelope lost or not, each with one of the two holders in
// turn. All 96 combinations would take over a minute under the race detector.
func producerSeeds(first uint64) (seeds []uint64) {
	const half = modelSteps * modelFates * 2
	for n := range uint64(half) {
		holder := (n + n/modelSteps + n/(modelSteps*modelFates)) % 2
		seeds = append(seeds, first+n+half*holder)
	}
	return seeds
}

// produce starts the producers of the seed: at A, and at B and C, where they
// must never use their disk.
func (m *model) produce(seed uint64) {
	rng, mu := rand.New(rand.NewPCG(seed, 96)), new(sync.Mutex)
	m.producer = &modelProducer{kind: rng.IntN(producerKinds), disk: &gcDisk{faultDisk: &faultDisk{Simulator: m.disks[roleA].(*vfs.Simulator)}}}
	m.producer.disk.inTrim.Store(true)
	if m.producer.kind == producerFaults {
		fail := func(string) error {
			mu.Lock()
			defer mu.Unlock()
			if rng.IntN(8) == 0 {
				return errInjected
			}
			return nil
		}
		m.producer.disk.step.Store(&fail)
	}
	m.producer.loops = []*checkpointer{m.producerAt(roleA, m.producer.disk, 1), m.producerAt(roleB, untouchable{}, 1), m.producerAt(roleC, untouchable{}, 1)}
	if m.producer.kind == producerTwice {
		m.producer.loops = append(m.producer.loops, m.producerAt(roleA, m.producer.disk, 1))
	}
	for _, p := range m.producer.loops {
		p.o.Drain, p.o.Interval = 20*time.Millisecond, 2*time.Millisecond
		if m.lister != nil {
			p.copyWait = 10 * time.Second // the feeding beside it may be slow, and always comes
		}
		go p.runBeside(p.ctx, m.reported)
	}
}

// reported takes only the failures that this model causes.
//
// One of them is a pass that kept the claims five times over the same slot (keptAgain). A's
// memory role holds a slot until A's own copy has the origin's frames and a release has asked
// for it, and in a model both are the work of a goroutine of the test, beside producers that
// pass every 2 ms: on a busy machine five passes fit between two of its turns (task zl5). So
// the report is taken while the run goes on, and judgeCheckpoints wants that the last pass
// keeps nothing: a hold that stays is still red.
func (m *model) reported(err error) {
	if err == nil {
		return
	}
	m.producer.refused.Add(1)
	if errors.Is(err, errKept) {
		why := err.Error()
		m.producer.kept.Store(&why)
		return
	}
	for _, known := range []error{errInjected, errCutSlotOpen, fsapi.Busy, vfs.ErrLocked, closurestore.ErrUncertain} {
		if errors.Is(err, known) {
			return
		}
	}
	m.t.Errorf("the producer failed: %v", err)
}

// judgeCheckpoints stops the producers, lets a last one publish if A has nothing
// open, and judges every checkpoint ever published against A's ledger: it holds
// each slot up to its cut, and the files as they were after that slot. That last
// pass must not keep claims: whatever held one during the run has ended by then.
func (m *model) judgeCheckpoints(tally *modelTally) {
	m.t.Helper()
	for _, p := range m.producer.loops {
		if err := p.Close(); err != nil {
			m.t.Error(err)
		}
	}
	m.producer.disk.step.Store(nil)
	open := !m.quiescent()
	if !open {
		last := m.producerAt(roleA, m.producer.disk, 1)
		m.mustPass(last)
		if kept := last.observed().Kept; kept != nil {
			m.t.Errorf("the last pass kept its claims: %v; A's memory role holds the slots %v", kept, m.held())
		}
		stopProducer(m.t, last)
	}
	chain, ledger := m.chain(m.producer.disk.Simulator), m.everyClaim()
	if !open && (len(chain) == 0 || chain[0].serial() != m.published()) {
		m.t.Errorf("%d checkpoints, none of the last slot %d", len(chain), m.published())
	}
	_, states := m.ledger()
	for _, k := range chain {
		m.holds(k, ledger)
		for f, file := range m.files {
			got := ""
			for i, payload := range k.files.Image.Payloads {
				if payload.Object == file {
					got = string(k.files.Data[i])
				}
			}
			if want := states[f][k.serial()]; got != want {
				m.t.Errorf("checkpoint at %d: file %d holds %q, want %q", k.serial(), f, got, want)
			}
		}
	}
	tally.checkpoints.Add(int64(len(chain)))
	tally.passesRefused.Add(m.producer.refused.Load())
}

// The seed that was red in the full suite (zl5 C), with the two things that end a hold kept
// away until the run is over: A's copies are not fed and nothing is released. The producer
// then reports for as long as it lasts that the memory role holds a slot, and the hold ends
// with the first feeding and release: nothing is held, and the next pass keeps no claim.
func TestLedgerModelAHoldEndsWithTheCopy(t *testing.T) {
	const seed = 30029
	m := newModelLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: modelHolderWait, Retirement: true}, ledgerLimits(1000))
	copies := copiesFor(m.clientWorld)
	m.produce(seed)
	m.run()
	m.finish()
	m.until("the producer says that the claims are kept", func() bool { return m.producer.kept.Load() != nil })
	if held := m.held(); len(held) == 0 {
		t.Fatal("nothing is held without a copy")
	}
	if why := *m.producer.kept.Load(); !strings.Contains(why, "the memory role still holds slot") {
		t.Fatal(why)
	}
	if err := copies.beside()(); err != nil { // one feeding and one release
		t.Fatal(err)
	}
	if held := m.held(); m.quiescent() && len(held) != 0 {
		t.Fatalf("the slots %v are held after the copies were fed", held)
	}
	var tally modelTally
	m.judge(&tally)
	m.judgeCheckpoints(&tally)
	m.enters()
	m.judgeLedgers()
}
