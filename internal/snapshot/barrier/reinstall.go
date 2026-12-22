package barrier

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// ReinstallPins replays log and installs the pins of every set in it. It
// writes no record and needs no gate, no capture and no sequencer role: a node
// that is no longer (or not yet) the closure's sequencer must still hold what
// its earlier sets pin. It reports whether a set still has no terminal record;
// only the next Open on a sequencer ends it.
func ReinstallPins(log *Log, closure record.UUID, pins Pinner) (open bool, err error) {
	if pins == nil {
		return false, errors.New("barrier: no pinner")
	}
	m := &Machine{log: log, sets: map[record.UUID]*setState{}, cfg: Config{Pins: pins, Authority: record.NormalAuthority{Closure: closure}}}
	for _, e := range log.Entries() {
		if err := m.replay(e); err != nil {
			return false, fmt.Errorf("barrier: replay entry %d: %w", e.Ref.Sequence, err)
		}
	}
	for _, st := range m.sets {
		open = open || st.terminal == nil
	}
	return open, m.installAllPins()
}

// LogClosure is the closure of the first barrier in log; ok is false for a
// log without one.
func LogClosure(log *Log) (closure record.UUID, ok bool) {
	for _, e := range log.Entries() {
		if b, err := snapshot.DecodeBarrier(e.Body); e.Kind == snapshot.BarrierKind && err == nil {
			return b.Closure, true
		}
	}
	return record.UUID{}, false
}
