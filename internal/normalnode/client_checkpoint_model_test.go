package normalnode

import (
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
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
func (m *model) reported(err error) {
	if err == nil {
		return
	}
	m.producer.refused.Add(1)
	for _, known := range []error{errInjected, errCutSlotOpen, fsapi.Busy, vfs.ErrLocked, closurestore.ErrUncertain} {
		if errors.Is(err, known) {
			return
		}
	}
	m.t.Errorf("the producer failed: %v", err)
}

// judgeCheckpoints stops the producers, lets a last one publish if A has nothing
// open, and judges every checkpoint ever published against A's ledger: it holds
// each slot up to its cut, and the files as they were after that slot.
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
