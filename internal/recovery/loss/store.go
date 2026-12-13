package loss

import (
	"context"
	"errors"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Step is one accept-loss step L0..L7.
type Step uint8

const (
	L0Planned Step = iota
	L1Approved
	L2Reserved
	L3Preserved
	L4Fenced
	L5Materialized
	L6Recorded
	L7Installed
)

var stepNames = []string{"L0", "L1", "L2", "L3", "L4", "L5", "L6", "L7"}

func (s Step) String() string {
	if int(s) < len(stepNames) {
		return stepNames[s]
	}
	return "L?"
}

// Facts are what a completed step established; a resumed machine uses them
// instead of repeating the step.
type Facts struct {
	Approval     [32]byte      // L1
	Reservation  *Reservation  // L2
	Manifests    []record.Hash // L3, in plan Preserve order
	Attestations []record.Hash // L4, sorted
	Receipts     [2]record.Hash
	Loss         record.Hash // L6: SHA-256 of the kind-19 frame
}

// Entry is one durable step-store record: an intent written before a step
// acts, a completion written after it verified its effect, or a terminal
// hold (Hold set, Complete false) that ends the attempt. Plan binds every
// entry to one plan digest.
type Entry struct {
	Transition record.UUID
	Plan       [32]byte
	Step       Step
	Complete   bool
	Hold       Hold
	Facts      Facts
}

// Store is the durable controller step store of one node. Append returns
// only after the entry is durable.
type Store interface {
	Append(ctx context.Context, e Entry) error
	Load(ctx context.Context, transition record.UUID) ([]Entry, error)
}

// MemStore is an in-memory Store for the simulator. Crash, when set, is
// consulted after an entry is durable: returning true makes Append report
// ErrCrash, as a controller that died right after the write. ErrCrash
// therefore always means the entry is durable.
type MemStore struct {
	mu      sync.Mutex
	entries map[record.UUID][]Entry
	Crash   func(Entry) bool
}

// ErrCrash is the simulated controller crash.
var ErrCrash = errors.New("loss: simulated controller crash")

// Append records e.
func (s *MemStore) Append(_ context.Context, e Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = map[record.UUID][]Entry{}
	}
	s.entries[e.Transition] = append(s.entries[e.Transition], e)
	if s.Crash != nil && s.Crash(e) {
		return ErrCrash
	}
	return nil
}

// Load returns a copy of the transition's entries in write order.
func (s *MemStore) Load(_ context.Context, transition record.UUID) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.entries[transition]), nil
}
