package sequencer

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// ErrIssuedUnknown reports a grant whose write ended without a result, so that nobody in this
// launch can tell whether it is on the disk.
var ErrIssuedUnknown = errors.New(errPrefix + ": the issued frontier is unknown")

// Issued is the issued frontier of one authority in one launch: the highest serial that a grant
// has (docs/spec/Takeover/14-the-rights-of-a-serving-node.md, "The issued frontier"). It outlives
// the Machines that count in it, and implements fence.Flusher. The zero value has issued nothing.
type Issued struct {
	mu      sync.Mutex
	through uint64
	open    uint64 // the serial whose grant may be on the disk, or 0
	lost    uint64 // an open one that a later Machine found, for good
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

// counted counts serial while install writes its grant. Only a grant that was refused unwritten,
// which leaves the Machine as it was, takes it back.
func (m *Machine) counted(serial uint64, install func() error) error {
	i := m.config.Issued
	i.mu.Lock()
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
