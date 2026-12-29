package sequencer

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// ErrIssuedUnknown reports a grant whose write ended without a result, so that nobody in this
// launch can tell whether it is on the disk.
var ErrIssuedUnknown = errors.New(errPrefix + ": the issued frontier is unknown")

// ErrGrantsStopped refuses a grant after Issued.Stop. Nothing of it was written.
var ErrGrantsStopped = fmt.Errorf("%s: no new grants under this authority: %w", errPrefix, fsapi.Unavailable)

// Issued is the issued frontier of one authority in one launch: the highest serial that a grant
// has (docs/spec/Takeover/14-the-rights-of-a-serving-node.md, "The issued frontier"). It outlives
// the Machines that count in it, and implements fence.Flusher. The zero value has issued nothing.
type Issued struct {
	mu      sync.Mutex
	through uint64
	open    uint64 // the serial whose grant may be on the disk, or 0
	lost    uint64 // an open one that a later Machine found, for good
	stopped bool   // Stop
}

// Stop ends the grants under this authority: no Machine that counts here reserves a slot or
// writes a grant from then on, for no origin and for no run. It waits for nothing, so a grant
// that is being written ends as it would have. All else of the Machine goes on, so a slot that
// has its grant is chosen, selected and published as before. Nothing lifts the stop: a
// successor has a count of its own (docs/spec/Takeover/17-moving-a-replica.md, "What I6 stops").
func (i *Issued) Stop() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.stopped = true
}

// Stopped reports Stop.
func (i *Issued) Stopped() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.stopped
}

// Flush returns the frontier. A grant is synced in the call that creates it, so nothing is left
// to flush once the right of A is drained. After a grant with an uncertain end, and before the
// end of one that runs, there is no answer.
func (i *Issued) Flush(context.Context) (uint64, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if slot := max(i.open, i.lost); slot != 0 {
		return 0, fmt.Errorf("%w: slot %d", ErrIssuedUnknown, slot)
	}
	return i.through, nil
}

// counted counts serial while install writes its grant. It is the one way to a grant, so it asks
// for the stop once more, under the lock of the count: the frontier stands once a grant that ran
// has ended. Only a grant that was refused unwritten,
// which leaves the Machine as it was, takes it back.
func (m *Machine) counted(serial uint64, install func() error) error {
	i := m.config.Issued
	i.mu.Lock()
	if i.stopped {
		i.mu.Unlock()
		return ErrGrantsStopped
	}
	i.open, i.lost = serial, max(i.lost, i.open)
	i.mu.Unlock()
	err := install()
	if err != nil && m.poisoned {
		return err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.open = 0; err == nil {
		i.through = max(i.through, serial)
	}
	return err
}
