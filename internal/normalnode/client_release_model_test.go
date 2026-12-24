package normalnode

import (
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// The seeded model of slice 2a with releases (task 9d5, slice 6c2): while writers,
// readers, the lost holder and a checkpoint producer go on, A's receiver takes what B
// and C made durable and the memory role releases. The judge is the same, so no answer
// may change. At the end both copies of every released slot must survive a power loss.

func TestReleaseModel(t *testing.T) {
	var tally modelTally
	var released atomic.Int64
	seeds := producerSeeds(20000)
	t.Run("seeds", func(t *testing.T) {
		for _, seed := range seeds {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				m := newModelWith(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: modelHolderWait, Retirement: true})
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
				released.Add(int64(m.judgeReleases(copies)))
				if t.Failed() {
					t.Logf("holder %d, step %d, fate %d, passes %v, slot %d", m.holder, m.step, m.fate, m.passes, m.occurrence)
				}
			})
		}
	})
	t.Logf("%d seeds: %d slots released, %d writes done, %d in doubt (%d of them applied), %d reads", tally.runs.Load(), released.Load(),
		tally.ok.Load(), tally.doubt.Load(), tally.applied.Load(), tally.reads.Load())
	if n := int64(len(seeds)); tally.runs.Load() != n || released.Load() < 8*n || tally.applied.Load() == 0 {
		t.Error("the simulation exercises too little")
	}
}

// judgeReleases wants every published slot released, no other one, and each on two disks.
func (m *model) judgeReleases(w *releaseWorld) (released int) {
	m.t.Helper()
	held, published := m.held(), m.upTo()
	table := m.closureOfA().published
	for _, serial := range held {
		if slices.Contains(published, serial) || table.complete(serial) != nil {
			m.t.Errorf("the published slot %d is still held", serial)
		}
	}
	w.onTwoDisks(published...)
	return len(published)
}
