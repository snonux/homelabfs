package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// bindGatedInventory copies the options. Catch-up starts after the node
// and can be absent, so look up the running service on each capture.
func (n *Node) bindGatedInventory(c ReplicationConfig) (CheckpointOptions, error) {
	o := *c.Checkpoints
	if !o.FromCatchUp {
		return o, nil
	}
	if !c.SnapshotGate || c.Promises == nil || n.promises == nil || c.Client != nil || c.Retention != nil ||
		o.Streams != nil || o.Promise != nil || o.Leaser != nil {
		return CheckpointOptions{}, errors.New("normalnode: catch-up inventory needs snapshot gate and promise floor alone, without supplied callbacks, clients or trimming")
	}
	o.Streams, o.Promise = n.gatedInventory, n.unpromised
	return o, nil
}

// gatedInventory reads only the installed sequencer's single-volume
// history, under the same lease as the rest of gather. complete still
// requires every admitted node and every source of the preceding cut.
func (n *Node) gatedInventory(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
	c := n.catchUp.Load()
	if c == nil || n.repl == nil || c.repl != n.repl || c.o.Retention != nil || !n.repl.lease.owns(ctx) {
		return nil, fmt.Errorf("%w: no leased catch-up inventory without trim", ErrNotReady)
	}
	_, hash, generation, ok := n.repl.installedAt()
	want, err := record.NormalAuthorityHash(a)
	if !ok || err != nil || want != hash || a.Sequencer != c.self || len(a.Volumes) != 1 {
		return nil, fmt.Errorf("%w: another checkpoint authority", ErrNotReady)
	}
	r := c.current()
	if err := c.checkGatedCopies(r, generation); err != nil {
		return nil, err
	}
	out, err := c.inventory()
	if err != nil {
		return nil, err
	}
	cuts, err := closureCuts(ctx, c.journals.backend, a)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCopyUnknown, err)
	}
	if err := c.checkCoveredCopies(ctx, r, a, out, cuts); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCopyUnknown, err)
	}
	if err := c.checkGatedCopies(r, generation); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// checkCoveredCopies checks one reading of the published cuts, including
// a resync root when there is no CURRENT. No trim runs. Holds checks the
// durable extent and reads the exact frame again. Keep the receiver live
// through that read, as CopyExtent does.
func (c *CatchUp) checkCoveredCopies(ctx context.Context, r *catchUpRound, a record.NormalAuthority, out []CheckpointStream, cuts []record.SourceCut) error {
	listed := make(map[record.OriginStream]CheckpointSource, len(out))
	for _, entry := range out {
		s := entry.Stream
		if !s.Journal.Valid() || s != originStream(a, s.Origin, s.Journal) {
			return errors.New("normalnode: checkpoint stream outside the installed history")
		}
		listed[s] = entry.Source
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.round != r {
		return ErrNotReady
	}
	for _, cut := range cuts {
		s := cut.Stream
		if s.Origin == a.Sequencer.Node {
			continue // the producer reads its own journals separately
		}
		if listed[s] == nil {
			return fmt.Errorf("no copy of covered origin %s, journal %s", s.Origin, s.Journal)
		}
		if cut.Last != nil {
			if err := r.receiver.Holds(ctx, *cut.Last); err != nil {
				return fmt.Errorf("covered origin %s, journal %s: %w", s.Origin, s.Journal, err)
			}
		}
		src, err := r.receiver.Copy(s)
		if err != nil {
			return err
		}
		if src != listed[s] {
			return fmt.Errorf("copy changed for origin %s, journal %s", s.Origin, s.Journal)
		}
	}
	return nil
}

// Inventory must also fail for a refused stream with no open copy. It
// would not appear among the receiver's open sources.
func (c *CatchUp) checkGatedCopies(r *catchUpRound, generation uint64) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if r == nil || r != c.round || r.generation != generation || r.receiver == nil {
		return fmt.Errorf("%w: no current receiver", ErrNotReady)
	}
	if r.damaged != nil {
		return fmt.Errorf("%w: %w", ErrCopyUnknown, r.damaged)
	}
	if bad := c.refusedCopies(r); len(bad) != 0 {
		return fmt.Errorf("%w: %w", ErrCopyUnknown, bad[0].Err)
	}
	if len(c.lost) != 0 {
		return fmt.Errorf("%w: earlier copy loss", ErrCopyUnknown)
	}
	return nil
}
