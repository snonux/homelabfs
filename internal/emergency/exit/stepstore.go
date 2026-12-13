package exit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// StepStore keeps each exit attempt's step outputs durably, keyed by the
// exit transition and an output name. Put is durable when it returns and
// refuses, with ErrStepConflict, to replace an output with other bytes; an
// identical Put succeeds. Get returns ErrNoRecord for an absent output.
type StepStore interface {
	Get(ctx context.Context, exit em.UUID, name string) ([]byte, error)
	Put(ctx context.Context, exit em.UUID, name string, b []byte) error
}

// MemStepStore is the in-memory StepStore of simulations.
type MemStepStore struct {
	mu   sync.Mutex
	outs map[em.UUID]map[string][]byte
}

// NewMemStepStore returns an empty store.
func NewMemStepStore() *MemStepStore { return &MemStepStore{outs: map[em.UUID]map[string][]byte{}} }

// Get implements StepStore.
func (s *MemStepStore) Get(_ context.Context, exit em.UUID, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.outs[exit][name]
	if !ok {
		return nil, ErrNoRecord
	}
	return bytes.Clone(b), nil
}

// Put implements StepStore.
func (s *MemStepStore) Put(_ context.Context, exit em.UUID, name string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outs[exit] == nil {
		s.outs[exit] = map[string][]byte{}
	}
	if old, ok := s.outs[exit][name]; ok {
		if !bytes.Equal(old, b) {
			return fmt.Errorf("%w: %s", ErrStepConflict, name)
		}
		return nil
	}
	s.outs[exit][name] = bytes.Clone(b)
	return nil
}

// Len is the number of stored outputs.
func (s *MemStepStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.outs {
		n += len(m)
	}
	return n
}

// once returns the stored output name, or stores produce()'s value first.
// A resumed attempt therefore always continues with the first output.
func once[T any](ctx context.Context, s StepStore, exit em.UUID, name string, produce func() (T, error)) (T, error) {
	var v T
	b, err := s.Get(ctx, exit, name)
	if err == nil {
		return v, json.Unmarshal(b, &v)
	}
	if !errors.Is(err, ErrNoRecord) {
		return v, err
	}
	if v, err = produce(); err != nil {
		return v, err
	}
	if b, err = json.Marshal(v); err != nil {
		return v, err
	}
	if err := s.Put(ctx, exit, name, b); err != nil {
		return v, err
	}
	return v, nil
}

// stored returns the output name that an earlier step must have stored.
func stored[T any](ctx context.Context, s StepStore, exit em.UUID, name string) (T, error) {
	var v T
	b, err := s.Get(ctx, exit, name)
	if err != nil {
		return v, fmt.Errorf("%w: %s", err, name)
	}
	return v, json.Unmarshal(b, &v)
}
