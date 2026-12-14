package activation

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Record is one attempt's step outputs, keyed by transition UUID. Each
// output is written once, before the CAS that publishes it, so a resumed
// attempt publishes the identical bytes.
type Record struct {
	Transition em.UUID
	// Launch holds the verified LaunchEvidence objects (EXCLUDING output).
	Launch [][]byte
	// Closures holds each scope closure's Selection and E_IMPORT bodies
	// (SELECTING output), in scope order.
	Closures []Imports
}

// StepStore keeps step records durably. Load returns ErrNoRecord for an
// unknown transition. Save is durable when it returns and refuses, with
// ErrStepConflict, to replace an output already stored for the attempt
// with other bytes. An output r leaves nil keeps what is stored: two
// runners may resume one attempt, and one that loaded the record before
// the other stored a later output saves a record without it. Outputs a
// resumed attempt recomputes must be byte-identical to the stored ones;
// otherwise the stale runner ends with ErrStepConflict rather than the
// registry conflict at its CAS (nothing is published either way).
type StepStore interface {
	Load(ctx context.Context, transition em.UUID) (Record, error)
	Save(ctx context.Context, r Record) error
}

// MemStepStore is the in-memory StepStore of simulations.
type MemStepStore struct {
	mu      sync.Mutex
	records map[em.UUID]Record
}

// NewMemStepStore returns an empty store.
func NewMemStepStore() *MemStepStore { return &MemStepStore{records: map[em.UUID]Record{}} }

// Load implements StepStore.
func (s *MemStepStore) Load(_ context.Context, transition em.UUID) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[transition]
	if !ok {
		return Record{}, ErrNoRecord
	}
	return cloneRecord(r), nil
}

// Save implements StepStore.
func (s *MemStepStore) Save(_ context.Context, r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.records[r.Transition]; ok {
		merged, err := extends(old, r)
		if err != nil {
			return err
		}
		r = merged
	}
	s.records[r.Transition] = cloneRecord(r)
	return nil
}

// extends merges r into the stored record old: a stored output is never
// replaced or dropped, and an output r leaves nil keeps the stored one.
func extends(old, r Record) (Record, error) {
	if r.Launch == nil {
		r.Launch = old.Launch
	} else if old.Launch != nil && !reflect.DeepEqual(old.Launch, r.Launch) {
		return Record{}, fmt.Errorf("%w: launch evidence of %x", ErrStepConflict, r.Transition[:4])
	}
	if r.Closures == nil {
		r.Closures = old.Closures
	} else if old.Closures != nil && !reflect.DeepEqual(old.Closures, r.Closures) {
		return Record{}, fmt.Errorf("%w: selections of %x", ErrStepConflict, r.Transition[:4])
	}
	return r, nil
}

func cloneRecord(r Record) Record {
	out := Record{Transition: r.Transition}
	for _, b := range r.Launch {
		out.Launch = append(out.Launch, append([]byte(nil), b...))
	}
	for _, im := range r.Closures {
		c := im
		c.Selection = append([]byte(nil), im.Selection...)
		c.Records = append([]em.EImport(nil), im.Records...)
		out.Closures = append(out.Closures, c)
	}
	return out
}
