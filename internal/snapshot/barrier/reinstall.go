package barrier

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// ReinstallPins installs the pins of every set in entries. It writes no
// record and needs no gate, no capture and no sequencer role: a node that is
// no longer (or not yet) the closure's sequencer must still hold what the sets
// it knows of pin.
func ReinstallPins(entries []Entry, pins Pinner) error {
	if pins == nil {
		return errors.New("barrier: no pinner")
	}
	closure, ok := closureOf(entries)
	if !ok {
		return nil
	}
	m := &Machine{sets: map[record.UUID]*setState{}, cfg: Config{Pins: pins, Authority: record.NormalAuthority{Closure: closure}}}
	if err := m.replay(entries); err != nil {
		return fmt.Errorf("barrier: replay: %w", err)
	}
	return m.installAllPins()
}

// closureOf is the closure of the first barrier in entries; ok is false
// without one.
func closureOf(entries []Entry) (closure record.UUID, ok bool) {
	for _, e := range entries {
		if b, err := snapshot.DecodeBarrier(e.Body); e.Kind == snapshot.BarrierKind && err == nil {
			return b.Closure, true
		}
	}
	return record.UUID{}, false
}
