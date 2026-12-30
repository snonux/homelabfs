// Package keepstore keeps what a recovery of the closure's transactions rests on and no
// journal has: the copies and places of origintxn.Recovered.Volatile. Keep is the Retain of
// fsservice.TransactionRecovery; what Load returns goes into the Equivalents of each later
// recovery, beside whatever is sealed then.
//
// One file has one record. Its name has its number and the hash of its bytes, and it gets the
// name only once the bytes are durable; the next record begins once the name is. So a power
// cut leaves a beginning of what was to be kept, in its order (W1 in
// docs/spec/Transactions/10-one-order-mixed-chain.md). Nothing is replaced and nothing is
// removed: that belongs to the trim below a checkpoint. No daemon opens a store yet.
//
// Takeovers keeps, in a directory of its own and by the same rules, the whole evidence of each
// takeover, for the nodes that did not lead it. Starts keeps each start that the node proved.
package keepstore

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/origintxn"
)

var (
	// ErrCorrupt marks a directory with a record that is damaged, or missing below one that
	// is still there. Nothing is repaired: it can be the only trace of an answer. The loss of
	// the last records, or of all, cannot be seen here: it looks like a store that never had
	// them, so the same records belong on a second disk too.
	ErrCorrupt = errors.New("the kept recovery evidence is damaged")
	// ErrFull refuses to keep more than the limits; nothing of the call is written.
	ErrFull = errors.New("no room for more recovery evidence")
	// ErrUncertain ends a store after a failed write. A later Open syncs the directory and
	// takes what is there then. That rests on docs/spec/Local-io.md, "Assumed storage
	// contract": a sync that failed is not forgotten by the next one.
	ErrUncertain = errors.New("the kept recovery evidence is uncertain until it is opened again")

	// ErrDiffer refuses stores that hold different places for one authority, and evidence of a
	// takeover that is not the one that is kept.
	ErrDiffer = errors.New("two recoveries kept different evidence of one authority")

	errClosed = errors.New("the store of recovery evidence is closed")
)

// Store is the only user of its directory until Close.
type Store struct{ files }

// Open opens or creates the store in dir and reads all of it once. While another store of dir is
// open it fails with vfs.ErrLocked.
func Open(ctx context.Context, b Backend, dir string, limits Limits) (*Store, error) {
	s := &Store{}
	if err := s.open(ctx, b, dir, limits, func(raw []byte) error {
		_, err := decode(raw)
		return err
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Load returns everything that is kept, in the order in which it was kept.
func (s *Store) Load(ctx context.Context) (out []origintxn.Equivalent, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	if _, err := s.each(ctx, func(raw []byte) error {
		e, err := decode(raw)
		out = append(out, e)
		return err
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// Keep makes the records durable in their order, each before the next. One that the store
// has already is not written again, so Keep can be called again after a power cut. It
// returns nil only once all of them are durable.
func (s *Store) Keep(ctx context.Context, records []origintxn.Equivalent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	raws := make([][]byte, len(records))
	for i, e := range records {
		var err error
		if raws[i], err = encode(e); err != nil {
			return fmt.Errorf("keepstore: record %d: %w", i, err)
		}
	}
	return s.put(ctx, raws)
}
