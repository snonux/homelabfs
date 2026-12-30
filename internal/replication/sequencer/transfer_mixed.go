package sequencer

import (
	"math"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// This file is the handoff of a chain with phase slots (r15 slice 5d;
// docs/spec/Transactions/10-one-order-mixed-chain.md, item 5): a handoff is a
// checkpoint that another launch takes. The image is then the 5c checkpoint, HFSNOBJ
// 3.5, and not the E6 manifest alone. A Machine without runs exports as before.

// TransferRuns stands in a Transfer whose authority gave out a run. Its Cut is the last
// slot of the one order, ordinary or phase, and not the view's visible cut, which
// knows no phase slot. The image must be a mixed checkpoint at that place.
type TransferRuns struct {
	// Generation is the highest visibility generation a slot of the authority can have
	// shown: its base plus its last serial. The successor's base is not below it, so no
	// reader sees the generation go back.
	Generation uint64
}

// exportRuns cuts the export at the head of the one order. exportable has refused a run
// that is queued or holds the closure, so the head is behind the last slot of a run.
//
// An ordinary slot that is still open behind a run is refused, BUSY, and not exported as
// a claim: its choice may be durable already. A later recovery then counts the slot in
// this authority's history, and the history digest at the cut, which the successor's
// grants name, would be another one than the recovery computes.
func (m *Machine) exportRuns() (Transfer, error) {
	head := m.runs.head
	if head == nil {
		return Transfer{}, reject(fsapi.Invalid, "a run ended without a head")
	}
	if m.slot != nil && m.slot.phase != finished {
		return Transfer{}, reject(fsapi.Busy, "transfer export after a run with an open slot behind it")
	}
	generation, ok := addGeneration(m.runs.base, head.Slot.Serial)
	if !ok {
		return Transfer{}, reject(fsapi.Unsupported, "transfer export without a generation above the cut")
	}
	t := m.transferAt(*head)
	t.Runs = &TransferRuns{Generation: generation}
	return t, nil
}

// earlierUntold reports a Machine with runs that gave out none, in a chain that has an
// earlier authority: its base, which an imported transfer needs too, or a first run that
// was taken back says so. What that authority left may be sessions, answers and open transactions. An
// image of this authority alone, which has no phase slot, would lose them without a word.
func (m *Machine) earlierUntold() bool {
	return m.runs != nil && !m.runs.given && (m.runs.base > 0 || m.runs.taken)
}

// fresh reports that no run was submitted and that no stream of A has a frame.
func (r *runs) fresh() bool {
	if r == nil {
		return true
	}
	for _, l := range r.ledgers {
		if l.Next() != 1 {
			return false
		}
	}
	return !r.any() && !r.given
}

// checkMixedImage binds the mixed checkpoint to the projection, the transfer and this
// Machine, which must be able to go on from it.
func (m *Machine) checkMixedImage(in TransferInput) error {
	t := in.Transfer
	switch {
	case in.Mixed == nil:
		return reject(fsapi.Unsupported, "a transfer after a run needs a mixed checkpoint (3.5) as its image")
	case in.Mixed.Version > 1: // its operations are not in its frame, which is all that is kept here
		return reject(fsapi.Unsupported, "a transfer whose mixed checkpoint is a start")
	case t.Runs == nil:
		return reject(fsapi.Invalid, "a mixed checkpoint for a transfer without a run")
	case m.runs == nil:
		return reject(fsapi.Unsupported, "a transfer after a run at a machine without runs: its sessions and open transactions would be lost")
	case len(t.Claims) != 0 || t.IssuedThrough != t.Cut.Slot.Serial:
		return reject(fsapi.Invalid, "a transfer after a run with an open slot")
	case in.VerifyMixed == nil:
		return reject(fsapi.Invalid, "no verifier for the mixed checkpoint of the transfer")
	}
	c := record.MixedClosureCheckpoint{Manifest: in.Image, Mixed: *in.Mixed}
	// The digest exists only for a valid object whose place is the manifest's cut.
	if d, err := record.MixedClosureCheckpointDigest(c); err != nil || d != in.Projection {
		return reject(fsapi.Invalid, "mixed checkpoint does not hash to the projection")
	}
	if err := m.continues(t, c.Mixed); err != nil {
		return err
	}
	if err := bindImage(in); err != nil {
		return err
	}
	if err := in.VerifyMixed(c); err != nil {
		return reject(fsapi.Invalid, "mixed checkpoint of the transfer: "+err.Error())
	}
	return nil
}

// continues checks that this Machine begins where the chain ends: over the history
// digest at the cut, and at a base that no generation of an earlier slot exceeds.
func (m *Machine) continues(t Transfer, c record.MixedChain) error {
	if c.History == (record.Hash{}) || m.config.Baseline != c.History {
		return reject(fsapi.Invalid, "the machine does not begin at the history of the transfer")
	}
	last := slices.IndexFunc(c.Highest, func(s record.AuthoritySerial) bool { return s.Authority == t.Authority })
	if last < 0 || c.Highest[last].Serial != t.IssuedThrough {
		return reject(fsapi.Invalid, "the mixed checkpoint has another highest serial of the predecessor")
	}
	spoken := uint64(0) // each authority counted on from the one before it
	for _, s := range c.Highest {
		if s.Authority == m.hash {
			return reject(fsapi.Invalid, "the mixed checkpoint has a serial of the successor")
		}
		var ok bool
		if spoken, ok = addGeneration(spoken, s.Serial); !ok {
			return reject(fsapi.Invalid, "the serials of the mixed checkpoint have no sum")
		}
	}
	if t.Runs.Generation < spoken || m.runs.base < t.Runs.Generation {
		return reject(fsapi.Invalid, "the machine's base is below a generation of the transferred chain")
	}
	return nil
}

func addGeneration(a, b uint64) (uint64, bool) { return a + b, b <= math.MaxUint64-a }

// ImportedCheckpoint returns the mixed checkpoint of the accepted transfer, with the
// sessions, answers, identities and open transactions of the chain. False if there was
// no transfer, or none after a run. Whoever serves over this Machine answers from it.
func (m *Machine) ImportedCheckpoint() (record.MixedClosureCheckpoint, bool) {
	if m.transfer == nil || m.transfer.mixed == nil {
		return record.MixedClosureCheckpoint{}, false
	}
	c, err := record.DecodeMixedClosureCheckpoint(m.transfer.mixed) // a copy for each caller
	return c, err == nil
}

func equalRuns(a, b *TransferRuns) bool { return a == b || a != nil && b != nil && *a == *b }
